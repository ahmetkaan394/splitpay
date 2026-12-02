package service

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"splitpay/backend/internal/auth"
	"splitpay/backend/internal/clock"
	"splitpay/backend/internal/domain"
	"splitpay/backend/internal/store/postgres"
)

type stubAuthRepo struct {
	usersByEmail map[string]domain.User
	usersByID    map[uuid.UUID]domain.User
	sessions     map[uuid.UUID]domain.AuthSession
	tokensByHash map[string]*domain.RefreshToken
}

func newStubAuthRepo() *stubAuthRepo {
	return &stubAuthRepo{
		usersByEmail: make(map[string]domain.User),
		usersByID:    make(map[uuid.UUID]domain.User),
		sessions:     make(map[uuid.UUID]domain.AuthSession),
		tokensByHash: make(map[string]*domain.RefreshToken),
	}
}

func (r *stubAuthRepo) CreateUserWithSession(_ context.Context, email, passwordHash, userAgent, refreshTokenHash string, now, sessionExpiresAt time.Time) (domain.User, uuid.UUID, error) {
	if _, exists := r.usersByEmail[email]; exists {
		return domain.User{}, uuid.Nil, domain.ErrEmailAlreadyExists
	}
	u := domain.User{ID: uuid.New(), Email: email, PasswordHash: passwordHash, CreatedAt: now, UpdatedAt: now}
	r.usersByEmail[email] = u
	r.usersByID[u.ID] = u
	sid := uuid.New()
	r.sessions[sid] = domain.AuthSession{ID: sid, UserID: u.ID, UserAgent: userAgent, CreatedAt: now, ExpiresAt: sessionExpiresAt}
	r.tokensByHash[refreshTokenHash] = &domain.RefreshToken{ID: uuid.New(), SessionID: sid, TokenHash: refreshTokenHash, CreatedAt: now, ExpiresAt: sessionExpiresAt}
	return u, sid, nil
}

func (r *stubAuthRepo) CreateSessionWithRefreshToken(_ context.Context, userID uuid.UUID, userAgent, refreshTokenHash string, now, sessionExpiresAt time.Time) (uuid.UUID, error) {
	sid := uuid.New()
	r.sessions[sid] = domain.AuthSession{ID: sid, UserID: userID, UserAgent: userAgent, CreatedAt: now, ExpiresAt: sessionExpiresAt}
	r.tokensByHash[refreshTokenHash] = &domain.RefreshToken{ID: uuid.New(), SessionID: sid, TokenHash: refreshTokenHash, CreatedAt: now, ExpiresAt: sessionExpiresAt}
	return sid, nil
}

func (r *stubAuthRepo) FindUserByEmail(_ context.Context, normalizedEmail string) (domain.User, error) {
	u, ok := r.usersByEmail[normalizedEmail]
	if !ok {
		return domain.User{}, domain.ErrNotFound
	}
	return u, nil
}

func (r *stubAuthRepo) FindUserByID(_ context.Context, userID uuid.UUID) (domain.User, error) {
	u, ok := r.usersByID[userID]
	if !ok {
		return domain.User{}, domain.ErrNotFound
	}
	return u, nil
}

func (r *stubAuthRepo) GetActiveSession(_ context.Context, sessionID, userID uuid.UUID, now time.Time) (domain.AuthSession, error) {
	sess, ok := r.sessions[sessionID]
	if !ok || sess.UserID != userID || sess.RevokedAt != nil || !sess.ExpiresAt.After(now) {
		return domain.AuthSession{}, domain.ErrUnauthorized
	}
	return sess, nil
}

func (r *stubAuthRepo) RotateRefreshToken(_ context.Context, presentedHash, newHash string, now, newExpiresAt time.Time) (postgres.RotateResult, error) {
	tok, ok := r.tokensByHash[presentedHash]
	if !ok {
		return postgres.RotateResult{}, domain.ErrInvalidRefreshToken
	}
	sess := r.sessions[tok.SessionID]
	if tok.UsedAt != nil || tok.RevokedAt != nil || sess.RevokedAt != nil {
		reason := domain.RevokedReasonRefreshTokenReuse
		sess.RevokedAt = &now
		sess.RevokedReason = &reason
		r.sessions[sess.ID] = sess
		for _, t := range r.tokensByHash {
			if t.SessionID == sess.ID && t.RevokedAt == nil {
				t.RevokedAt = &now
			}
		}
		return postgres.RotateResult{UserID: sess.UserID, SessionID: sess.ID}, domain.ErrRefreshTokenReused
	}
	if !tok.ExpiresAt.After(now) || !sess.ExpiresAt.After(now) {
		return postgres.RotateResult{}, domain.ErrInvalidRefreshToken
	}
	newID := uuid.New()
	r.tokensByHash[newHash] = &domain.RefreshToken{ID: newID, SessionID: sess.ID, TokenHash: newHash, CreatedAt: now, ExpiresAt: newExpiresAt}
	tok.UsedAt = &now
	tok.ReplacedByID = &newID
	return postgres.RotateResult{UserID: sess.UserID, SessionID: sess.ID}, nil
}

func (r *stubAuthRepo) RevokeSessionByTokenHash(_ context.Context, tokenHash string, now time.Time) error {
	tok, ok := r.tokensByHash[tokenHash]
	if !ok {
		return nil
	}
	sess := r.sessions[tok.SessionID]
	reason := domain.RevokedReasonLogout
	sess.RevokedAt = &now
	sess.RevokedReason = &reason
	r.sessions[sess.ID] = sess
	for _, t := range r.tokensByHash {
		if t.SessionID == sess.ID && t.RevokedAt == nil {
			t.RevokedAt = &now
		}
	}
	return nil
}

func newTestAuthService(t *testing.T, logBuf *bytes.Buffer) (*AuthService, *stubAuthRepo, *auth.JWTManager, *clock.FakeClock) {
	t.Helper()
	clk := clock.NewFakeClock(time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC))
	hasher, err := auth.NewPasswordHasher(auth.DefaultArgon2Params())
	if err != nil {
		t.Fatalf("NewPasswordHasher: %v", err)
	}
	keys := map[string][]byte{"k1": []byte("0123456789abcdef0123456789abcdef")}
	jwtMgr, err := auth.NewJWTManager(keys, "k1", "splitpay-api", "splitpay-mobile", 15*time.Minute, clk)
	if err != nil {
		t.Fatalf("NewJWTManager: %v", err)
	}
	logger := slog.New(slog.NewJSONHandler(logBuf, nil))
	repo := newStubAuthRepo()
	svc := NewAuthService(repo, hasher, jwtMgr, clk, 336*time.Hour, logger)
	return svc, repo, jwtMgr, clk
}

func TestAuthServiceRegisterLoginRefreshReplayAndNonDisclosure(t *testing.T) {
	var logs bytes.Buffer
	svc, _, jwtMgr, _ := newTestAuthService(t, &logs)
	ctx := context.Background()

	password := "SuperSecretPassphrase2026!"
	reg, err := svc.Register(ctx, "  Alice@Example.COM  ", password, "unit-test")
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if reg.User.Email != "alice@example.com" {
		t.Fatalf("expected normalized email, got %q", reg.User.Email)
	}

	// Duplicate email normalized rejected.
	if _, err := svc.Register(ctx, "ALICE@example.com", password, "unit-test"); !errors.Is(err, domain.ErrEmailAlreadyExists) {
		t.Fatalf("expected ErrEmailAlreadyExists, got %v", err)
	}

	// Unknown email and wrong password both return ErrInvalidCredentials.
	if _, err := svc.Login(ctx, "unknown@example.com", password, "unit-test"); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for unknown email, got %v", err)
	}
	if _, err := svc.Login(ctx, "alice@example.com", "WrongPassword2026!", "unit-test"); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for wrong password, got %v", err)
	}

	// Rotate T1 -> T2.
	t1 := reg.Tokens.RefreshToken
	rotated, err := svc.Refresh(ctx, t1)
	if err != nil {
		t.Fatalf("Refresh T1 failed: %v", err)
	}

	// Replay T1 -> logs warning without secret and returns ErrInvalidRefreshToken.
	if _, err := svc.Refresh(ctx, t1); !errors.Is(err, domain.ErrInvalidRefreshToken) {
		t.Fatalf("expected ErrInvalidRefreshToken on replay, got %v", err)
	}

	// T2 must now also fail and active session check must fail.
	if _, err := svc.Refresh(ctx, rotated.RefreshToken); !errors.Is(err, domain.ErrInvalidRefreshToken) {
		t.Fatalf("expected T2 to fail after family revocation, got %v", err)
	}
	verified, err := jwtMgr.VerifyAccessToken(rotated.AccessToken)
	if err != nil {
		t.Fatalf("VerifyAccessToken: %v", err)
	}
	if err := svc.VerifyActiveSession(ctx, verified.SessionID, verified.UserID); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected active session check to fail after replay revocation, got %v", err)
	}

	// Verify logs contain the replay event but NEVER contain password or tokens.
	logText := logs.String()
	if !strings.Contains(logText, "refresh_token_reuse_detected") {
		t.Fatalf("expected replay event in logs, got: %s", logText)
	}
	for _, secret := range []string{password, t1, rotated.RefreshToken, reg.Tokens.AccessToken, rotated.AccessToken} {
		if strings.Contains(logText, secret) {
			t.Fatalf("secret leaked into logs: %q", secret)
		}
	}
}
