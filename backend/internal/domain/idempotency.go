package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// CanonicalPurchaseRequestHash returns the SHA-256 hex digest used for
// Idempotency-Key payload comparison.
//
// Input format: trimmedMerchant + "\x00" + decimalAmountCents + "\x00USD"
func CanonicalPurchaseRequestHash(merchant string, amountCents int64) string {
	payload := NormalizeMerchantName(merchant) + "\x00" + strconv.FormatInt(amountCents, 10) + "\x00" + CurrencyUSD
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}
