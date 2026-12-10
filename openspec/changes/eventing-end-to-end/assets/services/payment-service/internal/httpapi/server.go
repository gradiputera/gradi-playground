// Package httpapi wires the payment-service HTTP routes.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/gradiputera/gradi-playground/services/payment-service/internal/auth"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/payments"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/trace"
)

// PaymentCreator simulates payments (implemented by payments.Service).
type PaymentCreator interface {
	Create(ctx context.Context, userID, idempotencyKey string, req payments.Request, tc trace.Context) (payments.Payment, bool, error)
}

// NewHandler returns the service's HTTP handler. authenticate wraps every route that needs a
// bearer token.
func NewHandler(authenticate func(http.Handler) http.Handler, creator PaymentCreator) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", health)
	mux.Handle("POST /payments", authenticate(createPayment(creator)))
	// Planned endpoint: authenticated now, implemented by a later change (roadmap step 5).
	mux.Handle("POST /sandbox/reset", authenticate(http.HandlerFunc(notImplemented)))
	return logRequests(mux)
}

func health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func notImplemented(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotImplemented, "not_implemented", "This endpoint is planned and not implemented yet.")
}

const (
	maxBodyBytes       = 16 << 10
	maxIdempotencyKey  = 255
	maxAmountMinor     = 100_000_000
	maxRecipientLength = 254
)

var (
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
	emailPattern    = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// paymentBody is the request body. Pointers tell a missing field from a zero value.
type paymentBody struct {
	AmountMinor    *int64  `json:"amount_minor"`
	Currency       *string `json:"currency"`
	Scenario       *string `json:"scenario"`
	RecipientEmail *string `json:"recipient_email"`
}

type paymentResponse struct {
	ID          string `json:"id"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Scenario    string `json:"scenario"`
	Outcome     string `json:"outcome"`
	CreatedAt   string `json:"created_at"`
}

func createPayment(creator PaymentCreator) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, ok := auth.FromContext(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing identity")
			return
		}
		key := r.Header.Get("Idempotency-Key")
		if key == "" || len(key) > maxIdempotencyKey {
			writeError(w, http.StatusBadRequest, "missing_idempotency_key",
				"Send an Idempotency-Key header of 1 to 255 characters.")
			return
		}
		req, message := parseBody(w, r)
		if message != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", message)
			return
		}

		p, created, err := creator.Create(r.Context(), identity.UserID, key, req, trace.FromRequest(r))
		if errors.Is(err, payments.ErrLedgerUnavailable) {
			slog.Warn("ledger posting failed", "error", err.Error())
			writeError(w, http.StatusBadGateway, "ledger_unavailable",
				"The ledger did not accept the posting. Retry with the same Idempotency-Key.")
			return
		}
		if err != nil {
			slog.Error("payment failed", "error", err.Error())
			writeError(w, http.StatusInternalServerError, "internal_error", "The payment could not be recorded.")
			return
		}
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		writeJSON(w, status, paymentResponse{
			ID:          p.ID,
			AmountMinor: p.AmountMinor,
			Currency:    p.Currency,
			Scenario:    p.Scenario,
			Outcome:     p.Outcome,
			CreatedAt:   p.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
	})
}

// parseBody decodes and validates the body. It returns a message for the client when invalid. The
// message never echoes submitted values.
func parseBody(w http.ResponseWriter, r *http.Request) (payments.Request, string) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	var body paymentBody
	if err := dec.Decode(&body); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return payments.Request{}, "The body is larger than 16 KiB."
		}
		return payments.Request{}, "The body must be a JSON object with amount_minor, currency, scenario and optional recipient_email."
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return payments.Request{}, "The body must contain one JSON object."
	}
	switch {
	case body.AmountMinor == nil || *body.AmountMinor < 1 || *body.AmountMinor > maxAmountMinor:
		return payments.Request{}, "amount_minor must be an integer from 1 to 100000000."
	case body.Currency == nil || !currencyPattern.MatchString(*body.Currency):
		return payments.Request{}, "currency must be an ISO 4217 code such as USD."
	case body.Scenario == nil || !validScenario(*body.Scenario):
		return payments.Request{}, "scenario must be success, declined, timeout or insufficient_funds."
	case body.RecipientEmail != nil &&
		(len(*body.RecipientEmail) > maxRecipientLength || !emailPattern.MatchString(*body.RecipientEmail)):
		return payments.Request{}, "recipient_email must be null or an email address of at most 254 characters."
	}
	return payments.Request{
		AmountMinor:    *body.AmountMinor,
		Currency:       *body.Currency,
		Scenario:       *body.Scenario,
		RecipientEmail: body.RecipientEmail,
	}, ""
}

func validScenario(s string) bool {
	switch s {
	case payments.ScenarioSuccess, payments.ScenarioDeclined, payments.ScenarioTimeout, payments.ScenarioInsufficientFunds:
		return true
	}
	return false
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// logRequests logs method, route pattern, status and duration only: no headers, tokens, query
// strings, bodies, email addresses or user ids.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		slog.Info("request",
			"method", r.Method,
			"route", route,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}
