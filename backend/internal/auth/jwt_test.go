package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"splitpay/backend/internal/clock"
)

func testKeys() map[string][]byte {
	return map[string][]byte{
		"k1": []byte("0123456789abcdef0123456789abcdef"),
		"k2": []byte("fedcba9876543210fedcba9876543210"),
	}
}

func TestJWTIssueAndVerify(t *testing.T) {
	clk := clock.NewFakeClock(time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC))
	mgr, err := NewJWTManager(testKeys(), "k1", "splitpay-api", "splitpay-mobile", 15*time.Minute, clk)
	if err != nil {
		t.Fatalf("NewJWTManager failed: %v", err)
	}

	uid := uuid.New()
	sid := uuid.New()

	tok, expiresIn, err := mgr.IssueAccessToken(uid, sid)
	if err != nil {
		t.Fatalf("IssueAccessToken failed: %v", err)
	}
	if expiresIn != 900 {
		t.Fatalf("expected expiresIn 900, got %d", expiresIn)
	}

	verified, err := mgr.VerifyAccessToken(tok)
	if err != nil {
		t.Fatalf("VerifyAccessToken failed: %v", err)
	}
	if verified.UserID != uid || verified.SessionID != sid || verified.KeyID != "k1" {
		t.Fatalf("unexpected verified claims: %+v", verified)
	}

	// Advance past expiry using fake clock.
	clk.Advance(16 * time.Minute)
	if _, err := mgr.VerifyAccessToken(tok); err == nil {
		t.Fatalf("expected expired JWT to fail verification")
	}
}

func TestJWTKeyRotation(t *testing.T) {
	clk := clock.NewFakeClock(time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC))
	keys := testKeys()

	mgrK1, err := NewJWTManager(keys, "k1", "splitpay-api", "splitpay-mobile", 15*time.Minute, clk)
	if err != nil {
		t.Fatalf("NewJWTManager k1 failed: %v", err)
	}
	mgrK2, err := NewJWTManager(keys, "k2", "splitpay-api", "splitpay-mobile", 15*time.Minute, clk)
	if err != nil {
		t.Fatalf("NewJWTManager k2 failed: %v", err)
	}

	uid := uuid.New()
	sid := uuid.New()

	tokK1, _, err := mgrK1.IssueAccessToken(uid, sid)
	if err != nil {
		t.Fatalf("issue k1 failed: %v", err)
	}

	// Rotated server with active k2 must still verify existing k1 tokens.
	verified, err := mgrK2.VerifyAccessToken(tokK1)
	if err != nil {
		t.Fatalf("expected mgrK2 to verify k1 token, got err: %v", err)
	}
	if verified.KeyID != "k1" {
		t.Fatalf("expected kid k1, got %q", verified.KeyID)
	}

	// Once k1 is retired from key ring, k1 tokens must be rejected while k2 works.
	mgrK2Only, err := NewJWTManager(map[string][]byte{"k2": keys["k2"]}, "k2", "splitpay-api", "splitpay-mobile", 15*time.Minute, clk)
	if err != nil {
		t.Fatalf("NewJWTManager k2-only failed: %v", err)
	}
	if _, err := mgrK2Only.VerifyAccessToken(tokK1); err == nil {
		t.Fatalf("expected retired k1 token to be rejected")
	}

	tokK2, _, err := mgrK2Only.IssueAccessToken(uid, sid)
	if err != nil {
		t.Fatalf("issue k2 failed: %v", err)
	}
	if _, err := mgrK2Only.VerifyAccessToken(tokK2); err != nil {
		t.Fatalf("expected k2 token to verify: %v", err)
	}
}

func TestJWTRejectsAlgorithmAndClaimTampering(t *testing.T) {
	clk := clock.NewFakeClock(time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC))
	keys := testKeys()
	mgr, err := NewJWTManager(keys, "k1", "splitpay-api", "splitpay-mobile", 15*time.Minute, clk)
	if err != nil {
		t.Fatalf("NewJWTManager failed: %v", err)
	}

	now := clk.Now()
	validClaims := func() AccessClaims {
		return AccessClaims{
			SessionID: uuid.NewString(),
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer:    "splitpay-api",
				Subject:   uuid.NewString(),
				Audience:  jwt.ClaimStrings{"splitpay-mobile"},
				ExpiresAt: jwt.NewNumericDate(now.Add(15 * time.Minute)),
				IssuedAt:  jwt.NewNumericDate(now),
				ID:        uuid.NewString(),
			},
		}
	}

	// 1. alg: none
	noneTok := jwt.NewWithClaims(jwt.SigningMethodNone, validClaims())
	noneTok.Header["kid"] = "k1"
	noneSigned, err := noneTok.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("sign alg=none: %v", err)
	}
	if _, err := mgr.VerifyAccessToken(noneSigned); err == nil {
		t.Fatalf("expected alg=none JWT to be rejected")
	}

	// 2. alg: RS256
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	rsTok := jwt.NewWithClaims(jwt.SigningMethodRS256, validClaims())
	rsTok.Header["kid"] = "k1"
	rsSigned, err := rsTok.SignedString(rsaKey)
	if err != nil {
		t.Fatalf("sign RS256: %v", err)
	}
	if _, err := mgr.VerifyAccessToken(rsSigned); err == nil {
		t.Fatalf("expected RS256 JWT to be rejected")
	}

	// 3. Wrong issuer
	c := validClaims()
	c.Issuer = "other-issuer"
	badIss := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
	badIss.Header["kid"] = "k1"
	s, _ := badIss.SignedString(keys["k1"])
	if _, err := mgr.VerifyAccessToken(s); err == nil {
		t.Fatalf("expected wrong iss to be rejected")
	}

	// 4. Wrong audience
	c = validClaims()
	c.Audience = jwt.ClaimStrings{"other-audience"}
	badAud := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
	badAud.Header["kid"] = "k1"
	s, _ = badAud.SignedString(keys["k1"])
	if _, err := mgr.VerifyAccessToken(s); err == nil {
		t.Fatalf("expected wrong aud to be rejected")
	}

	// 5. Missing sid
	c = validClaims()
	c.SessionID = ""
	noSID := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
	noSID.Header["kid"] = "k1"
	s, _ = noSID.SignedString(keys["k1"])
	if _, err := mgr.VerifyAccessToken(s); err == nil {
		t.Fatalf("expected missing sid to be rejected")
	}

	// 6. Unknown kid
	unkKID := jwt.NewWithClaims(jwt.SigningMethodHS256, validClaims())
	unkKID.Header["kid"] = "k99"
	s, _ = unkKID.SignedString(keys["k1"])
	if _, err := mgr.VerifyAccessToken(s); err == nil {
		t.Fatalf("expected unknown kid to be rejected")
	}

	// 7. Missing kid header
	noKID := jwt.NewWithClaims(jwt.SigningMethodHS256, validClaims())
	s, _ = noKID.SignedString(keys["k1"])
	if _, err := mgr.VerifyAccessToken(s); err == nil {
		t.Fatalf("expected missing kid header to be rejected")
	}
}
