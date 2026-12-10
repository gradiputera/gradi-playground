package payments

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gradiputera/gradi-playground/services/payment-service/internal/trace"
)

// TokenSigner issues service tokens for ledger-service.
type TokenSigner interface {
	Sign(userID string, now time.Time) (string, error)
}

// HTTPLedger calls ledger-service's `POST /ledger/postings` with a service token.
type HTTPLedger struct {
	BaseURL string
	Signer  TokenSigner
	Client  *http.Client
}

// Post sends one posting. Any transport error, timeout or non-2xx answer is an error.
func (l *HTTPLedger) Post(ctx context.Context, userID string, posting Posting, tc trace.Context) error {
	token, err := l.Signer.Sign(userID, time.Now())
	if err != nil {
		return fmt.Errorf("sign service token: %w", err)
	}
	body, err := json.Marshal(posting)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(l.BaseURL, "/")+"/ledger/postings", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("traceparent", tc.Traceparent)
	req.Header.Set("baggage", tc.Baggage())

	client := l.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("ledger answered %d", resp.StatusCode)
	}
	return nil
}
