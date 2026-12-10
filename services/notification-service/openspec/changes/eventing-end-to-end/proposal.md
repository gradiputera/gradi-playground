# Proposal

## Why

notification-service's part of the root change `eventing-end-to-end` (roadmap step 4): verified payment events now send the templated email within the caps, instead of answering 501.

Owning scope: **root**. The proposal, design and tasks are in [`openspec/changes/eventing-end-to-end/`](../../../../../openspec/changes/eventing-end-to-end/). This folder holds only notification-service's delta specs, so they are archived with this service's specs.

## What Changes

- `POST /events` processes verified events: payment events send email through SMTP within the caps; the nightly reset deletes stored addresses; other types are acknowledged.
- New table `emails`; new optional SMTP configuration; new dependency `nodemailer`.
- `POST /sandbox/reset` stays planned (501).

## Capabilities

### New Capabilities
None.

### Modified Capabilities
- `event-notifications`: event processing replaces the 501 for verified events.
- `email-delivery`: template text, caps per UTC day, recorded failures, SMTP configuration.

## Impact

See the root change.
