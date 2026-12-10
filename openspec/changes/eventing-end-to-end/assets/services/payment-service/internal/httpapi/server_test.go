package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gradiputera/gradi-playground/services/payment-service/internal/auth"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/httpapi"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/payments"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/trace"
)

const userID = "6f1c7d0e-0000-4000-8000-000000000001"

// allow and deny stand in for the JWT middleware, which has its own tests.
func allow(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(auth.WithIdentity(r.Context(), auth.Identity{UserID: userID})))
	})
}

func deny(http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
}

// fakeCreator records what the handler passes on and returns a fixed result.
type fakeCreator struct {
	calls   int
	userID  string
	key     string
	req     payments.Request
	tc      trace.Context
	created bool
	err     error
}

func (f *fakeCreator) Create(_ context.Context, userID, key string, req payments.Request, tc trace.Context) (payments.Payment, bool, error) {
	f.calls++
	f.userID, f.key, f.req, f.tc = userID, key, req, tc
	if f.err != nil {
		return payments.Payment{}, false, f.err
	}
	return payments.Payment{
		ID: "11111111-1111-8111-8111-111111111111", UserID: userID, IdempotencyKey: key,
		AmountMinor: req.AmountMinor, Currency: req.Currency, Scenario: req.Scenario,
		Outcome: "succeeded", CreatedAt: time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC),
	}, f.created, nil
}

func do(t *testing.T, h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	h.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return body
}

const validBody = `{"amount_minor":1250,"currency":"USD","scenario":"success","recipient_email":"a@example.com"}`

var withKey = map[string]string{"Idempotency-Key": "key-1"}

func TestHealthNeedsNoToken(t *testing.T) {
	rec := do(t, httpapi.NewHandler(deny, &fakeCreator{}), http.MethodGet, "/health", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type %q", ct)
	}
	if body := decode(t, rec); body["status"] != "ok" || len(body) != 1 {
		t.Fatalf("body %v", body)
	}
}

func TestEndpointsRequireToken(t *testing.T) {
	for _, path := range []string{"/payments", "/sandbox/reset"} {
		creator := &fakeCreator{}
		rec := do(t, httpapi.NewHandler(deny, creator), http.MethodPost, path, validBody, withKey)
		if rec.Code != http.StatusUnauthorized || creator.calls != 0 {
			t.Fatalf("%s without token: status %d, calls %d", path, rec.Code, creator.calls)
		}
	}
}

func TestSandboxResetIsNotImplemented(t *testing.T) {
	rec := do(t, httpapi.NewHandler(allow, &fakeCreator{}), http.MethodPost, "/sandbox/reset", "", nil)
	if rec.Code != http.StatusNotImplemented || decode(t, rec)["error"] != "not_implemented" {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestCreatedPayment(t *testing.T) {
	creator := &fakeCreator{created: true}
	headers := map[string]string{
		"Idempotency-Key": "key-1",
		"traceparent":     "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"baggage":         "site=DRC",
	}
	rec := do(t, httpapi.NewHandler(allow, creator), http.MethodPost, "/payments", validBody, headers)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d, want 201", rec.Code)
	}
	if creator.userID != userID || creator.key != "key-1" {
		t.Fatalf("passed user %q key %q", creator.userID, creator.key)
	}
	if r := creator.req; r.AmountMinor != 1250 || r.Currency != "USD" || r.Scenario != "success" ||
		r.RecipientEmail == nil || *r.RecipientEmail != "a@example.com" {
		t.Fatalf("passed request %+v", r)
	}
	if creator.tc.Site != "DRC" || !strings.HasPrefix(creator.tc.Traceparent, "00-4bf92f3577b34da6a3ce929d0e0e4736-") {
		t.Fatalf("passed trace %+v", creator.tc)
	}
	body := decode(t, rec)
	want := map[string]any{
		"id": "11111111-1111-8111-8111-111111111111", "amount_minor": float64(1250), "currency": "USD",
		"scenario": "success", "outcome": "succeeded", "created_at": "2026-11-23T10:00:00Z",
	}
	if len(body) != len(want) {
		t.Fatalf("body %v", body)
	}
	for k, v := range want {
		if body[k] != v {
			t.Fatalf("%s = %v, want %v", k, body[k], v)
		}
	}
}

func TestReplayedPaymentAnswers200(t *testing.T) {
	rec := do(t, httpapi.NewHandler(allow, &fakeCreator{created: false}), http.MethodPost, "/payments", validBody, withKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
}

func TestRecipientEmailIsOptional(t *testing.T) {
	for _, body := range []string{
		`{"amount_minor":1,"currency":"EUR","scenario":"declined"}`,
		`{"amount_minor":100000000,"currency":"JPY","scenario":"insufficient_funds","recipient_email":null}`,
	} {
		creator := &fakeCreator{created: true}
		rec := do(t, httpapi.NewHandler(allow, creator), http.MethodPost, "/payments", body, withKey)
		if rec.Code != http.StatusCreated || creator.req.RecipientEmail != nil {
			t.Fatalf("%s: status %d, email %v", body, rec.Code, creator.req.RecipientEmail)
		}
	}
}

func TestIdempotencyKeyIsRequired(t *testing.T) {
	for _, key := range []string{"", strings.Repeat("k", 256)} {
		creator := &fakeCreator{}
		rec := do(t, httpapi.NewHandler(allow, creator), http.MethodPost, "/payments", validBody,
			map[string]string{"Idempotency-Key": key})
		if rec.Code != http.StatusBadRequest || decode(t, rec)["error"] != "missing_idempotency_key" || creator.calls != 0 {
			t.Fatalf("key of length %d: status %d", len(key), rec.Code)
		}
	}
}

func TestInvalidBodiesAreRejected(t *testing.T) {
	for _, body := range []string{
		``,
		`not json`,
		`[]`,
		`{"currency":"USD","scenario":"success"}`,
		`{"amount_minor":0,"currency":"USD","scenario":"success"}`,
		`{"amount_minor":100000001,"currency":"USD","scenario":"success"}`,
		`{"amount_minor":12.5,"currency":"USD","scenario":"success"}`,
		`{"amount_minor":"12","currency":"USD","scenario":"success"}`,
		`{"amount_minor":12,"currency":"usd","scenario":"success"}`,
		`{"amount_minor":12,"currency":"USDT","scenario":"success"}`,
		`{"amount_minor":12,"scenario":"success"}`,
		`{"amount_minor":12,"currency":"USD","scenario":"refund"}`,
		`{"amount_minor":12,"currency":"USD"}`,
		`{"amount_minor":12,"currency":"USD","scenario":"success","recipient_email":"not-an-address"}`,
		`{"amount_minor":12,"currency":"USD","scenario":"success","recipient_email":"a@b"}`,
		`{"amount_minor":12,"currency":"USD","scenario":"success","recipient_email":42}`,
		`{"amount_minor":12,"currency":"USD","scenario":"success","recipient_email":"` + strings.Repeat("a", 250) + `@example.com"}`,
		`{"amount_minor":12,"currency":"USD","scenario":"success","extra":true}`,
		`{"amount_minor":12,"currency":"USD","scenario":"success"} {}`,
		`{"amount_minor":12,"currency":"USD","scenario":"success","pad":"` + strings.Repeat("x", 17<<10) + `"}`,
	} {
		creator := &fakeCreator{}
		rec := do(t, httpapi.NewHandler(allow, creator), http.MethodPost, "/payments", body, withKey)
		if rec.Code != http.StatusBadRequest || creator.calls != 0 {
			t.Fatalf("%.80s: status %d, calls %d", body, rec.Code, creator.calls)
		}
		if got := decode(t, rec); got["error"] != "invalid_request" {
			t.Fatalf("%.80s: body %v", body, got)
		}
	}
}

func TestLedgerUnavailableAnswers502(t *testing.T) {
	creator := &fakeCreator{err: errors.Join(payments.ErrLedgerUnavailable, errors.New("boom"))}
	rec := do(t, httpapi.NewHandler(allow, creator), http.MethodPost, "/payments", validBody, withKey)
	if rec.Code != http.StatusBadGateway || decode(t, rec)["error"] != "ledger_unavailable" {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestStoreErrorAnswers500(t *testing.T) {
	rec := do(t, httpapi.NewHandler(allow, &fakeCreator{err: errors.New("db down")}), http.MethodPost, "/payments", validBody, withKey)
	if rec.Code != http.StatusInternalServerError || decode(t, rec)["error"] != "internal_error" {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestUnknownRoutesAndMethods(t *testing.T) {
	h := httpapi.NewHandler(allow, &fakeCreator{})
	if rec := do(t, h, http.MethodGet, "/nope", "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown path: status %d, want 404", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/payments", "", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /payments: status %d, want 405", rec.Code)
	}
}
