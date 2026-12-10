## ADDED Requirements

### Requirement: Payment events send at most one email
For a verified `payment.succeeded.v1` or `payment.failed.v1` event, the service SHALL record the event id in its inbox and commit it before sending, and SHALL then send at most one email to `data.recipient_email`. An event without a recipient sends nothing. The service SHALL answer `204` once the inbox record is committed, whatever the email outcome.

#### Scenario: Payment succeeded with a recipient
- **WHEN** a verified `payment.succeeded.v1` event with a recipient address arrives for the first time
- **THEN** the service records the event id, sends one email, and responds `204`

#### Scenario: Payment without a recipient
- **WHEN** a verified `payment.failed.v1` event has `recipient_email` null
- **THEN** the service records the event id, sends nothing, and responds `204`

### Requirement: Nightly reset deletes stored addresses
For a verified `platform.sandbox-nightly-reset.v1` event seen for the first time, the service SHALL delete every stored email record, including its recipient address, and respond `204`.

#### Scenario: Nightly reset
- **WHEN** the nightly reset event arrives
- **THEN** no email record or recipient address remains

### Requirement: Other event types are acknowledged
The service SHALL answer `204` to a verified event of any other type and record its id in the inbox, without other side effects.

#### Scenario: Unexpected event type
- **WHEN** a verified `ledger.entry-posted.v1` event arrives
- **THEN** the service records the event id, sends nothing, and responds `204`

### Requirement: Malformed events are rejected
A verified delivery whose body is not a JSON object with a string `id` and a string `type` MUST receive `400` and MUST NOT write anything. So MUST a payment event whose `data.user_id` is not a UUID, whose `data.amount_minor` is not a positive integer, whose `data.currency` is not three upper-case letters, or whose `data.recipient_email` is neither null nor a string of at most 254 characters.

#### Scenario: Body is not JSON
- **WHEN** a correctly signed delivery has a body that is not JSON
- **THEN** the service responds `400` and records nothing

#### Scenario: Payment event without a user id
- **WHEN** a correctly signed `payment.succeeded.v1` event has no `data.user_id`
- **THEN** the service responds `400`, records nothing and sends nothing

## REMOVED Requirements

### Requirement: Verified events are not processed yet
**Reason**: Event processing is implemented by this change.
**Migration**: Verified events are processed as described in "Payment events send at most one email", "Nightly reset deletes stored addresses" and "Other event types are acknowledged".
