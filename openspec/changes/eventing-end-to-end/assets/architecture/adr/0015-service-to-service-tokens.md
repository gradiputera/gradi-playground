# 0015. Service-to-service tokens

- Status: Accepted
- Date: 2026-12-10

## Context

payment-service must call ledger-service to post a payment (ADR 0006). The call needs authentication that ledger-service can check without trusting the network, and it must say which user the posting belongs to, because the ledger is scoped per user's sandbox (ADR 0011).

The security notes planned the OAuth2 client credentials pattern: each caller obtains a short-lived token for the target audience. Supabase Auth, the only authorization server in this project (ADR 0007), has no client credentials grant for machine clients, and the free tiers allow no extra identity service. Forwarding the user's own access token would let any signed-in user call `POST /ledger/postings` directly and post arbitrary payments to their sandbox.

## Decision

- The calling service issues the token itself, as a short-lived JWT signed with ES256:
  - `iss`: the calling service (`payment-service`);
  - `aud`: the target service (`ledger-service`);
  - `sub`: the id of the user the call is made for, taken from the caller's already validated user token;
  - `act`: `{"sub": "payment-service"}`, the actor claim of RFC 8693 (Token Exchange), stating which service acts for the user;
  - `iat`, `exp` (60 seconds later) and a random `jti`.
- Each calling service has its own EC P-256 key pair. The private key is set only in that service's environment (`SERVICE_TOKEN_PRIVATE_KEY`). The target service gets the public key in its environment (`PAYMENT_SERVICE_PUBLIC_KEY`). Keys are never committed; local runs and tests generate throwaway keys.
- The target service accepts only these tokens on service-only routes. It requires:
  - algorithm ES256 and a valid signature with the configured public key;
  - the expected `iss`, `aud` and `act.sub`;
  - a UUID `sub`;
  - `exp` in the future (30 seconds leeway) and a lifetime of at most 300 seconds.

  Supabase user tokens are refused there with 401. Routes for end users keep validating Supabase tokens through JWKS (ADR 0007).
- The first and only such route is `POST /ledger/postings`.

## Consequences

### Positive

- End users cannot call service-only routes, even with a valid session.
- No shared secret: a leaked public key allows nothing, and only the calling service can mint tokens.
- The token says both who acts (`act`) and for whom (`sub`), which keeps the ledger scoped per user.
- No new vendor or paid service.

### Negative

- Keys are rotated by hand: generate a new pair, set both environment variables, redeploy both services.
- There is no central revocation. Short lifetimes limit the damage of a leaked token; a leaked private key needs a rotation.
- Each new caller and target pair needs its own key configuration.

## Alternatives considered

- **Forwarding the user's access token:** no extra keys, but any user could post directly to the ledger.
- **A shared HMAC secret per pair:** simpler crypto, but both sides could mint tokens, and the secret is as sensitive on the receiving side as on the sending side.
- **An external authorization server with client credentials (for example Auth0 or Keycloak):** the textbook pattern, but an extra vendor or hosting cost, beyond the free tiers this project stays within.
- **Mutual TLS between services:** not available between Vercel Container deployments.
