package ids_test

import (
	"regexp"
	"testing"

	"github.com/gradiputera/gradi-playground/services/payment-service/internal/ids"
)

var (
	v4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	v8 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-8[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
)

func TestNewV4(t *testing.T) {
	a, b := ids.NewV4(), ids.NewV4()
	if !v4.MatchString(a) || !v4.MatchString(b) || a == b {
		t.Fatalf("got %q and %q", a, b)
	}
}

func TestPaymentIDIsDeterministic(t *testing.T) {
	user := "6f1c7d0e-0000-4000-8000-000000000001"
	a := ids.PaymentID(user, "key-1")
	if !v8.MatchString(a) {
		t.Fatalf("not a version 8 UUID: %q", a)
	}
	if b := ids.PaymentID(user, "key-1"); a != b {
		t.Fatalf("same input gave %q and %q", a, b)
	}
	if c := ids.PaymentID(user, "key-2"); c == a {
		t.Fatal("different keys gave the same id")
	}
	if d := ids.PaymentID("6f1c7d0e-0000-4000-8000-000000000002", "key-1"); d == a {
		t.Fatal("different users gave the same id")
	}
	// Fixed vector (computed independently), so the rule cannot change silently.
	if got, want := ids.PaymentID("u", "k"), "1b09740e-df59-866c-afba-200b35830f79"; got != want {
		t.Fatalf("PaymentID(u, k) = %q, want %q", got, want)
	}
}
