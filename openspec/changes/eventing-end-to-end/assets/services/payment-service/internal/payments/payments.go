// Package payments simulates payments: it posts the outcome to ledger-service and records the payment
// and its event in one transaction (transaction-simulation spec, ADR 0005, ADR 0006).
package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/gradiputera/gradi-playground/services/payment-service/internal/ids"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/trace"
)

// Scenarios a payment can simulate.
const (
	ScenarioSuccess           = "success"
	ScenarioDeclined          = "declined"
	ScenarioTimeout           = "timeout"
	ScenarioInsufficientFunds = "insufficient_funds"
)

// Outcomes of a payment.
const (
	OutcomeSucceeded = "succeeded"
	OutcomeFailed    = "failed"
)

// Event types payment-service publishes.
const (
	EventSucceeded = "payment.succeeded.v1"
	EventFailed    = "payment.failed.v1"
)

// Source is the CloudEvents `source` of payment-service's events.
const Source = "payment-service"

// LedgerTimeout bounds the single call to ledger-service.
const LedgerTimeout = 5 * time.Second

// ErrLedgerUnavailable means ledger-service did not accept the posting. Nothing was stored; the
// client can retry with the same idempotency key.
var ErrLedgerUnavailable = errors.New("ledger did not accept the posting")

// Request is a validated payment request.
type Request struct {
	AmountMinor    int64
	Currency       string
	Scenario       string
	RecipientEmail *string // personal data: only in the event, never stored or logged
}

// Payment is a stored payment.
type Payment struct {
	ID             string
	UserID         string
	IdempotencyKey string
	AmountMinor    int64
	Currency       string
	Scenario       string
	Outcome        string
	CreatedAt      time.Time
}

// Posting is what payment-service sends to ledger-service.
type Posting struct {
	PaymentID   string `json:"payment_id"`
	Scenario    string `json:"scenario"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}

// Store persists payments and their outbox events.
type Store interface {
	// Find returns the payment for (userID, idempotencyKey), or nil.
	Find(ctx context.Context, userID, idempotencyKey string) (*Payment, error)
	// Insert stores the payment and its outbox event in one transaction. If a payment with the same
	// user and key already exists, it stores nothing and returns the existing payment with
	// inserted = false.
	Insert(ctx context.Context, p Payment, eventID, eventType string, envelope []byte) (stored Payment, inserted bool, err error)
}

// Ledger posts a payment outcome to ledger-service.
type Ledger interface {
	Post(ctx context.Context, userID string, posting Posting, tc trace.Context) error
}

// Service simulates payments.
type Service struct {
	Store         Store
	Ledger        Ledger
	LedgerTimeout time.Duration // defaults to LedgerTimeout
	Now           func() time.Time
}

// Create simulates a payment for userID. created is false when the idempotency key was used before;
// the original payment is returned then.
func (s *Service) Create(ctx context.Context, userID, idempotencyKey string, req Request, tc trace.Context) (p Payment, created bool, err error) {
	existing, err := s.Store.Find(ctx, userID, idempotencyKey)
	if err != nil {
		return Payment{}, false, err
	}
	if existing != nil {
		return *existing, false, nil
	}

	paymentID := ids.PaymentID(userID, idempotencyKey)
	if req.Scenario == ScenarioSuccess || req.Scenario == ScenarioTimeout {
		if err := s.postToLedger(ctx, userID, paymentID, req, tc); err != nil {
			return Payment{}, false, err
		}
	}

	outcome, eventType := OutcomeFailed, EventFailed
	if req.Scenario == ScenarioSuccess {
		outcome, eventType = OutcomeSucceeded, EventSucceeded
	}
	now := s.now().UTC()
	p = Payment{
		ID:             paymentID,
		UserID:         userID,
		IdempotencyKey: idempotencyKey,
		AmountMinor:    req.AmountMinor,
		Currency:       req.Currency,
		Scenario:       req.Scenario,
		Outcome:        outcome,
		CreatedAt:      now,
	}
	eventID := ids.NewV4()
	envelope, err := Envelope(eventID, eventType, now, tc, p, req.RecipientEmail)
	if err != nil {
		return Payment{}, false, err
	}
	stored, inserted, err := s.Store.Insert(ctx, p, eventID, eventType, envelope)
	if err != nil {
		return Payment{}, false, err
	}
	return stored, inserted, nil
}

// postToLedger makes exactly one call, bounded by the ledger timeout. It is never retried here: the
// client retries with the same idempotency key, which yields the same payment id.
func (s *Service) postToLedger(ctx context.Context, userID, paymentID string, req Request, tc trace.Context) error {
	timeout := s.LedgerTimeout
	if timeout <= 0 {
		timeout = LedgerTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := s.Ledger.Post(callCtx, userID, Posting{
		PaymentID:   paymentID,
		Scenario:    req.Scenario,
		AmountMinor: req.AmountMinor,
		Currency:    req.Currency,
	}, tc)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLedgerUnavailable, err)
	}
	return nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

type envelope struct {
	SpecVersion     string    `json:"specversion"`
	ID              string    `json:"id"`
	Source          string    `json:"source"`
	Type            string    `json:"type"`
	Time            string    `json:"time"`
	DataContentType string    `json:"datacontenttype"`
	Traceparent     string    `json:"traceparent"`
	Site            string    `json:"site"`
	Data            eventData `json:"data"`
}

type eventData struct {
	PaymentID      string  `json:"payment_id"`
	UserID         string  `json:"user_id"`
	AmountMinor    int64   `json:"amount_minor"`
	Currency       string  `json:"currency"`
	Scenario       string  `json:"scenario"`
	Outcome        string  `json:"outcome"`
	RecipientEmail *string `json:"recipient_email"` // always present, null when absent
}

// Envelope builds the CloudEvents 1.0 document for a payment event, matching
// contracts/events/payment.succeeded.v1.json and payment.failed.v1.json.
func Envelope(eventID, eventType string, at time.Time, tc trace.Context, p Payment, recipientEmail *string) ([]byte, error) {
	return json.Marshal(envelope{
		SpecVersion:     "1.0",
		ID:              eventID,
		Source:          Source,
		Type:            eventType,
		Time:            at.UTC().Format("2006-01-02T15:04:05.000Z"),
		DataContentType: "application/json",
		Traceparent:     tc.Traceparent,
		Site:            tc.Site,
		Data: eventData{
			PaymentID:      p.ID,
			UserID:         p.UserID,
			AmountMinor:    p.AmountMinor,
			Currency:       p.Currency,
			Scenario:       p.Scenario,
			Outcome:        p.Outcome,
			RecipientEmail: recipientEmail,
		},
	})
}
