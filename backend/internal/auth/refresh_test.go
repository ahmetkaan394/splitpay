package auth

import (
	"encoding/base64"
	"testing"
)

func TestGenerateAndHashRefreshToken(t *testing.T) {
	raw1, hash1, err := GenerateRefreshToken()
	if err != nil {
		t.Fatalf("GenerateRefreshToken failed: %v", err)
	}
	raw2, hash2, err := GenerateRefreshToken()
	if err != nil {
		t.Fatalf("second GenerateRefreshToken failed: %v", err)
	}

	if raw1 == raw2 || hash1 == hash2 {
		t.Fatalf("expected unique random refresh tokens")
	}
	if len(hash1) != 64 {
		t.Fatalf("expected 64-char SHA-256 hex digest, got len %d", len(hash1))
	}
	if HashRefreshToken(raw1) != hash1 {
		t.Fatalf("HashRefreshToken is not deterministic")
	}

	decoded, err := base64.RawURLEncoding.DecodeString(raw1)
	if err != nil {
		t.Fatalf("expected valid base64url token, got err: %v", err)
	}
	if len(decoded) != RefreshTokenEntropyBytes {
		t.Fatalf("expected %d bytes of entropy, got %d", RefreshTokenEntropyBytes, len(decoded))
	}
}
