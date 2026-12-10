package integration_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gradiputera/gradi-playground/services/payment-service/internal/auth"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/httpapi"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/ids"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/migrations"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/payments"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/servicetoken"
)

// fakeLedger stands in for ledger-service: it accepts only service tokens signed with the key the
// payment-service under test uses, and answers with status.
type fakeLedger struct {
	server *httptest.Server
	mu     sync.Mutex
	calls  int
	status int
}

func newFakeLedger(t *testing.T, public *ecdsa.PublicKey) *fakeLedger {
	t.Helper()
	l := &fakeLedger{status: http.StatusCreated}
	l.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.calls++
		raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		_, err := jwt.NewParser(
			jwt.WithValidMethods([]string{"ES256"}),
			jwt.WithIssuer("payment-service"),
			jwt.WithAudience("ledger-service"),
			jwt.WithExpirationRequired(),
		).Parse(raw, func(*jwt.Token) (any, error) { return public, nil })
		if err != nil || r.URL.Path != "/ledger/postings" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(l.status)
	}))
	t.Cleanup(l.server.Close)
	return l
}

func (l *fakeLedger) setStatus(status int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.status = status
}

func (l *fakeLedger) callCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls
}

// stack runs payment-service's real handler, store and ledger client against the local stack.
type stack struct {
	server *httptest.Server
	ledger *fakeLedger
	pool   *pgxpool.Pool
	store  *payments.PgStore
}

func newStack(t *testing.T, e env) *stack {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := migrations.Up(ctx, e.databaseURL); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, e.databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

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
	verifier, err := auth.NewJWKSVerifier(ctx, e.supabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	store := &payments.PgStore{Pool: pool}
	service := &payments.Service{
		Store:  store,
		Ledger: &payments.HTTPLedger{BaseURL: ledger.server.URL, Signer: signer, Client: ledger.server.Client()},
	}
	server := httptest.NewServer(httpapi.NewHandler(verifier.Middleware, service))
	t.Cleanup(server.Close)
	return &stack{server: server, ledger: ledger, pool: pool, store: store}
}

// cleanup deletes the rows the test created, by payment id, when the test ends.
func (s *stack) cleanup(t *testing.T, paymentIDs ...string) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		for _, id := range paymentIDs {
			_, _ = s.pool.Exec(ctx, `delete from payment.outbox where envelope->'data'->>'payment_id' = $1`, id)
			_, _ = s.pool.Exec(ctx, `delete from payment.payments where id = $1`, id)
		}
	})
}

func (s *stack) post(t *testing.T, token, key, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.server.URL+"/payments", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Idempotency-Key", key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// subject reads the user id from a token the test obtained itself.
func subject(t *testing.T, token string) string {
	t.Helper()
	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(token, claims); err != nil {
		t.Fatal(err)
	}
	sub, _ := claims["sub"].(string)
	return sub
}

type outboxRow struct {
	eventType  string
	deliveries int
	envelope   map[string]any
}

func (s *stack) outboxFor(t *testing.T, paymentID string) []outboxRow {
	t.Helper()
	rows, err := s.pool.Query(context.Background(),
		`select event_type, deliveries, envelope from payment.outbox where envelope->'data'->>'payment_id' = $1`, paymentID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []outboxRow
	for rows.Next() {
		var r outboxRow
		var raw []byte
		if err := rows.Scan(&r.eventType, &r.deliveries, &raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &r.envelope); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (s *stack) paymentCount(t *testing.T, paymentID string) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), `select count(*) from payment.payments where id = $1`, paymentID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEndpointsWithSupabaseGuestToken(t *testing.T) {
	e := loadEnv(t)
	s := newStack(t, e)
	if status, _ := s.post(t, "", "k", `{}`); status != http.StatusUnauthorized {
		t.Fatalf("without token: status %d, want 401", status)
	}
	req, err := http.NewRequest(http.MethodPost, s.server.URL+"/sandbox/reset", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+guestToken(t, e))
	resp, err := s.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("POST /sandbox/reset with guest token: status %d, want 501", resp.StatusCode)
	}
}

func TestSuccessfulPaymentPublishesItsEvent(t *testing.T) {
	e := loadEnv(t)
	s := newStack(t, e)
	token := guestToken(t, e)
	paymentID := ids.PaymentID(subject(t, token), "it-success")
	s.cleanup(t, paymentID)

	body := `{"amount_minor":1250,"currency":"USD","scenario":"success","recipient_email":"it@example.com"}`
	status, out := s.post(t, token, "it-success", body)
	if status != http.StatusCreated || out["id"] != paymentID || out["outcome"] != "succeeded" {
		t.Fatalf("status %d body %v", status, out)
	}
	if _, leaked := out["recipient_email"]; leaked {
		t.Fatal("response contains recipient_email")
	}

	rows := s.outboxFor(t, paymentID)
	if len(rows) != 1 {
		t.Fatalf("%d outbox rows, want 1", len(rows))
	}
	row := rows[0]
	if row.eventType != "payment.succeeded.v1" || row.envelope["type"] != "payment.succeeded.v1" {
		t.Fatalf("event type %q / %v", row.eventType, row.envelope["type"])
	}
	// payment.succeeded.v1 has two consumer groups: notification and reporting.
	if row.deliveries != 2 {
		t.Fatalf("deliveries %d, want 2", row.deliveries)
	}
	data := row.envelope["data"].(map[string]any)
	if _, kept := data["recipient_email"]; kept {
		t.Fatal("the stored outbox envelope still contains recipient_email")
	}
	if data["payment_id"] != paymentID || data["amount_minor"] != float64(1250) {
		t.Fatalf("data %v", data)
	}

	// Replaying the key returns the original payment, without a second ledger call or event.
	status, again := s.post(t, token, "it-success", `{"amount_minor":1,"currency":"EUR","scenario":"declined"}`)
	if status != http.StatusOK || again["id"] != paymentID || again["amount_minor"] != float64(1250) {
		t.Fatalf("replay: status %d body %v", status, again)
	}
	if s.ledger.callCount() != 1 || len(s.outboxFor(t, paymentID)) != 1 || s.paymentCount(t, paymentID) != 1 {
		t.Fatalf("ledger calls %d, outbox rows %d", s.ledger.callCount(), len(s.outboxFor(t, paymentID)))
	}
}

func TestDeclinedPaymentPublishesFailedEvent(t *testing.T) {
	e := loadEnv(t)
	s := newStack(t, e)
	token := guestToken(t, e)
	paymentID := ids.PaymentID(subject(t, token), "it-declined")
	s.cleanup(t, paymentID)

	status, out := s.post(t, token, "it-declined", `{"amount_minor":700,"currency":"IDR","scenario":"declined"}`)
	if status != http.StatusCreated || out["outcome"] != "failed" {
		t.Fatalf("status %d body %v", status, out)
	}
	rows := s.outboxFor(t, paymentID)
	if len(rows) != 1 || rows[0].eventType != "payment.failed.v1" || rows[0].deliveries != 2 || s.ledger.callCount() != 0 {
		t.Fatalf("rows %+v ledger calls %d", rows, s.ledger.callCount())
	}
}

func TestLedgerFailureStoresNothing(t *testing.T) {
	e := loadEnv(t)
	s := newStack(t, e)
	token := guestToken(t, e)
	paymentID := ids.PaymentID(subject(t, token), "it-ledger-down")
	s.cleanup(t, paymentID)

	s.ledger.setStatus(http.StatusServiceUnavailable)
	status, out := s.post(t, token, "it-ledger-down", `{"amount_minor":1250,"currency":"USD","scenario":"success"}`)
	if status != http.StatusBadGateway || out["error"] != "ledger_unavailable" {
		t.Fatalf("status %d body %v", status, out)
	}
	if s.paymentCount(t, paymentID) != 0 || len(s.outboxFor(t, paymentID)) != 0 {
		t.Fatal("a payment or event was stored after the ledger failed")
	}
}

func TestPaymentAndOutboxRollBackTogether(t *testing.T) {
	e := loadEnv(t)
	s := newStack(t, e)
	const user = "6f1c7d0e-0000-4000-8000-0000000000ff"
	paymentID := ids.PaymentID(user, "it-rollback")
	s.cleanup(t, paymentID)

	p := payments.Payment{
		ID: paymentID, UserID: user, IdempotencyKey: "it-rollback",
		AmountMinor: 10, Currency: "USD", Scenario: "declined", Outcome: "failed", CreatedAt: time.Now(),
	}
	// eventbus.publish rejects an envelope without an id, so the outbox insert fails.
	invalid := []byte(`{"specversion":"1.0","source":"payment-service","type":"payment.failed.v1","data":{"payment_id":"` + paymentID + `"}}`)
	if _, _, err := s.store.Insert(context.Background(), p, ids.NewV4(), "payment.failed.v1", invalid); err == nil {
		t.Fatal("insert with an invalid envelope succeeded")
	}
	if s.paymentCount(t, paymentID) != 0 || len(s.outboxFor(t, paymentID)) != 0 {
		t.Fatal("the payment was kept although its event was rejected")
	}
}
