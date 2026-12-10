# ledger-service

Double-entry journal, general ledger report and trial balance. Built with Java 25 and Vert.x 5 (Maven), and packaged as a container.

## Status

In progress. Health, JWT validation, own-schema migrations with the balance and append-only rules, the container image and CI are in place. `POST /ledger/postings` posts payment outcomes from payment-service and publishes `ledger.entry-posted.v1` (roadmap step 4). The read endpoints answer `501` until roadmap step 5.

## Responsibilities

- Owns the `ledger` schema. Migrations use Flyway (`schemas=ledger`), with the history table (`flyway_schema_history`) inside the `ledger` schema, applied on every start.
- Posts double-entry journal entries from payment outcomes. The database enforces two rules:
  - every entry balances: at least two lines, and debits equal credits, checked at commit;
  - entries and lines are never updated (append-only). Sandbox reset deletes instead.
- Serves the general ledger report, the journal and the trial balance.
- Never blocks the event loop. Migrations run on the main thread before Vert.x starts. Request database work uses JDBC inside `executeBlocking`, one connection per request.

## Data model

| Table | Holds |
|---|---|
| `accounts` | Chart of accounts (seeded): 1000 Cash, 1100 Settlement Receivable, 2000 Customer Funds, 4000 Fee Revenue, 5000 Processing Expense |
| `journal_entries` | One row per entry: user, idempotency key (unique per user), kind (`opening`, `payment`, `reversal`), currency (ISO 4217) |
| `journal_lines` | Lines of an entry: account, `debit_minor` or `credit_minor` (integer minor units, exactly one of them positive) |
| `outbox` | Events published by the service (CloudEvents envelope), written in the same transaction as the entry; a trigger hands each row to `eventbus.publish` in that transaction and records how many consumer groups received it |

## API

The contract is [contracts/openapi/ledger.yaml](../../contracts/openapi/ledger.yaml).

| Endpoint | Token | Now |
|---|---|---|
| `GET /health` | none | `200` with `{"status":"ok"}` |
| `POST /ledger/postings` | service token | Posts the entries for a payment outcome: `201` when posted, `200` for a repeat or a scenario that posts nothing, `400` for an invalid body |
| `GET /ledger/journal` | required | `501` (planned: the caller's journal entries) |
| `GET /ledger/general-ledger` | required | `501` (planned: per-account running balance, filtered by date range and account) |
| `GET /ledger/trial-balance` | required | `501` (planned: debits equal credits) |
| `POST /sandbox/reset` | required | `501` (planned: deletes the caller's rows and re-applies the opening entries) |

A missing or invalid token gets `401` with `WWW-Authenticate: Bearer`.

### Posting rules

`POST /ledger/postings` takes `{"payment_id", "scenario", "amount_minor", "currency"}` and applies ADR 0006:
- `success`: one `payment` entry: debit 1100 Settlement Receivable and credit 2000 Customer Funds by the amount, then debit 5000 Processing Expense and credit 4000 Fee Revenue by the fee;
- `timeout`: the same `payment` entry, then a `reversal` entry with every line mirrored, so the net effect is zero;
- `declined`, `insufficient_funds`: no entry.

The fee is 3 % of the amount, rounded down; its lines are left out when it is zero. A request is idempotent on `payment_id` for the token's user: a repeat, or a concurrent duplicate, returns the stored entries with `200`. A new posting writes its entries, lines and one `ledger.entry-posted.v1` outbox row per entry in one transaction.

### Tokens

`POST /ledger/postings` accepts only service tokens issued by payment-service (ADR 0015), never user tokens:
- ES256 only, signed with the key whose public half is `PAYMENT_SERVICE_PUBLIC_KEY`;
- `iss` must be `payment-service`, and `aud` must contain `ledger-service`;
- `iat` and `exp` are required, with a lifetime (`exp - iat`) of at most 300 seconds and 30 seconds of clock leeway;
- `sub` is the end user's id (a UUID), and `act.sub` must be `payment-service`.

The other endpoints take Supabase Auth access tokens, validated by the service with Vert.x `JWTAuth` (ADR 0007):
- the signature is checked with keys from `<SUPABASE_URL>/auth/v1/.well-known/jwks.json`;
- only ES256 or RS256 are accepted;
- `iss` must be `<SUPABASE_URL>/auth/v1`, and `aud` must be `authenticated`;
- `exp` and `sub` are required.

## Events

- Publishes: `ledger.entry-posted.v1`, one per stored entry, through the outbox in the same transaction as the posting. The event keeps the trace id of the request's `traceparent` and takes its site from `baggage` (`site=DRC`, otherwise `DC`). reporting-service consumes it.
- Consumes: none.

## Configuration

| Variable | Meaning |
|---|---|
| `PORT` | Listening port. Default `80`; the container image sets `8080`. |
| `DATABASE_URL` | `postgres://user:password@host:port/database?params` for the `ledger_service` role. URL-encode special characters in the password. |
| `SUPABASE_URL` | Supabase project URL, used for the JWKS endpoint and the expected issuer. |
| `PAYMENT_SERVICE_PUBLIC_KEY` | payment-service's EC P-256 public key as SPKI PEM (`-----BEGIN PUBLIC KEY-----`), used to verify service tokens. Literal `\n` sequences are accepted in place of newlines. Required. |

[.env.example](.env.example) has local values. Copy it to `.env` for local runs; `.env` is gitignored.

Outbound calls and their timeouts:
- **JWKS fetch:** 5 seconds (connect and response). It runs at startup and hourly, plus at most one extra fetch every 5 minutes after a rejected token.
- **Database at startup:** 10-second connect timeout and 30-second statement timeout.
- **Database per posting request:** 10-second connect timeout and 10-second statement timeout.

## Local development

You need JDK 25 and Maven 3.9.6 or newer, plus Docker for the local Supabase stack.

1. From the repository root, start Supabase: `npx -y supabase@3.2.0 start`. `supabase/seed.sql` sets the local `ledger_service` password.
2. Create a throwaway payment-service key pair outside the repository. payment-service signs with the private half; this service needs the public half:
   ```bash
   mkdir -p ~/.gradi-playground
   openssl ecparam -name prime256v1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt -out ~/.gradi-playground/payment-service.key
   openssl ec -in ~/.gradi-playground/payment-service.key -pubout -out ~/.gradi-playground/payment-service.pub
   ```
3. Build and run from this folder:
   ```bash
   mvn -B -DskipTests package
   set -a; . ./.env; set +a
   export PAYMENT_SERVICE_PUBLIC_KEY="$(cat ~/.gradi-playground/payment-service.pub)"
   java -jar target/ledger-service.jar
   ```
4. Check it: `curl http://127.0.0.1:8082/health`.

Tests:
- `mvn -B test` runs the unit tests and skips the integration tests.
- To run the integration tests too, with the local stack running:
  ```bash
  eval "$(npx -y supabase@3.2.0 status -o env)"
  LEDGER_TEST_DATABASE_URL="postgres://ledger_service:local-dev-only-ledger@127.0.0.1:54322/postgres" \
  LEDGER_TEST_SUPABASE_URL="$API_URL" LEDGER_TEST_SUPABASE_KEY="$PUBLISHABLE_KEY" \
    mvn -B verify
  ```

The integration tests generate their own key pair in memory.

Container: `docker build -t ledger-service .`, then run it with the four variables set.

## Owner setup (hosted)

These are owner actions. Agents never run them.

1. **Service token key pair.** On your own machine, create payment-service's signing key pair (see ADR 0015):
   ```bash
   openssl ecparam -name prime256v1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt -out payment-service.key
   openssl ec -in payment-service.key -pubout -out payment-service.pub
   ```
   The private key goes only into payment-service's Vercel project (see its README); the public key goes into this project as `PAYMENT_SERVICE_PUBLIC_KEY`. Delete both files afterwards.
2. **Role password.** In the Supabase dashboard, open the SQL editor and set a strong password for the role:
   ```sql
   alter role ledger_service password '<strong-random-password>';
   ```
   Keep it only in Vercel.
3. **Vercel project.** Import the repository as a new project:
   - Root Directory: `services/ledger-service`;
   - framework: Container (`vercel.json` selects it).

   Add these Production environment variables:
   - `PORT` = `8080`;
   - `SUPABASE_URL` = `https://<project-ref>.supabase.co`;
   - `PAYMENT_SERVICE_PUBLIC_KEY` = the contents of `payment-service.pub`;
   - `DATABASE_URL` = the **session pooler** URL (port 5432) with the role as user: `postgres://ledger_service.<project-ref>:<password>@<pooler-host>:5432/postgres?sslmode=require`.

   Use session mode, not transaction mode (port 6543): Flyway needs a session-level advisory lock.
4. **Check.** After the deploy:
   - `https://<ledger-project>.vercel.app/health` returns `{"status":"ok"}`;
   - `POST /ledger/postings` without a token returns `401`.

## Related

- [ADR 0006: Ledger service design](../../architecture/adr/0006-ledger-service-design.md)
- [ADR 0003: Service per Vercel project as containers](../../architecture/adr/0003-service-per-vercel-project-as-containers.md)
- [ADR 0004: Database per service via schema isolation](../../architecture/adr/0004-database-per-service-via-schema-isolation.md)
- [ADR 0007: OAuth2/OIDC with Supabase Auth](../../architecture/adr/0007-oauth2-oidc-with-supabase-auth.md)
- [ADR 0011: Per-user sandbox seed and reset](../../architecture/adr/0011-per-user-sandbox-seed-and-reset.md)
- [ADR 0015: Service-to-service tokens](../../architecture/adr/0015-service-to-service-tokens.md) (added by the root change `eventing-end-to-end`)
- [ADR 0005: Events with pgmq and webhooks](../../architecture/adr/0005-kafka-like-events-with-pgmq-and-webhooks.md)
- [Polyglot services](../../architecture/adr/0002-polyglot-services.md)
