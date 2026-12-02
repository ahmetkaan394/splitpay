package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

const RefreshTokenEntropyBytes = 32

// GenerateRefreshToken creates a cryptographically random 256-bit opaque refresh
// token (base64url without padding) and its 64-character lowercase hex SHA-256 digest.
func GenerateRefreshToken() (rawToken string, tokenHash string, err error) {
	buf := make([]byte, RefreshTokenEntropyBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate refresh token: %w", err)
	}
	raw := base64.RawURLEncoding.EncodeToString(buf)
	return raw, HashRefreshToken(raw), nil
}

// HashRefreshToken returns the 64-character lowercase hex SHA-256 digest of rawToken.
func HashRefreshToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}
