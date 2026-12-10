package servicetoken_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/gradiputera/gradi-playground/services/payment-service/internal/servicetoken"
)

// pkcs8PEM encodes a freshly generated key; tests never use a stored key.
func pkcs8PEM(t *testing.T, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func TestSignedTokenHasServiceClaims(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// One-line form with literal \n, as stored in an environment variable.
	oneLine := strings.ReplaceAll(pkcs8PEM(t, key), "\n", `\n`)
	signer, err := servicetoken.NewSigner(oneLine)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	raw, err := signer.Sign("6f1c7d0e-0000-4000-8000-000000000001", now)
	if err != nil {
		t.Fatal(err)
	}

	claims := jwt.MapClaims{}
	token, err := jwt.NewParser(
		jwt.WithValidMethods([]string{"ES256"}),
		jwt.WithIssuer("payment-service"),
		jwt.WithAudience("ledger-service"),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
	).ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil })
	if err != nil || !token.Valid {
		t.Fatalf("token does not verify: %v", err)
	}
	if token.Header["alg"] != "ES256" || token.Header["typ"] != "JWT" {
		t.Fatalf("header %v", token.Header)
	}
	if claims["sub"] != "6f1c7d0e-0000-4000-8000-000000000001" {
		t.Fatalf("sub %v", claims["sub"])
	}
	act, ok := claims["act"].(map[string]any)
	if !ok || act["sub"] != "payment-service" {
		t.Fatalf("act %v", claims["act"])
	}
	iat, _ := claims["iat"].(float64)
	exp, _ := claims["exp"].(float64)
	if int64(iat) != now.Unix() || int64(exp-iat) != 60 {
		t.Fatalf("iat %v exp %v", iat, exp)
	}
	if jti, _ := claims["jti"].(string); len(jti) != 36 {
		t.Fatalf("jti %v", claims["jti"])
	}
	other, _ := signer.Sign("6f1c7d0e-0000-4000-8000-000000000001", now)
	if other == raw {
		t.Fatal("two tokens are identical; jti must differ")
	}
}

func TestRejectsWrongKeys(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sec1, err := x509.MarshalECPrivateKey(p256)
	if err != nil {
		t.Fatal(err)
	}
	for name, input := range map[string]string{
		"empty":        "",
		"not pem":      "not a key",
		"rsa":          pkcs8PEM(t, rsaKey),
		"p-384":        pkcs8PEM(t, p384),
		"sec1, not p8": string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: sec1})),
	} {
		if _, err := servicetoken.NewSigner(input); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}
