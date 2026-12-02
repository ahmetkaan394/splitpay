package auth

import (
	"strings"
	"testing"
)

func TestPasswordHasherHashAndVerify(t *testing.T) {
	hasher, err := NewPasswordHasher(DefaultArgon2Params())
	if err != nil {
		t.Fatalf("NewPasswordHasher failed: %v", err)
	}

	password := "Correct-Horse-Battery-Staple-2026!"
	hash1, err := hasher.Hash(password)
	if err != nil {
		t.Fatalf("Hash failed: %v", err)
	}
	hash2, err := hasher.Hash(password)
	if err != nil {
		t.Fatalf("second Hash failed: %v", err)
	}

	if !strings.HasPrefix(hash1, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected PHC prefix: %s", hash1)
	}
	if hash1 == hash2 {
		t.Fatalf("expected distinct per-password salts, got identical hashes")
	}
	if strings.Contains(hash1, password) {
		t.Fatalf("hash must never contain plaintext password")
	}

	ok, err := hasher.Verify(password, hash1)
	if err != nil || !ok {
		t.Fatalf("expected valid password to verify, ok=%v err=%v", ok, err)
	}

	ok, err = hasher.Verify("Wrong-Password-2026!", hash1)
	if err != nil || ok {
		t.Fatalf("expected wrong password to fail verification, ok=%v err=%v", ok, err)
	}

	// Ensure dummy verification completes cleanly without panic or error.
	hasher.VerifyDummy("any-candidate-password")
}

func TestPasswordHasherRejectsMalformedPHC(t *testing.T) {
	hasher, err := NewPasswordHasher(DefaultArgon2Params())
	if err != nil {
		t.Fatalf("NewPasswordHasher failed: %v", err)
	}

	malformed := []string{
		"",
		"$bcrypt$v=1$abc",
		"$argon2id$v=18$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaGhhc2g",
		"$argon2id$v=19$m=0,t=2,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaGhhc2g",
		"$argon2id$v=19$m=19456,t=2,p=1$not-valid-base64!!!$abc",
	}

	for _, candidate := range malformed {
		ok, err := hasher.Verify("some-password-1234", candidate)
		if err == nil || ok {
			t.Fatalf("expected error for malformed PHC %q, got ok=%v err=%v", candidate, ok, err)
		}
	}
}
