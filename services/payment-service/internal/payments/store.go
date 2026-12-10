package payments

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PgStore keeps payments and the outbox in the payment schema. Inserting an outbox row publishes
// the event through eventbus.publish in the same transaction (trigger outbox_publish).
type PgStore struct {
	Pool *pgxpool.Pool
}

const selectPayment = `select id::text, user_id::text, idempotency_key, amount_minor, currency, scenario, outcome, created_at
  from payment.payments
 where user_id = $1 and idempotency_key = $2`

// Find returns the payment for (userID, idempotencyKey), or nil.
func (s *PgStore) Find(ctx context.Context, userID, idempotencyKey string) (*Payment, error) {
	var p Payment
	err := s.Pool.QueryRow(ctx, selectPayment, userID, idempotencyKey).Scan(
		&p.ID, &p.UserID, &p.IdempotencyKey, &p.AmountMinor, &p.Currency, &p.Scenario, &p.Outcome, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// Insert stores the payment and its outbox event in one transaction.
func (s *PgStore) Insert(ctx context.Context, p Payment, eventID, eventType string, envelope []byte) (Payment, bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return Payment{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after commit

	// "on conflict do nothing" covers a concurrent request with the same key, whichever unique
	// constraint (the derived id or user and key) it hits first.
	err = tx.QueryRow(ctx, `insert into payment.payments
	    (id, user_id, idempotency_key, amount_minor, currency, scenario, outcome, created_at)
	  values ($1, $2, $3, $4, $5, $6, $7, $8)
	  on conflict do nothing
	  returning created_at`,
		p.ID, p.UserID, p.IdempotencyKey, p.AmountMinor, p.Currency, p.Scenario, p.Outcome, p.CreatedAt,
	).Scan(&p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		existing, findErr := s.Find(ctx, p.UserID, p.IdempotencyKey)
		if findErr != nil {
			return Payment{}, false, findErr
		}
		if existing == nil {
			return Payment{}, false, errors.New("payment conflict without an existing payment")
		}
		return *existing, false, nil
	}
	if err != nil {
		return Payment{}, false, err
	}

	if _, err := tx.Exec(ctx, `insert into payment.outbox (id, event_type, envelope) values ($1, $2, $3)`,
		eventID, eventType, string(envelope)); err != nil {
		return Payment{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Payment{}, false, err
	}
	return p, true, nil
}
