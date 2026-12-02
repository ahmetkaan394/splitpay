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

// AuthRepository is the persistence surface used by AuthService.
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

// AuthService implements registration, login, refresh rotation, and logout.
type AuthService struct {
	repo       AuthRepository
	hasher     *auth.PasswordHasher
	jwtManager *auth.JWTManager
	clk        clock.Clock
	refreshTTL time.Duration
	logger     *slog.Logger
}

// NewAuthService returns an AuthService.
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

// Register creates a user with a hashed password and issues an initial session.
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

// Login authenticates credentials and issues a new session.
//
// Unknown emails run a dummy Argon2id verification and return the same
// ErrInvalidCredentials as a wrong password to deter account enumeration.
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

// Refresh rotates an opaque refresh token and issues a new session-bound access JWT.
//
// There is no blind replay grace period: retrying a used token after a lost
// HTTP response revokes the session family and forces re-login.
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

// Logout idempotently revokes the session family for rawRefreshToken, which
// immediately invalidates access JWTs bound to that session.
func (s *AuthService) Logout(ctx context.Context, rawRefreshToken string) error {
	token := strings.TrimSpace(rawRefreshToken)
	if token == "" || len(token) > 256 {
		return nil
	}
	tokenHash := auth.HashRefreshToken(token)
	return s.repo.RevokeSessionByTokenHash(ctx, tokenHash, s.clk.Now().UTC())
}

// GetMe returns the user profile for userID.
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

// VerifyActiveSession reports whether sessionID is active and owned by userID.
func (s *AuthService) VerifyActiveSession(ctx context.Context, sessionID, userID uuid.UUID) error {
	_, err := s.repo.GetActiveSession(ctx, sessionID, userID, s.clk.Now().UTC())
	return err
}
