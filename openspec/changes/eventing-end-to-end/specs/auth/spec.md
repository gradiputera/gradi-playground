## ADDED Requirements

### Requirement: Service-to-service calls use short-lived service tokens
A service that calls another service on behalf of a user SHALL send a token it signs itself with ES256: `iss` names the calling service, `aud` names the target service, `sub` is the user id, `act.sub` names the calling service, and the token expires within 60 seconds of issue. The private key MUST come from the environment and MUST NOT be committed.

#### Scenario: payment-service posts to the ledger
- **WHEN** payment-service calls `POST /ledger/postings` for a user's payment
- **THEN** the request carries a bearer token with `iss` `payment-service`, `aud` `ledger-service`, the user's id as `sub`, `act.sub` `payment-service`, and an expiry at most 60 seconds after `iat`

### Requirement: Service-only endpoints refuse other tokens
An endpoint reserved for service callers MUST accept only tokens signed with the configured public key of the calling service, with algorithm ES256, the expected `iss`, `aud` and `act.sub`, a UUID `sub`, and a lifetime of at most 300 seconds. Any other token, including a valid user token, MUST receive `401`.

#### Scenario: User token on the posting endpoint
- **WHEN** a request with a valid Supabase user token calls `POST /ledger/postings`
- **THEN** ledger-service responds `401` with a `WWW-Authenticate: Bearer` header and records nothing

#### Scenario: Token without the actor claim
- **WHEN** a request carries an ES256 token signed with payment-service's key but without `act`
- **THEN** ledger-service responds `401` and records nothing
