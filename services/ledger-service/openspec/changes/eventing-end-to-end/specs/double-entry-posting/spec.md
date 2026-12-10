## MODIFIED Requirements

### Requirement: Successful payment posts settlement and fees
The service SHALL post a successful payment as one entry with a debit to 1100 Settlement Receivable and a credit to 2000 Customer Funds for the amount, plus fee lines debiting 5000 Processing Expense and crediting 4000 Fee Revenue. The fee is 3 % of the amount in integer minor units, rounded down; when it is zero the entry has no fee lines.

#### Scenario: Successful payment with fee
- **WHEN** a payment of 10000 minor units with outcome succeeded is posted
- **THEN** the journal contains one entry with the settlement pair for 10000 and the fee pair for 300, and each pair balances

#### Scenario: Fee rounds down to zero
- **WHEN** a successful payment of 20 minor units is posted
- **THEN** the entry has only the settlement pair

### Requirement: Postings are idempotent
The service MUST treat a posting for a payment id it has already posted for the same user as already processed, and SHALL answer it with `200` and the existing entries instead of `201`.

#### Scenario: Retried posting
- **WHEN** the same payment id is posted twice
- **THEN** only one payment entry exists, and the second response is `200` with that entry

## ADDED Requirements

### Requirement: Postings accept only payment-service tokens
`POST /ledger/postings` MUST accept only the service token of payment-service, as defined by the root `auth` capability, and SHALL post for the user named in its `sub`. Supabase user tokens MUST receive `401` on this route.

#### Scenario: User token
- **WHEN** a request with a valid Supabase user token calls `POST /ledger/postings`
- **THEN** the service responds `401` and posts nothing

### Requirement: Posting requests are validated
`POST /ledger/postings` SHALL accept a JSON body with `payment_id` (a UUID), `scenario`, `amount_minor` (integer from 1 to 100000000) and `currency` (three upper-case letters). Any other field, a wrong type or a missing field MUST receive `400` and post nothing.

#### Scenario: Unknown scenario
- **WHEN** a posting request has the scenario `refund`
- **THEN** the service responds `400` and posts nothing

### Requirement: Entries are published through the outbox
For every entry it posts, the service SHALL write a `ledger.entry-posted.v1` event to its outbox in the same transaction as the entry, with the entry id, the payment id and the entry's lines.

#### Scenario: Timed-out payment
- **WHEN** a timed-out payment is posted
- **THEN** two `ledger.entry-posted.v1` events are published, one for the payment entry and one for its reversal
