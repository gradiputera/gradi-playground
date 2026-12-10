## MODIFIED Requirements

### Requirement: Fixed template only
The service SHALL send email only from its fixed plain-text templates for `payment.succeeded.v1` and `payment.failed.v1`, where the user controls only the amount and currency. The subject is `Sandbox payment succeeded` or `Sandbox payment failed`; the body states the amount in major units with the currency code and ends with the footer `This is a sandbox demo from gradi-playground. No real money moved.`

#### Scenario: Payment succeeded
- **WHEN** a `payment.succeeded.v1` event for 1250 minor units of `USD` is consumed
- **THEN** the service sends the success template stating `12.50 USD`, with the sandbox demo footer

#### Scenario: Currency without minor units
- **WHEN** a `payment.failed.v1` event for 1250 minor units of `JPY` is consumed
- **THEN** the failure template states `1250 JPY`

### Requirement: Daily caps
The service MUST enforce a cap of 3 emails per user per UTC day and a global cap of 100 emails per UTC day, counting every email it attempted, and MUST refuse to send when a cap is reached. A refused email is recorded with the status `capped`.

#### Scenario: Fourth email for one user
- **WHEN** a user has already been sent 3 emails today and another event with a recipient arrives
- **THEN** the service sends nothing and records the email as `capped`

### Requirement: Email failure never fails the payment
The service SHALL treat an email failure as its own failure: it records the email with the status `failed`, still answers the delivery with `204`, and MUST NOT change the outcome of the payment or send the email again on redelivery.

#### Scenario: SMTP unavailable
- **WHEN** the SMTP server is unavailable during sending
- **THEN** the payment outcome is unchanged, the email is recorded as `failed`, and the service responds `204`

## ADDED Requirements

### Requirement: SMTP settings come from the environment
The service SHALL read `SMTP_HOST`, `SMTP_PORT` (default 465), `SMTP_SECURE` (default `true`), `SMTP_USER`, `SMTP_PASSWORD` and `MAIL_FROM` from the environment. When `SMTP_HOST` or `MAIL_FROM` is unset, sending is disabled and every email is recorded as `failed`. A malformed `SMTP_PORT` or `SMTP_SECURE` MUST stop the service at startup. The SMTP password MUST NOT be committed or logged.

#### Scenario: SMTP not configured
- **WHEN** the service runs without `SMTP_HOST` and a payment event with a recipient arrives
- **THEN** no email is sent, the email is recorded as `failed`, and the service responds `204`
