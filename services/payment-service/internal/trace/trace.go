// Package trace derives the W3C trace context and the logical site (DC or DRC, ADR 0012) that
// payment-service puts on its outbound calls and events.
package trace

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
)

// Context is the trace context and site of one request.
type Context struct {
	// Traceparent is the W3C traceparent for outbound calls and events: the caller's trace id and
	// flags with a new span id, or a new trace.
	Traceparent string
	// Site is "DC" or "DRC".
	Site string
}

var traceparentPattern = regexp.MustCompile(`^00-([0-9a-f]{32})-([0-9a-f]{16})-([0-9a-f]{2})$`)

const zeroTraceID = "00000000000000000000000000000000"

// FromRequest reads the `traceparent` and `baggage` headers of r.
func FromRequest(r *http.Request) Context {
	return Context{
		Traceparent: childTraceparent(r.Header.Get("traceparent")),
		Site:        siteFromBaggage(r.Header.Values("baggage")),
	}
}

// Baggage is the `baggage` header value that carries the site to downstream services.
func (c Context) Baggage() string { return "site=" + c.Site }

func childTraceparent(incoming string) string {
	if m := traceparentPattern.FindStringSubmatch(incoming); m != nil && m[1] != zeroTraceID {
		return "00-" + m[1] + "-" + randomHex(8) + "-" + m[3]
	}
	return "00-" + randomHex(16) + "-" + randomHex(8) + "-01"
}

// siteFromBaggage returns "DRC" when a baggage member is site=DRC, and "DC" otherwise.
func siteFromBaggage(headers []string) string {
	for _, header := range headers {
		for _, member := range strings.Split(header, ",") {
			keyValue, _, _ := strings.Cut(member, ";") // drop member properties
			key, value, found := strings.Cut(keyValue, "=")
			if found && strings.TrimSpace(key) == "site" && strings.TrimSpace(value) == "DRC" {
				return "DRC"
			}
		}
	}
	return "DC"
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand: " + err.Error()) // never fails on supported platforms
	}
	return hex.EncodeToString(b)
}
