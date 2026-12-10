## MODIFIED Requirements

### Requirement: Payments per day summary
The service SHALL serve `GET /reports/payments-per-day` to a caller with a valid bearer token, with the number of the caller's payments per UTC day and outcome. The optional `from` and `to` query parameters are ISO dates; `to` defaults to today and `from` to 29 days before `to`. A range with `from` after `to`, longer than 92 days, or with an invalid date MUST receive `400`. The response lists only days with payments, in ascending order, with `succeeded` and `failed` counts.

#### Scenario: Summary requested
- **WHEN** a client requests payments per day for a date range
- **THEN** the response lists each day with counts by outcome

#### Scenario: Another user's payments
- **WHEN** a caller requests the summary while another user has payments on the same day
- **THEN** the response counts only the caller's payments

#### Scenario: Range too long
- **WHEN** a client requests a range of 93 days
- **THEN** the service responds `400`

## ADDED Requirements

### Requirement: Payment events update the summary once
For a verified `payment.succeeded.v1` or `payment.failed.v1` event, the service SHALL record the event id in its inbox and add one payment to the event user's count for the UTC day of the event's `time` and its outcome, in the same transaction. A redelivered event id MUST change nothing. The service SHALL respond `204`.

#### Scenario: Duplicate delivery
- **WHEN** the same `payment.succeeded.v1` event is delivered twice
- **THEN** the summary counts it once and both deliveries receive `204`

### Requirement: Nightly reset clears the summary
For a verified `platform.sandbox-nightly-reset.v1` event seen for the first time, the service SHALL delete every row of the summary and respond `204`.

#### Scenario: Nightly reset
- **WHEN** the nightly reset event arrives
- **THEN** the payments-per-day summary is empty for every user

### Requirement: Other event types are acknowledged
The service SHALL answer `204` to a verified event of any other type, including `ledger.entry-posted.v1`, and record its id in the inbox without changing the summary.

#### Scenario: Ledger event
- **WHEN** a verified `ledger.entry-posted.v1` event arrives
- **THEN** the service records the event id, leaves the summary unchanged, and responds `204`

### Requirement: Malformed events are rejected
A verified delivery whose body is not a JSON object with a string `id` and a string `type` MUST receive `400` and MUST NOT write anything. So MUST a payment event whose `data.user_id` is not a UUID or whose `time` is not an RFC 3339 timestamp with an offset.

#### Scenario: Body without an id
- **WHEN** a correctly signed delivery is a JSON object without `id`
- **THEN** the service responds `400` and records nothing

## REMOVED Requirements

### Requirement: Verified events are not processed yet
**Reason**: Event processing is implemented by this change.
**Migration**: Verified events are processed as described in "Payment events update the summary once", "Nightly reset clears the summary" and "Other event types are acknowledged".

### Requirement: Payments per day is authenticated and not implemented yet
**Reason**: The summary is implemented by this change.
**Migration**: See "Payments per day summary", which keeps the bearer-token requirement.
