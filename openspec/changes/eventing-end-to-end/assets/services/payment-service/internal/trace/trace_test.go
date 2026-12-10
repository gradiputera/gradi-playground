package trace_test

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/gradiputera/gradi-playground/services/payment-service/internal/trace"
)

var traceparent = regexp.MustCompile(`^00-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)

func fromHeaders(headers map[string][]string) trace.Context {
	r := httptest.NewRequest("POST", "/payments", nil)
	for k, values := range headers {
		for _, v := range values {
			r.Header.Add(k, v)
		}
	}
	return trace.FromRequest(r)
}

func TestKeepsIncomingTraceWithNewSpan(t *testing.T) {
	in := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	got := fromHeaders(map[string][]string{"traceparent": {in}}).Traceparent
	if !traceparent.MatchString(got) {
		t.Fatalf("invalid traceparent %q", got)
	}
	if !strings.HasPrefix(got, "00-4bf92f3577b34da6a3ce929d0e0e4736-") || !strings.HasSuffix(got, "-01") {
		t.Fatalf("trace id or flags not kept: %q", got)
	}
	if strings.Contains(got, "00f067aa0ba902b7") {
		t.Fatalf("span id not replaced: %q", got)
	}
}

func TestStartsNewTraceForMissingOrInvalidHeader(t *testing.T) {
	for _, in := range []string{
		"",
		"garbage",
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01", // all-zero trace id
		"01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", // unknown version
		"00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01", // upper case
	} {
		got := fromHeaders(map[string][]string{"traceparent": {in}}).Traceparent
		if !traceparent.MatchString(got) || strings.Contains(got, "4bf92f3577b34da6") || !strings.HasSuffix(got, "-01") {
			t.Fatalf("input %q: got %q", in, got)
		}
	}
}

func TestSiteFromBaggage(t *testing.T) {
	cases := []struct {
		headers []string
		want    string
	}{
		{nil, "DC"},
		{[]string{"site=DRC"}, "DRC"},
		{[]string{"userId=x, site = DRC ;prop=1"}, "DRC"},
		{[]string{"a=b", "site=DRC"}, "DRC"},
		{[]string{"site=DC"}, "DC"},
		{[]string{"site=drc"}, "DC"},
		{[]string{"mysite=DRC"}, "DC"},
	}
	for _, c := range cases {
		got := fromHeaders(map[string][]string{"baggage": c.headers})
		if got.Site != c.want {
			t.Fatalf("baggage %q: site %q, want %q", c.headers, got.Site, c.want)
		}
		if got.Baggage() != "site="+c.want {
			t.Fatalf("Baggage() = %q", got.Baggage())
		}
	}
}
