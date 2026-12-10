# Proposal

## Why

Roadmap step 4. The platform event bus is done (step 1): `eventbus.publish`, one pgmq queue per consumer group, the signed-webhook dispatcher, retries, dead-letter queues, redrive and replay. All five services run their skeletons (step 3). Nothing produces or consumes events yet, though:
- `POST /payments` answers 501;
- ledger-service cannot post;
- notification-service and reporting-service verify signed deliveries and then answer 501, so every delivery would end in a dead-letter queue.

This change connects them, so that one payment flows through every hop:

payment → ledger posting → outboxes → pgmq → dispatcher → a real email and a report count.

Owning scope: **root** (cross-service). It touches four services, their contracts, a new ADR and the security docs in one pull request. Each affected service also gets a change folder with the same name that holds only its delta specs; the design and tasks for all of them live here.

## What Changes

- **payment-service: `POST /payments`.**
  - Simulates the four scenarios: success, declined, timeout and insufficient funds.
  - Requires an `Idempotency-Key`. The payment id is derived from the user and the key, so a retry reaches the ledger with the same id.
  - For success and timeout, calls ledger-service once, with a 5-second timeout and no retry. If the ledger fails, the service answers 502 and stores nothing, so the client can retry with the same key.
  - Writes the payment and its `payment.succeeded.v1` or `payment.failed.v1` event to the outbox in one transaction.
- **Outbox publish trigger (payment and ledger).** A trigger on each service's outbox publishes the event with `eventbus.publish` in the same transaction. The copy kept in the outbox has no recipient address.
- **ledger-service: `POST /ledger/postings`.**
  - Applies the posting rules from ADR 0006:
    - success posts settlement plus a 3 % fee;
    - timeout posts and then reverses;
    - declined and insufficient funds post nothing.
  - Is idempotent on the payment id.
  - Publishes one `ledger.entry-posted.v1` per entry through its outbox.
- **Service-to-service tokens (new ADR 0015).** payment-service authenticates to ledger-service with a short-lived ES256 token that it signs itself. The token names the user (`sub`) and the acting service (`act`, as in RFC 8693). ledger-service accepts only these tokens on `POST /ledger/postings` and checks them with payment-service's public key. Supabase Free has no authorization server for machine clients. `docs/security/auth.md` replaces its "planned" note with this design.
- **notification-service: consumes events.**
  - `payment.succeeded.v1` and `payment.failed.v1` send the fixed email template through SMTP: Gmail when hosted, Mailpit locally.
  - The caps from ADR 0014 apply: 3 emails per user and 100 in total per UTC day.
  - Every delivery is recorded in the inbox before sending, so a redelivery never sends twice.
  - An email failure is recorded and never fails the payment.
  - The nightly reset event deletes stored addresses.
- **reporting-service: consumes events.** Payment events update a per-user, per-day count by outcome in the same transaction as the inbox. `GET /reports/payments-per-day` serves the caller's counts. The nightly reset event clears the read model.
- **Event types without processing are acknowledged.** notification-service and reporting-service answer 204 to every verified event and record it in the inbox. That covers `ledger.entry-posted.v1` in reporting-service, which has no summary yet. Without this, those events would collect in the dead-letter queues.
- **Contracts.** The four OpenAPI files describe the implemented endpoints. ledger-service's posting route documents the service-token scheme. The event schemas are unchanged.
- **Contract check exceptions.** oasdiff reports the new required headers and bodies, and the ledger route's new security scheme, as breaking, but these endpoints were 501 stubs with no callers. The owner approved an `oasdiff-ignore.txt` per service that lists exactly those findings.
- **End-to-end check.** `scripts/e2e-eventing.sh` starts all four services against the local stack and runs one payment of each scenario. It checks:
  - the ledger entries;
  - the Mailpit email;
  - the report counts;
  - that nothing reached a dead-letter queue.

  A new `eventing-e2e` CI workflow runs it. `supabase/config.toml` exposes Mailpit's SMTP port (54325) locally and in CI.
- **Docs.** The README and `.env.example` of each service; the root README roadmap (step 4 done) and its event flow note.

Out of scope:
- `POST /sandbox/reset` in every service, Turnstile on the payment form, and the ledger reports `journal`, `general-ledger` and `trial-balance` (roadmap step 5);
- account-service, and the nightly reset in payment-service and ledger-service, which have no `/events` endpoint yet. Their consumer groups keep no hosted endpoint, so their messages wait in their queues;
- IMAP bounce reading (optional in ADR 0014);
- OpenTelemetry (step 6);
- any change to the platform SQL in `supabase/` or to the event schemas;
- hosted configuration: Vercel variables, the Gmail app password, the service key pair and the consumer endpoint URLs. These are owner actions, described in each service README.

## Capabilities

### New Capabilities
None.

### Modified Capabilities
- `eventing` (root): adds the end-to-end payment flow, outboxes that keep no personal data after publishing, and acknowledgement of verified events a consumer does not act on.
- `auth` (root): adds service-to-service tokens, and that a user token is refused where a service token is required.

Service capabilities, as delta specs in `services/<svc>/openspec/changes/eventing-end-to-end/`:
- payment-service:
  - `transaction-simulation`: request validation, idempotency, ledger orchestration, the 502 path, the outbox event;
  - `service-baseline`: the new required configuration, and `POST /payments` is no longer planned.
- ledger-service:
  - `double-entry-posting`: the fee rate, service-token authentication, idempotent replies, entries published through the outbox;
  - `service-baseline`: the new required configuration, and `POST /ledger/postings` is no longer planned.
- notification-service:
  - `event-notifications`: event processing replaces the 501;
  - `email-delivery`: the template text, caps per UTC day, the SMTP configuration, failures recorded.
- reporting-service: `transaction-reporting` (event processing and the report replace the two 501 requirements).

## Impact

- **Code:** `services/payment-service`, `services/ledger-service`, `services/notification-service` and `services/reporting-service`. New migrations:
  - payment 000002 (outbox);
  - ledger V2 (outbox);
  - notification 0001 (emails);
  - reporting 0002 (payments_daily).
- **APIs:** `contracts/openapi/{payment,ledger,notification,reporting}.yaml`. 501 responses become implemented responses, and ledger postings change from user tokens to service tokens. The posting route had no caller before this change, so no client breaks.
- **New dependency:** `nodemailer` in notification-service (pinned, MIT-0). Nothing else.
- **New ADR:** `architecture/adr/0015-service-to-service-tokens.md`, plus the ADR index, `CLAUDE.md` and `docs/security/auth.md`.
- **CI:**
  - a new `.github/workflows/eventing-e2e.yml`;
  - payment, ledger, notification and reporting workflows updated: new test environment, Mailpit for notification, new test count for reporting, and the oasdiff ignore file;
  - `supabase/config.toml` exposes Mailpit's SMTP port 54325.
- **Free tier:** each payment creates at most four events and one email. Gmail sending stays within the 100-per-day cap, far below Gmail's limit. Database rows per payment: a handful.
- **Owner actions after merge:** generate the payment-service key pair; set the new Vercel variables (`LEDGER_URL`, `SERVICE_TOKEN_PRIVATE_KEY`, `PAYMENT_SERVICE_PUBLIC_KEY`, and the SMTP variables with a Gmail app password); set the hosted `endpoint_url` of the `notification` and `reporting` consumer groups.
