## MODIFIED Requirements

### Requirement: Service listens on the configured port
The service SHALL listen for HTTP on the port in the `PORT` environment variable, and on port 80 when `PORT` is unset. It MUST refuse to start when `DATABASE_URL`, `SUPABASE_URL`, `LEDGER_URL` or `SERVICE_TOKEN_PRIVATE_KEY` is missing, or when `SERVICE_TOKEN_PRIVATE_KEY` is not a PKCS#8 PEM EC P-256 private key.

#### Scenario: Port is configured
- **WHEN** the service starts with `PORT=8083`
- **THEN** `GET /health` on port 8083 answers `200`

#### Scenario: Configuration is missing
- **WHEN** the service starts without `DATABASE_URL`
- **THEN** it exits with an error and serves no requests

#### Scenario: Signing key is missing
- **WHEN** the service starts without `SERVICE_TOKEN_PRIVATE_KEY`
- **THEN** it exits with an error and serves no requests

### Requirement: Planned endpoints are authenticated and not implemented yet
Until it is implemented, `POST /sandbox/reset` SHALL require a valid bearer token and then answer `501` with `{"error": "not_implemented"}`. It MUST NOT write any data, so a repeated request has no effect.

#### Scenario: Authenticated call to a planned endpoint
- **WHEN** a request with a valid token calls `POST /sandbox/reset`
- **THEN** the service responds `501` and no row is written

#### Scenario: Anonymous call to a planned endpoint
- **WHEN** a request without a token calls `POST /sandbox/reset`
- **THEN** the service responds `401`
