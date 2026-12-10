package payments_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/gradiputera/gradi-playground/services/payment-service/internal/ids"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/payments"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/servicetoken"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/trace"
)

const userID = "6f1c7d0e-0000-4000-8000-000000000001"

var tc = trace.Context{Traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", Site: "DRC"}

// memStore is an in-memory Store.
type memStore struct {
	mu        sync.Mutex
	payments  map[string]payments.Payment // by user + "\n" + key
	envelopes map[string][]byte           // by event id
	types     map[string]string
	failWith  error
}

func newMemStore() *memStore {
	return &memStore{payments: map[string]payments.Payment{}, envelopes: map[string][]byte{}, types: map[string]string{}}
}

func (s *memStore) Find(_ context.Context, userID, key string) (*payments.Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.payments[userID+"\n"+key]; ok {
		return &p, nil
	}
	return nil, nil
}

func (s *memStore) Insert(_ context.Context, p payments.Payment, eventID, eventType string, envelope []byte) (payments.Payment, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWith != nil {
		return payments.Payment{}, false, s.failWith
	}
	if existing, ok := s.payments[p.UserID+"\n"+p.IdempotencyKey]; ok {
		return existing, false, nil
	}
	s.payments[p.UserID+"\n"+p.IdempotencyKey] = p
	s.envelopes[eventID] = envelope
	s.types[eventID] = eventType
	return p, true, nil
}

func (s *memStore) onlyEnvelope(t *testing.T) map[string]any {
	t.Helper()
	if len(s.envelopes) != 1 {
		t.Fatalf("%d events stored, want 1", len(s.envelopes))
	}
	for _, raw := range s.envelopes {
		var env map[string]any
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatal(err)
		}
		return env
	}
	return nil
}

// fakeLedger is an httptest ledger-service that verifies service tokens like ledger-service does.
type fakeLedger struct {
	server   *httptest.Server
	mu       sync.Mutex
	calls    int
	postings []map[string]any
	headers  []http.Header
	status   int
	delay    time.Duration
}

func newFakeLedger(t *testing.T, public *ecdsa.PublicKey) *fakeLedger {
	t.Helper()
	l := &fakeLedger{status: http.StatusCreated}
	l.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		l.calls++
		status, delay := l.status, l.delay
		l.mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/ledger/postings" {
			http.Error(w, "wrong route", http.StatusNotFound)
			return
		}
		raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		claims := jwt.MapClaims{}
		_, err := jwt.NewParser(
			jwt.WithValidMethods([]string{"ES256"}),
			jwt.WithIssuer("payment-service"),
			jwt.WithAudience("ledger-service"),
			jwt.WithExpirationRequired(),
		).ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) { return public, nil })
		if err != nil || claims["sub"] != userID {
			http.Error(w, "bad token", http.StatusUnauthorized)
			return
		}
		var posting map[string]any
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &posting); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		l.mu.Lock()
		l.postings = append(l.postings, posting)
		l.headers = append(l.headers, r.Header.Clone())
		l.mu.Unlock()
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(l.server.Close)
	return l
}

func newService(t *testing.T) (*payments.Service, *memStore, *fakeLedger) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := servicetoken.NewSigner(string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
	if err != nil {
		t.Fatal(err)
	}
	ledger := newFakeLedger(t, &key.PublicKey)
	store := newMemStore()
	return &payments.Service{
		Store:  store,
		Ledger: &payments.HTTPLedger{BaseURL: ledger.server.URL + "/", Signer: signer, Client: ledger.server.Client()},
		Now:    func() time.Time { return time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC) },
	}, store, ledger
}

func email(s string) *string { return &s }

func TestSuccessPostsToLedgerAndRecordsSucceededEvent(t *testing.T) {
	svc, store, ledger := newService(t)
	p, created, err := svc.Create(context.Background(), userID, "key-1",
		payments.Request{AmountMinor: 1250, Currency: "USD", Scenario: "success", RecipientEmail: email("a@example.com")}, tc)
	if err != nil || !created {
		t.Fatalf("created %v err %v", created, err)
	}
	if p.ID != ids.PaymentID(userID, "key-1") || p.Outcome != "succeeded" {
		t.Fatalf("payment %+v", p)
	}
	if ledger.calls != 1 {
		t.Fatalf("ledger calls %d", ledger.calls)
	}
	posting := ledger.postings[0]
	if posting["payment_id"] != p.ID || posting["scenario"] != "success" || posting["amount_minor"] != float64(1250) ||
		posting["currency"] != "USD" || len(posting) != 4 {
		t.Fatalf("posting %v", posting)
	}
	if h := ledger.headers[0]; h.Get("traceparent") != tc.Traceparent || h.Get("baggage") != "site=DRC" ||
		h.Get("Content-Type") != "application/json" {
		t.Fatalf("headers %v", h)
	}

	env := store.onlyEnvelope(t)
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if got := strings.Join(keys, ","); got != "data,datacontenttype,id,site,source,specversion,time,traceparent,type" {
		t.Fatalf("envelope keys %s", got)
	}
	if env["specversion"] != "1.0" || env["source"] != "payment-service" || env["type"] != "payment.succeeded.v1" ||
		env["datacontenttype"] != "application/json" || env["traceparent"] != tc.Traceparent || env["site"] != "DRC" ||
		env["time"] != "2026-11-23T10:00:00.000Z" {
		t.Fatalf("envelope %v", env)
	}
	if id, _ := env["id"].(string); len(id) != 36 || store.types[id] != "payment.succeeded.v1" {
		t.Fatalf("event id %v", env["id"])
	}
	data := env["data"].(map[string]any)
	want := map[string]any{
		"payment_id": p.ID, "user_id": userID, "amount_minor": float64(1250), "currency": "USD",
		"scenario": "success", "outcome": "succeeded", "recipient_email": "a@example.com",
	}
	if len(data) != len(want) {
		t.Fatalf("data %v", data)
	}
	for k, v := range want {
		if data[k] != v {
			t.Fatalf("data.%s = %v, want %v", k, data[k], v)
		}
	}
}

func TestTimeoutPostsToLedgerAndFails(t *testing.T) {
	svc, store, ledger := newService(t)
	p, _, err := svc.Create(context.Background(), userID, "key-t",
		payments.Request{AmountMinor: 500, Currency: "EUR", Scenario: "timeout"}, tc)
	if err != nil || p.Outcome != "failed" || ledger.calls != 1 || ledger.postings[0]["scenario"] != "timeout" {
		t.Fatalf("payment %+v calls %d err %v", p, ledger.calls, err)
	}
	env := store.onlyEnvelope(t)
	data := env["data"].(map[string]any)
	if env["type"] != "payment.failed.v1" || data["outcome"] != "failed" || data["scenario"] != "timeout" {
		t.Fatalf("envelope %v", env)
	}
	if v, ok := data["recipient_email"]; !ok || v != nil {
		t.Fatalf("recipient_email must be present and null, got %v (present %v)", v, ok)
	}
}

func TestDeclinedAndInsufficientFundsSkipLedger(t *testing.T) {
	for _, scenario := range []string{"declined", "insufficient_funds"} {
		svc, store, ledger := newService(t)
		p, created, err := svc.Create(context.Background(), userID, "key-"+scenario,
			payments.Request{AmountMinor: 99, Currency: "IDR", Scenario: scenario}, tc)
		if err != nil || !created || p.Outcome != "failed" || ledger.calls != 0 {
			t.Fatalf("%s: payment %+v created %v calls %d err %v", scenario, p, created, ledger.calls, err)
		}
		if env := store.onlyEnvelope(t); env["type"] != "payment.failed.v1" {
			t.Fatalf("%s: type %v", scenario, env["type"])
		}
	}
}

func TestRepeatedKeyReturnsOriginalWithoutLedgerCall(t *testing.T) {
	svc, store, ledger := newService(t)
	req := payments.Request{AmountMinor: 1250, Currency: "USD", Scenario: "success"}
	first, created, err := svc.Create(context.Background(), userID, "key-1", req, tc)
	if err != nil || !created {
		t.Fatal(err)
	}
	second, created, err := svc.Create(context.Background(), userID, "key-1",
		payments.Request{AmountMinor: 1, Currency: "EUR", Scenario: "declined"}, tc)
	if err != nil || created || second != first {
		t.Fatalf("second %+v created %v err %v", second, created, err)
	}
	if ledger.calls != 1 || len(store.envelopes) != 1 {
		t.Fatalf("ledger calls %d, events %d", ledger.calls, len(store.envelopes))
	}
}

func TestLedgerErrorStoresNothing(t *testing.T) {
	svc, store, ledger := newService(t)
	ledger.status = http.StatusInternalServerError
	_, _, err := svc.Create(context.Background(), userID, "key-1",
		payments.Request{AmountMinor: 1250, Currency: "USD", Scenario: "success"}, tc)
	if !errors.Is(err, payments.ErrLedgerUnavailable) {
		t.Fatalf("err %v", err)
	}
	if ledger.calls != 1 || len(store.payments) != 0 || len(store.envelopes) != 0 {
		t.Fatalf("calls %d (no retry expected), stored %d", ledger.calls, len(store.payments))
	}

	// A retry with the same key posts the same payment id again.
	ledger.status = http.StatusOK
	p, created, err := svc.Create(context.Background(), userID, "key-1",
		payments.Request{AmountMinor: 1250, Currency: "USD", Scenario: "success"}, tc)
	if err != nil || !created || ledger.postings[1]["payment_id"] != ledger.postings[0]["payment_id"] || p.ID != ledger.postings[0]["payment_id"] {
		t.Fatalf("retry: %+v created %v err %v", p, created, err)
	}
}

func TestLedgerTimeoutCancelsTheCall(t *testing.T) {
	svc, store, ledger := newService(t)
	ledger.delay = 2 * time.Second
	svc.LedgerTimeout = 100 * time.Millisecond
	start := time.Now()
	_, _, err := svc.Create(context.Background(), userID, "key-slow",
		payments.Request{AmountMinor: 1250, Currency: "USD", Scenario: "success"}, tc)
	if !errors.Is(err, payments.ErrLedgerUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("took %v; the timeout did not cancel the call", elapsed)
	}
	if ledger.calls != 1 || len(store.payments) != 0 {
		t.Fatalf("calls %d stored %d", ledger.calls, len(store.payments))
	}
}

func TestDefaultLedgerTimeoutIsFiveSeconds(t *testing.T) {
	if payments.LedgerTimeout != 5*time.Second {
		t.Fatalf("LedgerTimeout = %v", payments.LedgerTimeout)
	}
}

func TestStoreErrorIsReturned(t *testing.T) {
	svc, store, _ := newService(t)
	store.failWith = errors.New("db down")
	if _, _, err := svc.Create(context.Background(), userID, "k",
		payments.Request{AmountMinor: 1, Currency: "USD", Scenario: "declined"}, tc); err == nil ||
		errors.Is(err, payments.ErrLedgerUnavailable) {
		t.Fatalf("err %v", err)
	}
}
