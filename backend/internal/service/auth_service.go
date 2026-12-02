package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"splitpay/backend/internal/auth"
	"splitpay/backend/internal/clock"
	"splitpay/backend/internal/domain"
	"splitpay/backend/internal/store/postgres"
)

// AuthRepository defines the persistence operations required by AuthService.
type AuthRepository interface {
	CreateUserWithSession(
		ctx context.Context,
		email string,
		passwordHash string,
		userAgent string,
		refreshTokenHash string,
		now time.Time,
		sessionExpiresAt time.Time,
	) (domain.User, uuid.UUID, error)
	CreateSessionWithRefreshToken(
		ctx context.Context,
		userID uuid.UUID,
		userAgent string,
		refreshTokenHash string,
		now time.Time,
		sessionExpiresAt time.Time,
	) (uuid.UUID, error)
	FindUserByEmail(ctx context.Context, normalizedEmail string) (domain.User, error)
	FindUserByID(ctx context.Context, userID uuid.UUID) (domain.User, error)
	GetActiveSession(ctx context.Context, sessionID, userID uuid.UUID, now time.Time) (domain.AuthSession, error)
	RotateRefreshToken(
		ctx context.Context,
		presentedTokenHash string,
		newTokenHash string,
		now time.Time,
		newTokenExpiresAt time.Time,
	) (postgres.RotateResult, error)
	RevokeSessionByTokenHash(ctx context.Context, tokenHash string, now time.Time) error
}

// AuthService coordinates account registration, login, session-bound JWT
// issuance, refresh-token rotation with replay revocation, and logout.
type AuthService struct {
	repo       AuthRepository
	hasher     *auth.PasswordHasher
	jwtManager *auth.JWTManager
	clk        clock.Clock
	refreshTTL time.Duration
	logger     *slog.Logger
}

// NewAuthService constructs an AuthService.
func NewAuthService(
	repo AuthRepository,
	hasher *auth.PasswordHasher,
	jwtManager *auth.JWTManager,
	clk clock.Clock,
	refreshTTL time.Duration,
	logger *slog.Logger,
) *AuthService {
	if clk == nil {
		clk = clock.RealClock{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &AuthService{
		repo:       repo,
		hasher:     hasher,
		jwtManager: jwtManager,
		clk:        clk,
		refreshTTL: refreshTTL,
		logger:     logger,
	}
}

// Register creates a new user account with a normalized unique email, Argon2id
// password hash, and an active session + token pair.
func (s *AuthService) Register(ctx context.Context, rawEmail, password, userAgent string) (domain.AuthResult, error) {
	email := domain.NormalizeEmail(rawEmail)
	if err := domain.ValidateEmail(email); err != nil {
		return domain.AuthResult{}, err
	}
	if err := domain.ValidatePassword(password); err != nil {
		return domain.AuthResult{}, err
	}

	passwordHash, err := s.hasher.Hash(password)
	if err != nil {
		return domain.AuthResult{}, fmt.Errorf("hash password: %w", err)
	}

	rawRefresh, refreshHash, err := auth.GenerateRefreshToken()
	if err != nil {
		return domain.AuthResult{}, fmt.Errorf("generate refresh token: %w", err)
	}

	now := s.clk.Now().UTC()
	sessionExpiresAt := now.Add(s.refreshTTL)

	user, sessionID, err := s.repo.CreateUserWithSession(
		ctx,
		email,
		passwordHash,
		userAgent,
		refreshHash,
		now,
		sessionExpiresAt,
	)
	if err != nil {
		return domain.AuthResult{}, err
	}

	accessToken, expiresIn, err := s.jwtManager.IssueAccessToken(user.ID, sessionID)
	if err != nil {
		return domain.AuthResult{}, fmt.Errorf("issue access token: %w", err)
	}

	return domain.AuthResult{
		User: user,
		Tokens: domain.TokenPair{
			AccessToken:  accessToken,
			TokenType:    "Bearer",
			ExpiresIn:    expiresIn,
			RefreshToken: rawRefresh,
		},
	}, nil
}

// Login authenticates an email/password pair and issues a new session + tokens.
// Unknown emails run a dummy Argon2id check and return the exact same
// ErrInvalidCredentials error as wrong passwords to deter account enumeration.
func (s *AuthService) Login(ctx context.Context, rawEmail, password, userAgent string) (domain.AuthResult, error) {
	email := domain.NormalizeEmail(rawEmail)
	if email == "" || password == "" || len(email) > domain.MaxEmailLength || len(password) > domain.MaxPasswordBytes {
		return domain.AuthResult{}, domain.ErrInvalidCredentials
	}

	user, err := s.repo.FindUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			s.hasher.VerifyDummy(password)
			return domain.AuthResult{}, domain.ErrInvalidCredentials
		}
		return domain.AuthResult{}, err
	}

	matched, err := s.hasher.Verify(password, user.PasswordHash)
	if err != nil || !matched {
		return domain.AuthResult{}, domain.ErrInvalidCredentials
	}

	rawRefresh, refreshHash, err := auth.GenerateRefreshToken()
	if err != nil {
		return domain.AuthResult{}, fmt.Errorf("generate refresh token: %w", err)
	}

	now := s.clk.Now().UTC()
	sessionExpiresAt := now.Add(s.refreshTTL)

	sessionID, err := s.repo.CreateSessionWithRefreshToken(
		ctx,
		user.ID,
		userAgent,
		refreshHash,
		now,
		sessionExpiresAt,
	)
	if err != nil {
		return domain.AuthResult{}, err
	}

	accessToken, expiresIn, err := s.jwtManager.IssueAccessToken(user.ID, sessionID)
	if err != nil {
		return domain.AuthResult{}, fmt.Errorf("issue access token: %w", err)
	}

	return domain.AuthResult{
		User: user,
		Tokens: domain.TokenPair{
			AccessToken:  accessToken,
			TokenType:    "Bearer",
			ExpiresIn:    expiresIn,
			RefreshToken: rawRefresh,
		},
	}, nil
}

// Refresh atomically rotates an opaque refresh token and mints a fresh
// session-bound access JWT.
//
// Lost-response policy: SplitPay does not implement a blind replay grace period.
// If a client loses the HTTP 200 response from a prior rotation and retries the
// old token, the database store revokes the entire session family and commits
// that revocation, forcing the client to clear local credentials and re-login.
func (s *AuthService) Refresh(ctx context.Context, rawRefreshToken string) (domain.TokenPair, error) {
	token := strings.TrimSpace(rawRefreshToken)
	if token == "" || len(token) > 256 {
		return domain.TokenPair{}, domain.ErrInvalidRefreshToken
	}

	presentedHash := auth.HashRefreshToken(token)
	newRawRefresh, newRefreshHash, err := auth.GenerateRefreshToken()
	if err != nil {
		return domain.TokenPair{}, fmt.Errorf("generate replacement refresh token: %w", err)
	}

	now := s.clk.Now().UTC()
	newExpiresAt := now.Add(s.refreshTTL)

	res, err := s.repo.RotateRefreshToken(ctx, presentedHash, newRefreshHash, now, newExpiresAt)
	if err != nil {
		if errors.Is(err, domain.ErrRefreshTokenReused) {
			s.logger.WarnContext(
				ctx,
				"refresh token reuse detected; session family revoked",
				slog.String("event", "refresh_token_reuse_detected"),
				slog.String("user_id", res.UserID.String()),
				slog.String("session_id", res.SessionID.String()),
			)
			return domain.TokenPair{}, domain.ErrInvalidRefreshToken
		}
		return domain.TokenPair{}, err
	}

	accessToken, expiresIn, err := s.jwtManager.IssueAccessToken(res.UserID, res.SessionID)
	if err != nil {
		return domain.TokenPair{}, fmt.Errorf("issue refreshed access token: %w", err)
	}

	return domain.TokenPair{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    expiresIn,
		RefreshToken: newRawRefresh,
	}, nil
}

// Logout idempotently revokes the session family associated with rawRefreshToken,
// immediately invalidating all access JWTs bound to that session ID.
func (s *AuthService) Logout(ctx context.Context, rawRefreshToken string) error {
	token := strings.TrimSpace(rawRefreshToken)
	if token == "" || len(token) > 256 {
		return nil
	}
	tokenHash := auth.HashRefreshToken(token)
	return s.repo.RevokeSessionByTokenHash(ctx, tokenHash, s.clk.Now().UTC())
}

// GetMe returns the authenticated user's profile.
func (s *AuthService) GetMe(ctx context.Context, userID uuid.UUID) (domain.User, error) {
	user, err := s.repo.FindUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.User{}, domain.ErrUnauthorized
		}
		return domain.User{}, err
	}
	return user, nil
}

// VerifyActiveSession checks that sessionID is still active and belongs to userID.
func (s *AuthService) VerifyActiveSession(ctx context.Context, sessionID, userID uuid.UUID) error {
	_, err := s.repo.GetActiveSession(ctx, sessionID, userID, s.clk.Now().UTC())
	return err
}
