# Proposal

## Why

reporting-service's part of the root change `eventing-end-to-end` (roadmap step 4): verified payment events now build the payments-per-day summary, and `GET /reports/payments-per-day` serves it, instead of both answering 501.

Owning scope: **root**. The proposal, design and tasks are in [`openspec/changes/eventing-end-to-end/`](../../../../../openspec/changes/eventing-end-to-end/). This folder holds only reporting-service's delta specs, so they are archived with this service's specs.

## What Changes

- `POST /events` processes verified events: payment events update the per-user, per-day counts; the nightly reset clears them; other types are acknowledged.
- `GET /reports/payments-per-day` serves the caller's counts.
- New table `payments_daily`.
- `POST /sandbox/reset` stays planned (501).

## Capabilities

### New Capabilities
None.

### Modified Capabilities
- `transaction-reporting`: event processing and the summary replace the two 501 requirements.

## Impact

See the root change.
