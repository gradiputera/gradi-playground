# payment-service

Simulated payments, orchestration of ledger posting and payment event emission. Built with Go and packaged as a container.

## Status

In progress: `POST /payments` simulates payments, posts them to ledger-service and publishes payment events (roadmap step 4). `POST /sandbox/reset` answers `501` until roadmap step 5.

## Responsibilities

- Owns the `payment` schema. Migrations use golang-migrate, with the history table (`schema_migrations`) inside the `payment` schema, applied on every start.
- Simulates payment scenarios: success, declined, timeout, insufficient funds.
- Orchestrates posting to the ledger (with a service token) and writes payment events to the outbox.
- Idempotency key on every write; context timeouts on all outbound calls; never retries non-idempotent calls.

## API

The contract is [contracts/openapi/payment.yaml](../../contracts/openapi/payment.yaml).

| Endpoint | Token | Now |
|---|---|---|
| `GET /health` | none | `200` with `{"status":"ok"}` |
| `POST /payments` | required | `201` with the new payment, `200` with the original one for a repeated `Idempotency-Key`; `400`, `502` (see below) |
| `POST /sandbox/reset` | required | `501` (planned: deletes the caller's rows in `payment` and re-applies the seed) |

A missing or invalid token gets `401` with `WWW-Authenticate: Bearer`.

### `POST /payments`

Headers: `Idempotency-Key` (1 to 255 characters, required), and optionally `traceparent` and `baggage` (`site=DRC` selects the DRC site; anything else means DC). Body:

```json
{"amount_minor": 1250, "currency": "USD", "scenario": "success", "recipient_email": "someone@example.com"}
```

- `amount_minor` is an integer from 1 to 100000000; `currency` is an ISO 4217 code; `scenario` is `success`, `declined`, `timeout` or `insufficient_funds`; `recipient_email` is optional (or `null`). Unknown fields are rejected with `400 invalid_request`.
- The payment id is derived from the caller and the `Idempotency-Key` (SHA-256, as a version 8 UUID), so a retry reaches ledger-service with the same id.
- `success` and `timeout` are first posted to ledger-service (`POST /ledger/postings`), once, with a 5-second timeout and no retry. If the ledger does not accept the posting, the service answers `502 ledger_unavailable` and stores nothing; retry with the same key. `declined` and `insufficient_funds` are not posted.
- The payment row and its outbox row are written in one transaction. Inserting the outbox row publishes `payment.succeeded.v1` (scenario `success`) or `payment.failed.v1` (every other scenario) through the platform's `eventbus.publish`, in the same transaction.
- `recipient_email` leaves the service only inside the event, for notification-service. It is not in the `payments` table or the response, the stored outbox copy has it removed, and it is never logged.

Response (`201` or `200`): `{"id", "amount_minor", "currency", "scenario", "outcome", "created_at"}`, with `outcome` `succeeded` or `failed`.

### Tokens

Tokens are Supabase Auth access tokens, validated by the service itself (ADR 0007):
- the signature is checked with keys from `<SUPABASE_URL>/auth/v1/.well-known/jwks.json`;
- only ES256 or RS256 are accepted;
- `iss` must be `<SUPABASE_URL>/auth/v1`, and `aud` must be `authenticated`;
- `exp` and `sub` are required.

## Events

- Publishes: `payment.succeeded.v1`, `payment.failed.v1` through the `outbox` table, in the same transaction as the payment. The envelopes follow [contracts/events](../../contracts/events/README.md); `traceparent` continues the caller's trace with a new span id (or starts a new trace) and `site` comes from `baggage`.
- Consumes: none.

## Configuration

| Variable | Meaning |
|---|---|
| `PORT` | Listening port. Default `80`; the container image sets `8080`. |
| `DATABASE_URL` | Postgres URL for the `payment_service` role. |
| `SUPABASE_URL` | Supabase project URL, used for the JWKS endpoint and the expected issuer. |
| `LEDGER_URL` | Base URL of ledger-service, for example `http://127.0.0.1:8082`. |
| `SERVICE_TOKEN_PRIVATE_KEY` | EC P-256 private key, PKCS#8 PEM (`BEGIN PRIVATE KEY`), that signs service tokens for ledger-service. Literal `
` sequences are accepted in place of newlines. |

All four of `DATABASE_URL`, `SUPABASE_URL`, `LEDGER_URL` and `SERVICE_TOKEN_PRIVATE_KEY` are required at startup.

### Service tokens for ledger-service

ledger-service accepts `POST /ledger/postings` only with a service token (ADR 0015). For every posting, payment-service signs a new ES256 JWT with `SERVICE_TOKEN_PRIVATE_KEY`:
`iss` `payment-service`, `aud` `ledger-service`, `sub` the caller's user id, `act` `{"sub": "payment-service"}`, `iat`, `exp` (60 seconds later) and a random `jti`. ledger-service verifies it with the matching public key.

[.env.example](.env.example) has local values. Copy it to `.env` for local runs; `.env` is gitignored.

Outbound calls and their timeouts:
- **JWKS fetch:** 5 seconds per request; hourly refresh, plus at most one extra fetch every 5 minutes for an unknown key id.
- **Database connection and migrations at startup:** 30 seconds; the connection pool check: 10 seconds.
- **ledger-service posting:** 5 seconds, one attempt.

## Local development

You need Go 1.27, plus Docker for the local Supabase stack.

1. From the repository root, start Supabase: `npx -y supabase@3.2.0 start`. `supabase/seed.sql` sets the local `payment_service` password.
2. Generate a local service token key pair once, outside the repository (never commit it). Give the public key to your local ledger-service as `PAYMENT_SERVICE_PUBLIC_KEY`:
   ```bash
   openssl ecparam -name prime256v1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt > ~/payment-service-token.pem
   openssl ec -in ~/payment-service-token.pem -pubout > ~/payment-service-token.pub.pem
   ```
3. Run the service from this folder:
   ```bash
   set -a; . ./.env; set +a
   export SERVICE_TOKEN_PRIVATE_KEY="$(cat ~/payment-service-token.pem)"
   go run .
   ```
4. Check it: `curl http://127.0.0.1:8083/health`.

Tests:
- `go test ./...` runs the unit tests and skips the integration tests.
- To run the integration tests too, with the local stack running:
  ```bash
  eval "$(npx -y supabase@3.2.0 status -o env)"
  PAYMENT_TEST_DATABASE_URL="postgres://payment_service:local-dev-only-payment@127.0.0.1:54322/postgres" \
  PAYMENT_TEST_SUPABASE_URL="$API_URL" PAYMENT_TEST_SUPABASE_KEY="$PUBLISHABLE_KEY" \
    go test -count=1 ./...
  ```

The integration tests use a stand-in ledger-service and generate their own key pair; they check that a payment and its outbox row commit or roll back together, that the outbox row was enqueued for both consumer groups, and that the stored envelope has no `recipient_email`.

Contract check: `POST /payments` was a planned `501` endpoint on `main`, so its new required `Idempotency-Key` header and request body are listed in [oasdiff-ignore.txt](oasdiff-ignore.txt) for the breaking-change check.

Container: `docker build -t payment-service .`, then run it with the four variables set.

## Owner setup (hosted)

These are owner actions. Agents never run them.

1. **Role password.** In the Supabase dashboard, open the SQL editor and set a strong password for the role:
   ```sql
   alter role payment_service password '<strong-random-password>';
   ```
   Keep it only in Vercel.
2. **Vercel project.** Import the repository as a new project:
   - Root Directory: `services/payment-service`;
   - framework: Container (`vercel.json` selects it).

   Add these Production environment variables:
   - `PORT` = `8080`;
   - `SUPABASE_URL` = `https://<project-ref>.supabase.co`;
   - `LEDGER_URL` = `https://<ledger-project>.vercel.app`;
   - `SERVICE_TOKEN_PRIVATE_KEY` = the private key generated in step 3 below;
   - `DATABASE_URL` = the **session pooler** URL (port 5432) with the role as user: `postgres://payment_service.<project-ref>:<password>@<pooler-host>:5432/postgres?sslmode=require`. Copy `<pooler-host>` from the Supabase dashboard, under Connect > Session pooler.

   Use session mode, not transaction mode (port 6543): migrations need a session-level advisory lock.
3. **Service token key pair.** On your own machine, generate a key pair and keep the private key only in Vercel:
   ```bash
   openssl ecparam -name prime256v1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt > payment-service-token.pem
   openssl ec -in payment-service-token.pem -pubout > payment-service-token.pub.pem
   ```
   Set the private key (the whole PEM, including the BEGIN and END lines) as `SERVICE_TOKEN_PRIVATE_KEY` on the payment-service project, and the public key as `PAYMENT_SERVICE_PUBLIC_KEY` on the ledger-service project. Then delete both files.
4. **Check.** After the deploy:
   - `https://<payment-project>.vercel.app/health` returns `{"status":"ok"}`;
   - `POST /payments` without a token returns `401`.

## Related

- [Polyglot services](../../architecture/adr/0002-polyglot-services.md)
- [ADR 0003: Service per Vercel project as containers](../../architecture/adr/0003-service-per-vercel-project-as-containers.md)
- [ADR 0004: Database per service via schema isolation](../../architecture/adr/0004-database-per-service-via-schema-isolation.md)
- [ADR 0005: Events with pgmq and webhooks](../../architecture/adr/0005-kafka-like-events-with-pgmq-and-webhooks.md)
- [ADR 0007: OAuth2/OIDC with Supabase Auth](../../architecture/adr/0007-oauth2-oidc-with-supabase-auth.md)
- [ADR 0012: Simulated DC/DRC failover](../../architecture/adr/0012-simulated-dc-drc-failover.md)
- [ADR 0015: Service-to-service tokens](../../architecture/adr/0015-service-to-service-tokens.md)
