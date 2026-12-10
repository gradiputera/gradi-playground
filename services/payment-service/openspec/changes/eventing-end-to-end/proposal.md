# Proposal

## Why

payment-service's part of the root change `eventing-end-to-end` (roadmap step 4): `POST /payments` creates payments, posts them to ledger-service and publishes payment events through an outbox.

Owning scope: **root**. The proposal, design and tasks are in [`openspec/changes/eventing-end-to-end/`](../../../../../openspec/changes/eventing-end-to-end/). This folder holds only payment-service's delta specs, so they are archived with this service's specs.

## What Changes

- `POST /payments` is implemented: validation, the `Idempotency-Key` header, the ledger call with a service token, the 502 path, the payment and its event in one transaction.
- New required configuration: `LEDGER_URL` and `SERVICE_TOKEN_PRIVATE_KEY`.
- `POST /sandbox/reset` stays planned (501).

## Capabilities

### New Capabilities
None.

### Modified Capabilities
- `transaction-simulation`: request validation, idempotency, ledger orchestration, timeouts and the outbox event.
- `service-baseline`: required configuration; `POST /payments` is no longer a planned endpoint.

## Impact

See the root change.
