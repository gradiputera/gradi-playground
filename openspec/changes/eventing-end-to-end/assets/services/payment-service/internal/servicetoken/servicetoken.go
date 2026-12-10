// Package servicetoken issues the short-lived tokens payment-service presents to ledger-service
// (ADR 0015). Supabase Free has no authorization server for machine clients, so the calling service
// signs the token itself with its own EC P-256 key; ledger-service verifies it with the matching
// public key. The `act` claim (RFC 8693) names payment-service as the actor and `sub` is the user it
// acts for.
package servicetoken

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/gradiputera/gradi-playground/services/payment-service/internal/ids"
)

const (
	// Issuer is the `iss` claim and the actor name.
	Issuer = "payment-service"
	// Audience is the `aud` claim: the only service that accepts these tokens.
	Audience = "ledger-service"
	// Lifetime is how long a token is valid.
	Lifetime = 60 * time.Second
)

// Signer signs service tokens.
type Signer struct {
	key *ecdsa.PrivateKey
}

// ParsePrivateKey reads a PKCS#8 PEM EC P-256 private key. Literal `\n` sequences are accepted in
// place of newlines, so the key can be stored as a one-line environment variable.
func ParsePrivateKey(pemText string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(strings.ReplaceAll(pemText, `\n`, "\n")))
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("service token key: expected a PKCS#8 PEM block (BEGIN PRIVATE KEY)")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("service token key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("service token key: expected an EC P-256 key")
	}
	return key, nil
}

// NewSigner builds a Signer from a PKCS#8 PEM EC P-256 private key.
func NewSigner(pemText string) (*Signer, error) {
	key, err := ParsePrivateKey(pemText)
	if err != nil {
		return nil, err
	}
	return &Signer{key: key}, nil
}

// Sign returns a token for ledger-service that acts for userID, valid from now for Lifetime.
func (s *Signer) Sign(userID string, now time.Time) (string, error) {
	claims := jwt.MapClaims{
		"iss": Issuer,
		"aud": Audience,
		"sub": userID,
		"act": map[string]string{"sub": Issuer},
		"iat": now.Unix(),
		"exp": now.Add(Lifetime).Unix(),
		"jti": ids.NewV4(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodES256, claims).SignedString(s.key)
}
