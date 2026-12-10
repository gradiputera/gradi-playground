# Design

## Context

- The platform event bus exists (`supabase/migrations/20261121000200_eventbus.sql` and `...0300_eventbus_dispatcher.sql`):
  - `eventbus.publish(envelope jsonb) returns integer` is granted to every `<svc>_service` role and returns the number of consumer groups it enqueued for;
  - subscriptions route `payment.*` to `notification` and `reporting`, `ledger.entry-posted.v1` to `reporting`, and the nightly reset to all five groups;
  - a pg_cron job (every 5 seconds) POSTs Standard Webhooks-signed CloudEvents to each group's `endpoint_url`, with a 5-second timeout, exponential backoff and a dead-letter queue after 6 attempts.
- Every service runs the step-3 skeleton: JWKS token validation, startup migrations in its own schema, and 501 for planned endpoints. notification-service and reporting-service already verify webhook signatures and own an `inbox` table.
- The event schemas in `contracts/events/` are fixed (`additionalProperties: false`), so producers emit exactly those fields.
- The code in this change was prototyped and tested before this design was written:
  - all four services' unit and integration tests pass against the local stack;
  - `scripts/e2e-eventing.sh` passes;
  - oasdiff passes with the ignore files from D9.

  Every file to create or replace is stored under `assets/` in this change folder, at its repository path.

## Goals / Non-Goals

**Goals:**
- One payment travels every hop with at-least-once delivery and no duplicate side effect.
- Personal data (the recipient address) leaves payment-service only inside the event, and is stored only by notification-service.
- An end-to-end check that runs locally and in CI.

**Non-Goals:**
- Exactly-once email: the inbox makes delivery idempotent, but a crash between the inbox commit and the SMTP send loses that email (D6).
- Cross-currency reporting or amounts in the report: counts only.
- Retrying the ledger call inside payment-service: the client retries with the same key.

## Decisions

### D1. Outbox publish trigger (payment and ledger)
Each producer gets an `outbox` table in its own schema with a `BEFORE INSERT` trigger:
- the trigger calls `eventbus.publish(new.envelope)` and stores the result in `deliveries`;
- it then replaces `envelope` with a copy without `data.recipient_email`.

The service inserts the business rows and the outbox row in one transaction, so the event is enqueued exactly when the change commits: pgmq is transactional.

Alternatives:
- **A relay process that polls the outbox:** needs a long-running worker, which scale-to-zero containers don't have.
- **Calling `eventbus.publish` directly from code:** loses the stored record of what was published.

### D2. Deterministic payment id
`payment_id` is a version 8 UUID made from the first 16 bytes of SHA-256(`user_id` + `"\n"` + `Idempotency-Key`). Test vector: `PaymentID("u","k")` = `1b09740e-df59-866c-afba-200b35830f79`.

payment-service calls the ledger before it stores anything, so after a 502 a retry with the same key reaches the ledger with the same id. The ledger is idempotent on that id (D4).

Alternative: store a pending payment first. That needs a status column and a later update in a second transaction, and a stuck pending state.

### D3. Service tokens (ADR 0015)
- payment-service signs an ES256 JWT for each ledger call:
  - `iss` `payment-service`, `aud` `ledger-service`, `sub` = the user id, `act.sub` `payment-service`;
  - `iat`, `exp` = `iat` + 60, and a random `jti`.
- ledger-service verifies it with `PAYMENT_SERVICE_PUBLIC_KEY` (SPKI PEM) and requires:
  - `alg` exactly `ES256`;
  - the expected `iss`, `aud` and `act.sub`;
  - a UUID `sub`;
  - `exp` with 30 seconds leeway, and `exp - iat` of at most 300 seconds.
- Supabase tokens on that route get 401.
- Both services accept a PEM whose newlines are written as literal `\n`, because Vercel's single-line inputs often end up that way.
- No new dependency: golang-jwt (Go) and vertx-auth-jwt (Java) are already in use.

### D4. Ledger posting
- **Fee:** `amount_minor * 3 / 100` with integer division. The fee lines are left out when the fee is 0.
- **success:** one `payment` entry with these lines:
  1. debit 1100, the amount;
  2. credit 2000, the amount;
  3. debit 5000, the fee;
  4. credit 4000, the fee.
- **timeout:** the same entry, plus a `reversal` entry (`reverses_entry_id`) with mirrored lines.
- **declined and insufficient funds:** `200` with `entries: []`.
- **Idempotency keys:** `payment:<payment_id>` and `reversal:<payment_id>`, unique per user (V1 schema). A repeat, or a concurrent unique violation, re-reads the entries and answers 200.
- **Transaction:** entries, lines and one outbox row per entry are written in one JDBC transaction inside `executeBlocking`. The existing deferred balance trigger checks each entry at commit.
- **Connections:** JDBC with the existing PostgreSQL driver, one connection per request. That adds no dependency, and the request rate of a sandbox makes pooling unnecessary.

### D5. payment-service request flow
1. Validate the request. Missing or extra fields, wrong types, or an amount outside 1 to 100000000 get 400.
2. Derive `payment_id` (D2). If the payment exists for this user and key, return it with 200.
3. For success and timeout: one ledger call with a 5-second context timeout and no retry. An error or a non-2xx answer gets 502, and nothing is stored.
4. In one pgx transaction:
   - insert the payment with `on conflict do nothing`; on a conflict, roll back and return the stored payment with 200;
   - insert the outbox row; then commit and answer 201.
5. Trace context: a valid incoming `traceparent` keeps its trace id and gets a new span id; otherwise a new trace starts. The site is `DRC` when `baggage` has `site=DRC`, else `DC`. Both go into the event and the ledger call.

### D6. notification-service consumption
- The verified body must be a CloudEvent with string `id` and `type`. Payment events also need:
  - a UUID `data.user_id`;
  - a positive integer `amount_minor`;
  - a `^[A-Z]{3}$` currency;
  - a `recipient_email` that is null or a string of at most 254 characters.

  Anything else gets 400, and nothing is written.
- **Transaction 1:** insert into the inbox with `on conflict do nothing`; a duplicate commits and answers 204. Then check the caps under a transaction-scoped advisory lock, so concurrent deliveries can't both pass the cap, and insert an `emails` row as `pending` or `capped`.
- **After commit:** send through nodemailer with 10-second timeouts, then update the row to `sent` or `failed`, and answer 204. The inbox is committed before sending, so a redelivery never sends twice. The trade-off is at most one lost email on a crash.
- **Nightly reset:** deletes every `emails` row, the addresses included.
- **Logs:** the address is masked (`j***@example.com`), and an SMTP error logs only its code, because SMTP replies can quote the address.
- **New dependency `nodemailer` 10.5.0** (MIT-0, which is MIT-compatible; it ships its own types). It is the standard Node.js SMTP client, with TLS and authentication support for Gmail. A hand-written SMTP client would be riskier.

### D7. reporting-service consumption
- One transaction does the inbox insert and the read-model change:
  - payment events add 1 to `payments_daily (user_id, day, outcome)`; the day is the UTC date of the envelope `time`, and the outcome comes from the event type;
  - the nightly reset deletes all rows;
  - other types touch only the inbox.
- `GET /reports/payments-per-day` reads only the caller's rows:
  - `to` defaults to today (UTC) and `from` to 29 days before;
  - the range is at most 92 days, both ends included;
  - all SQL uses bind parameters.

### D8. End-to-end check
`scripts/e2e-eventing.sh` does the following:
- builds the four services and starts them on the host with throwaway keys;
- points the `notification` and `reporting` consumer groups at them (`host.docker.internal`, or the Docker gateway on Linux);
- signs in a guest and makes one payment per scenario plus one repeated key;
- checks:
  - three balanced ledger entries;
  - two emails in Mailpit;
  - the report `{succeeded: 1, failed: 3}`;
  - no growth of either dead-letter queue.

The `eventing-e2e` workflow runs it on changes to the four services, `supabase/` or the script itself.

`supabase/config.toml` exposes Mailpit's SMTP port 54325, which notification-service sends to locally and in CI.

### D9. Contract check exceptions (owner-approved)
oasdiff reports these as breaking:
- payment: a new required header and body on `POST /payments`;
- ledger: the security scheme changed from user tokens to service tokens, and a body is now required on `POST /ledger/postings`;
- notification and reporting: a body is now required on `POST /events`.

Each of these endpoints was a 501 stub with no callers. Each service gets `oasdiff-ignore.txt` listing exactly those findings, which its workflow passes as `--err-ignore`. The findings cannot recur once `main` holds these contracts.

The owner chose this over loosening the contracts, which would misstate the API.

### Free-tier usage
- **Per payment:**
  - at most 4 events (payment, plus up to 2 ledger entries), each delivered to its consumer groups;
  - one email;
  - about 10 database rows.
- **Email:** at most 100 per day, far below Gmail's limit of about 500 per day.
- **Vercel:** no new projects or deployments.
- **CI:** one more workflow of about 10 minutes, only on relevant paths.

## Risks / Trade-offs

- **[Gmail is slow and the dispatcher times out after 5 seconds]** → The dispatcher retries and the inbox makes the retry a no-op. The email is sent once.
- **[pgmq archives keep the recipient address for 7 days]** → This is part of the platform design (ADR 0005). Daily platform housekeeping purges archived messages older than 7 days, and only the platform can read the archive. Producer outboxes keep no address (D1).
- **[A crash between the inbox commit and the SMTP send loses that email]** → Accepted for a sandbox demo; recorded as `pending`.
- **[payment-service and ledger-service have no `/events` endpoint for the nightly reset]** → Their consumer groups keep no hosted endpoint, so messages wait in their queues. Sandbox reset arrives in step 5.
- **[Hand-rotated service keys]** → ADR 0015 documents the rotation. Tokens live for 60 seconds.
- **[The full-file assets overwrite files changed on `main` after this design]** → Task 1.1 stops if any file this change modifies differs from its base version `598bb01`.

## Migration Plan

1. Before merging, the owner does the following, as described in each service README. Vercel applies variables to the next deployment, so the deployments from the merge start with them.
   - generate the key pair and set `SERVICE_TOKEN_PRIVATE_KEY` and `LEDGER_URL` (payment) and `PAYMENT_SERVICE_PUBLIC_KEY` (ledger); payment-service and ledger-service refuse to start without them;
   - set the SMTP variables with a Gmail app password (notification). Without them, emails are recorded as `failed` and nothing else breaks.
2. Merge. Vercel deploys the four services from `main`, and each one runs its new migration at startup.
3. The owner sets `endpoint_url` for the `notification` and `reporting` consumer groups in the hosted database, then checks `/health` on each service and makes one payment as described in the payment-service README.
4. Rollback: revert the merge commit. The new tables (`outbox`, `emails`, `payments_daily`) are additive and stay; the old code ignores them.

## Appendix: files

Every path below has its full new content at `openspec/changes/eventing-end-to-end/assets/<path>`. **A** = new file, **M** = replaces an existing file whose content on `main` was the one at commit `598bb01`.

**Group 1, payment-service:**
- `services/payment-service/`:
  - M `.env.example`, `README.md`, `main.go`
  - A `oasdiff-ignore.txt`
  - `internal/`:
    - M `auth/auth.go`
    - M `httpapi/server.go`, `httpapi/server_test.go`
    - M `integration/integration_test.go`; A `integration/payments_test.go`
    - A `ids/ids.go`, `ids/ids_test.go`
    - A `migrations/sql/000002_create_outbox.up.sql`, `migrations/sql/000002_create_outbox.down.sql`
    - A `payments/ledger.go`, `payments/payments.go`, `payments/payments_test.go`, `payments/store.go`
    - A `servicetoken/servicetoken.go`, `servicetoken/servicetoken_test.go`
    - A `trace/trace.go`, `trace/trace_test.go`
- M `contracts/openapi/payment.yaml`
- M `.github/workflows/payment-service.yml`

**Group 2, ledger-service:**
- `services/ledger-service/`:
  - M `.env.example`, `README.md`
  - A `oasdiff-ignore.txt`
  - A `src/main/resources/db/migration/V2__create_outbox.sql`
  - `src/main/java/io/github/gradiputera/ledger/`:
    - M `Main.java`, `http/HttpApi.java`
    - A `auth/ServiceTokenVerifier.java`
    - A `posting/EntryPostedEvent.java`, `posting/JdbcPostings.java`, `posting/PostingRequest.java`, `posting/PostingResult.java`, `posting/PostingRules.java`, `posting/Postings.java`, `posting/TraceContext.java`
  - `src/test/java/io/github/gradiputera/ledger/`:
    - M `http/HttpApiTest.java`, `integration/LocalStackTest.java`
    - A `auth/ServiceTokenVerifierTest.java`, `posting/PostingRulesTest.java`, `testing/ServiceTokens.java`
- M `contracts/openapi/ledger.yaml`
- M `.github/workflows/ledger-service.yml`

**Group 3, notification-service:**
- `services/notification-service/`:
  - M `.env.example`, `README.md`, `package.json`, `package-lock.json`
  - A `oasdiff-ignore.txt`
  - `drizzle/`: A `0001_create_emails.sql`, A `meta/0001_snapshot.json`, M `meta/_journal.json`
  - `src/`:
    - M `db/migrate.ts`, `db/schema.ts`, `http/app.ts`, `main.ts`
    - A `events/processor.ts`, `events/store.ts`, `mail/mailer.ts`, `mail/template.ts`
  - `test/`: M `app.test.ts`, `integration.test.ts`; A `processor.test.ts`, `template.test.ts`
- M `contracts/openapi/notification.yaml`
- M `.github/workflows/notification-service.yml`
- M `supabase/config.toml`

**Group 4, reporting-service:**
- `services/reporting-service/`:
  - M `README.md`
  - A `oasdiff-ignore.txt`
  - A `migrations/versions/0002_create_payments_daily.py`
  - `reporting_service/`: M `app.py`, `main.py`; A `store.py`
  - `tests/`: M `test_app.py`, `test_integration.py`
- M `contracts/openapi/reporting.yaml`
- M `.github/workflows/reporting-service.yml`

**Group 5, end-to-end check:** A `scripts/e2e-eventing.sh`; A `.github/workflows/eventing-e2e.yml`

**Group 6, documentation:**
- A `architecture/adr/0015-service-to-service-tokens.md`
- M `architecture/adr/README.md`, `docs/security/auth.md`, `README.md`, `CLAUDE.md`, `openspec/config.yaml`
