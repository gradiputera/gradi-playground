## MODIFIED Requirements

### Requirement: Simulated scenarios
The service SHALL simulate a payment with one of the scenarios `success`, `declined`, `timeout` or `insufficient_funds`. The outcome is `succeeded` for `success` and `failed` for the other three.

#### Scenario: Each scenario is accepted
- **WHEN** a payment request names one of the four scenarios
- **THEN** the service simulates that outcome

#### Scenario: Timed-out payment
- **WHEN** a payment request names the scenario `timeout`
- **THEN** the payment is stored with the outcome `failed`

### Requirement: Idempotency key on every write
The service MUST require an `Idempotency-Key` header of 1 to 255 characters on `POST /payments` and MUST answer `400` without it. A repeated key from the same user MUST return the original payment with `200` and create no second payment, event or ledger call. The payment id SHALL be derived from the user id and the key, so a retry after a failed request reaches the ledger with the same payment id.

#### Scenario: Repeated request
- **WHEN** a payment request is sent twice with the same idempotency key
- **THEN** the second request returns the original result with `200` and creates no second payment

#### Scenario: Missing key
- **WHEN** a payment request has no `Idempotency-Key` header
- **THEN** the service responds `400` and stores nothing

### Requirement: Orchestration posts to ledger
For the scenarios `success` and `timeout` the service SHALL call `POST /ledger/postings` once, with a service token for the caller, before it stores the payment. It MUST NOT call the ledger for `declined` or `insufficient_funds`, and MUST NOT retry the call. When the call fails, the service SHALL answer `502` and store neither the payment nor its event, so the client can retry with the same key.

#### Scenario: Ledger call fails
- **WHEN** the call to ledger-service fails or answers a non-2xx status
- **THEN** the service does not retry it, responds `502`, and stores no payment and no event

#### Scenario: Declined payment
- **WHEN** a payment request names the scenario `declined`
- **THEN** the service makes no call to ledger-service

### Requirement: Context timeouts on outbound calls
The service MUST apply a context timeout of 5 seconds to every outbound call.

#### Scenario: Slow downstream
- **WHEN** ledger-service does not answer within 5 seconds
- **THEN** the call is cancelled and the service responds `502` without storing the payment

### Requirement: Payment events through the outbox
The service SHALL write `payment.succeeded.v1` or `payment.failed.v1` to its outbox in the same transaction as the payment, as a CloudEvents envelope that matches the event's JSON Schema, carrying the request's trace context and site. The outbox publishes the event in that transaction and keeps it without `recipient_email`.

#### Scenario: Payment fails
- **WHEN** a payment ends with a failed outcome
- **THEN** `payment.failed.v1` is written to the outbox in the same transaction

#### Scenario: Request from DRC
- **WHEN** a payment request carries `baggage: site=DRC` and a `traceparent`
- **THEN** the event has `site` `DRC` and the same trace id

## ADDED Requirements

### Requirement: Payment requests are validated
`POST /payments` SHALL accept a JSON body with `amount_minor` (integer from 1 to 100000000), `currency` (three upper-case letters), `scenario`, and an optional `recipient_email` (null or an address of at most 254 characters). Any other field, a wrong type or a missing field MUST receive `400` and store nothing.

#### Scenario: Floating-point amount
- **WHEN** a payment request has `amount_minor` `12.5`
- **THEN** the service responds `400` and stores nothing

### Requirement: Payment responses carry no personal data
The service SHALL answer a created payment with `201` and its id, amount, currency, scenario, outcome and creation time. It MUST NOT store the recipient address in its payments table or return it.

#### Scenario: Payment with a recipient
- **WHEN** a payment with a recipient address is created
- **THEN** the response and the stored payment contain no recipient address
