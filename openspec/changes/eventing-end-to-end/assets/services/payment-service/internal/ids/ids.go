// Package ids creates the UUIDs payment-service needs: random ones for events and tokens, and a
// deterministic one per payment.
package ids

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
)

// NewV4 returns a random (version 4) UUID.
func NewV4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err)) // never fails on supported platforms
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return format(b)
}

// PaymentID derives the payment id from the caller and the idempotency key: the first 16 bytes of
// SHA-256(userID + "\n" + key), marked as a version 8 (custom) UUID. A retry with the same key
// therefore reaches ledger-service with the same payment id.
func PaymentID(userID, idempotencyKey string) string {
	sum := sha256.Sum256([]byte(userID + "\n" + idempotencyKey))
	var b [16]byte
	copy(b[:], sum[:16])
	b[6] = b[6]&0x0f | 0x80
	b[8] = b[8]&0x3f | 0x80
	return format(b)
}

func format(b [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
