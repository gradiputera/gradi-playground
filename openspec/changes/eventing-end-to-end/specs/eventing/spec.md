## ADDED Requirements

### Requirement: A payment flows end to end
A successful payment SHALL reach every consumer through the event bus: ledger-service posts it, payment-service and ledger-service publish their events through their outboxes, the dispatcher delivers them, notification-service sends one email when a recipient is given, and reporting-service counts the payment for the caller's day.

#### Scenario: Successful payment with a recipient
- **WHEN** a signed-in user creates a payment with scenario `success` and a recipient address
- **THEN** ledger-service stores a balanced payment entry, the recipient receives one email, and the user's payments-per-day report counts one more succeeded payment for that day

#### Scenario: Declined payment
- **WHEN** a signed-in user creates a payment with scenario `declined`
- **THEN** ledger-service stores no entry and the user's report counts one more failed payment for that day

#### Scenario: Nothing is dead-lettered
- **WHEN** one payment of each scenario has been processed with every consumer running
- **THEN** the dead-letter queues of `notification` and `reporting` are empty

### Requirement: Outboxes keep no personal data after publishing
A producer's outbox SHALL publish each event in the same transaction as its insert, and the copy the outbox keeps MUST NOT contain `data.recipient_email`.

#### Scenario: Payment event with a recipient
- **WHEN** payment-service writes a `payment.succeeded.v1` event whose data has a recipient address
- **THEN** the event is enqueued with the address for its consumer groups, and the outbox row stores the event without `recipient_email`

#### Scenario: Business change rolled back
- **WHEN** the transaction that inserted an outbox row is rolled back
- **THEN** no consumer group queue holds the event

### Requirement: Consumers acknowledge events they do not act on
A consumer SHALL answer `204` to a verified event whose type it does not process, and SHALL record its id in its inbox, so the event is neither redelivered nor dead-lettered.

#### Scenario: Ledger event at reporting-service
- **WHEN** reporting-service receives a verified `ledger.entry-posted.v1` event
- **THEN** it answers `204`, records the event id, and leaves its read model unchanged
