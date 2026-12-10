## MODIFIED Requirements

### Requirement: Service listens on the configured port
The service SHALL listen for HTTP on the port in the `PORT` environment variable, and on port 80 when `PORT` is unset. It MUST refuse to start when `DATABASE_URL`, `SUPABASE_URL` or `PAYMENT_SERVICE_PUBLIC_KEY` is missing, or when `PAYMENT_SERVICE_PUBLIC_KEY` is not a PEM EC P-256 public key.

#### Scenario: Port is configured
- **WHEN** the service starts with `PORT=8082`
- **THEN** `GET /health` on port 8082 answers `200`

#### Scenario: Configuration is missing
- **WHEN** the service starts without `DATABASE_URL`
- **THEN** it exits with an error and serves no requests

#### Scenario: Verification key is missing
- **WHEN** the service starts without `PAYMENT_SERVICE_PUBLIC_KEY`
- **THEN** it exits with an error and serves no requests

### Requirement: Planned endpoints are authenticated and not implemented yet
Until they are implemented, `GET /ledger/journal`, `GET /ledger/general-ledger`, `GET /ledger/trial-balance` and `POST /sandbox/reset` SHALL require a valid bearer token and then answer `501` with `{"error": "not_implemented"}`. They MUST NOT write any data, so a repeated request has no effect.

#### Scenario: Authenticated call to a planned endpoint
- **WHEN** a request with a valid token calls `GET /ledger/journal`
- **THEN** the service responds `501` and no journal entry is written

#### Scenario: Anonymous call to a planned endpoint
- **WHEN** a request without a token calls `GET /ledger/trial-balance`
- **THEN** the service responds `401`
