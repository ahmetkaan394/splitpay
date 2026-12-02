package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"splitpay/backend/internal/auth"
	"splitpay/backend/internal/domain"
)

func TestAuthStoreCreateRotateReplayLogoutIntegration(t *testing.T) {
	db := openIntegrationTestDB(t)
	store := NewAuthStore(db)
	ctx := context.Background()

	hasher, err := auth.NewPasswordHasher(auth.DefaultArgon2Params())
	if err != nil {
		t.Fatalf("NewPasswordHasher: %v", err)
	}

	rawPassword := "Integration-Test-Password-2026!"
	pwHash, err := hasher.Hash(rawPassword)
	if err != nil {
		t.Fatalf("Hash password: %v", err)
	}

	rawT1, hashT1, err := auth.GenerateRefreshToken()
	if err != nil {
		t.Fatalf("GenerateRefreshToken: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	exp := now.Add(14 * 24 * time.Hour)

	user, sid, err := store.CreateUserWithSession(ctx, "alice@example.com", pwHash, "go-test", hashT1, now, exp)
	if err != nil {
		t.Fatalf("CreateUserWithSession: %v", err)
	}

	// Verify DB enforces normalized unique email constraint.
	_, _, err = store.CreateUserWithSession(ctx, "alice@example.com", pwHash, "go-test", auth.HashRefreshToken("other"), now, exp)
	if !errors.Is(err, domain.ErrEmailAlreadyExists) {
		t.Fatalf("expected ErrEmailAlreadyExists, got %v", err)
	}

	// Verify DB check constraint rejects non-normalized email directly.
	if _, err := db.ExecContext(ctx, `INSERT INTO users (email, password_hash) VALUES ('UPPER@Example.com', $1)`, pwHash); err == nil {
		t.Fatalf("expected DB CHECK constraint to reject non-normalized email")
	}

	// Verify no plaintext password or raw refresh token stored in PostgreSQL.
	var storedPWHash, storedTokenHash string
	if err := db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = $1`, user.ID).Scan(&storedPWHash); err != nil {
		t.Fatalf("query stored password hash: %v", err)
	}
	if !strings.HasPrefix(storedPWHash, "$argon2id$") || strings.Contains(storedPWHash, rawPassword) {
		t.Fatalf("unexpected stored password hash format")
	}
	if err := db.QueryRowContext(ctx, `SELECT token_hash FROM refresh_tokens WHERE session_id = $1`, sid).Scan(&storedTokenHash); err != nil {
		t.Fatalf("query stored token hash: %v", err)
	}
	if len(storedTokenHash) != 64 || storedTokenHash != hashT1 || strings.Contains(storedTokenHash, rawT1) {
		t.Fatalf("unexpected stored refresh token hash")
	}

	// Active session check passes.
	if _, err := store.GetActiveSession(ctx, sid, user.ID, now.Add(time.Minute)); err != nil {
		t.Fatalf("expected active session, got %v", err)
	}

	// Rotate T1 -> T2.
	_, hashT2, _ := auth.GenerateRefreshToken()
	res, err := store.RotateRefreshToken(ctx, hashT1, hashT2, now.Add(time.Minute), exp)
	if err != nil {
		t.Fatalf("RotateRefreshToken T1->T2: %v", err)
	}
	if res.UserID != user.ID || res.SessionID != sid {
		t.Fatalf("unexpected rotate result: %+v", res)
	}

	// Replay T1 -> must COMMIT family revocation and return ErrRefreshTokenReused.
	_, hashReplay, _ := auth.GenerateRefreshToken()
	replayRes, err := store.RotateRefreshToken(ctx, hashT1, hashReplay, now.Add(2*time.Minute), exp)
	if !errors.Is(err, domain.ErrRefreshTokenReused) {
		t.Fatalf("expected ErrRefreshTokenReused, got %v", err)
	}
	if replayRes.SessionID != sid || replayRes.UserID != user.ID {
		t.Fatalf("expected replay result with user/session IDs, got %+v", replayRes)
	}

	// Verify session revocation committed to PostgreSQL.
	var revokedReason sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT revoked_reason FROM auth_sessions WHERE id = $1`, sid).Scan(&revokedReason); err != nil {
		t.Fatalf("query revoked_reason: %v", err)
	}
	if !revokedReason.Valid || revokedReason.String != domain.RevokedReasonRefreshTokenReuse {
		t.Fatalf("expected revoked_reason=%q, got %+v", domain.RevokedReasonRefreshTokenReuse, revokedReason)
	}

	// Active session check must now fail immediately.
	if _, err := store.GetActiveSession(ctx, sid, user.ID, now.Add(3*time.Minute)); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized after replay revocation, got %v", err)
	}

	// T2 must also be rejected now.
	_, hashT3, _ := auth.GenerateRefreshToken()
	if _, err := store.RotateRefreshToken(ctx, hashT2, hashT3, now.Add(3*time.Minute), exp); !errors.Is(err, domain.ErrRefreshTokenReused) {
		t.Fatalf("expected T2 rejected as revoked after family revocation, got %v", err)
	}
}

func TestAuthStoreConcurrentRefreshRaceIntegration(t *testing.T) {
	db := openIntegrationTestDB(t)
	store := NewAuthStore(db)
	ctx := context.Background()

	hasher, err := auth.NewPasswordHasher(auth.DefaultArgon2Params())
	if err != nil {
		t.Fatalf("NewPasswordHasher: %v", err)
	}
	pwHash, err := hasher.Hash("Concurrent-Race-Password-2026!")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}

	_, hashT1, _ := auth.GenerateRefreshToken()
	now := time.Now().UTC().Truncate(time.Microsecond)
	exp := now.Add(14 * 24 * time.Hour)

	user, sid, err := store.CreateUserWithSession(ctx, "race@example.com", pwHash, "go-test", hashT1, now, exp)
	if err != nil {
		t.Fatalf("CreateUserWithSession: %v", err)
	}

	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	var succeeded atomic.Int32
	var reused atomic.Int32
	var unexpectedErrs atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, nextHash, _ := auth.GenerateRefreshToken()
			<-start
			_, err := store.RotateRefreshToken(ctx, hashT1, nextHash, now.Add(time.Minute), exp)
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, domain.ErrRefreshTokenReused):
				reused.Add(1)
			default:
				unexpectedErrs.Add(1)
				t.Errorf("unexpected concurrent rotate error: %v", err)
			}
		}()
	}

	close(start)
	wg.Wait()

	if unexpectedErrs.Load() != 0 {
		t.Fatalf("encountered %d unexpected errors (e.g., deadlock)", unexpectedErrs.Load())
	}
	if succeeded.Load() != 1 {
		t.Fatalf("expected exactly 1 winning rotation, got %d", succeeded.Load())
	}
	if reused.Load() != workers-1 {
		t.Fatalf("expected %d replay revocations, got %d", workers-1, reused.Load())
	}

	// Verify session family was revoked cleanly with zero active unrevoked tokens remaining.
	var activeTokens int
	if err := db.QueryRowContext(
		ctx,
		`SELECT count(*) FROM refresh_tokens WHERE session_id = $1 AND used_at IS NULL AND revoked_at IS NULL`,
		sid,
	).Scan(&activeTokens); err != nil {
		t.Fatalf("count active refresh tokens: %v", err)
	}
	if activeTokens != 0 {
		t.Fatalf("expected 0 active refresh tokens after concurrent replay revocation, got %d", activeTokens)
	}

	if _, err := store.GetActiveSession(ctx, sid, user.ID, now.Add(2*time.Minute)); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected session revoked after concurrent replay, got %v", err)
	}
}
