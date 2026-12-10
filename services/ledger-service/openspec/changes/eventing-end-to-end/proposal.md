# Proposal

## Why

ledger-service's part of the root change `eventing-end-to-end` (roadmap step 4): `POST /ledger/postings` applies the posting rules for payments from payment-service and publishes `ledger.entry-posted.v1` through an outbox.

Owning scope: **root**. The proposal, design and tasks are in [`openspec/changes/eventing-end-to-end/`](../../../../../openspec/changes/eventing-end-to-end/). This folder holds only ledger-service's delta specs, so they are archived with this service's specs.

## What Changes

- `POST /ledger/postings` is implemented: service-token authentication, validation, the posting rules with a 3 % fee, idempotent replies, entries and their events in one transaction.
- New required configuration: `PAYMENT_SERVICE_PUBLIC_KEY`.
- The ledger reports and `POST /sandbox/reset` stay planned (501).

## Capabilities

### New Capabilities
None.

### Modified Capabilities
- `double-entry-posting`: fee rate, idempotent replies, service-token authentication, validation and the outbox event.
- `service-baseline`: required configuration; `POST /ledger/postings` is no longer a planned endpoint.

## Impact

See the root change.
