package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"splitpay/backend/internal/domain"
)

const pgUniqueViolationCode = "23505"

// RotateResult carries the user and session identifiers associated with a
// refresh-token rotation or replay-revocation event.
type RotateResult struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
}

// AuthStore manages users, auth_sessions, and refresh_tokens in PostgreSQL.
type AuthStore struct {
	db *sql.DB
}

// NewAuthStore constructs an AuthStore backed by db.
func NewAuthStore(db *sql.DB) *AuthStore {
	return &AuthStore{db: db}
}

// Ping verifies database connectivity for health checks.
func (s *AuthStore) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

// CreateUserWithSession atomically creates a user, parent auth_sessions row,
// and initial SHA-256-hashed refresh_tokens row inside a single transaction.
func (s *AuthStore) CreateUserWithSession(
	ctx context.Context,
	email string,
	passwordHash string,
	userAgent string,
	refreshTokenHash string,
	now time.Time,
	sessionExpiresAt time.Time,
) (domain.User, uuid.UUID, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.User{}, uuid.Nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var user domain.User
	err = tx.QueryRowContext(
		ctx,
		`INSERT INTO users (email, password_hash, created_at, updated_at)
		 VALUES ($1, $2, $3, $3)
		 RETURNING id, email, password_hash, created_at, updated_at`,
		email, passwordHash, now,
	).Scan(&user.ID, &user.Email, &user.PasswordHash, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return domain.User{}, uuid.Nil, domain.ErrEmailAlreadyExists
		}
		return domain.User{}, uuid.Nil, fmt.Errorf("insert user: %w", err)
	}

	var sessionID uuid.UUID
	err = tx.QueryRowContext(
		ctx,
		`INSERT INTO auth_sessions (user_id, user_agent, created_at, expires_at)
		 VALUES ($1, $2, $3, $4)
		 RETURNING id`,
		user.ID, truncateUserAgent(userAgent), now, sessionExpiresAt,
	).Scan(&sessionID)
	if err != nil {
		return domain.User{}, uuid.Nil, fmt.Errorf("insert auth_session: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO refresh_tokens (session_id, token_hash, created_at, expires_at)
		 VALUES ($1, $2, $3, $4)`,
		sessionID, refreshTokenHash, now, sessionExpiresAt,
	)
	if err != nil {
		return domain.User{}, uuid.Nil, fmt.Errorf("insert refresh_token: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return domain.User{}, uuid.Nil, fmt.Errorf("commit create user with session: %w", err)
	}

	return user, sessionID, nil
}

// CreateSessionWithRefreshToken atomically creates a new auth_sessions row and
// its initial refresh_tokens row for an authenticated login.
func (s *AuthStore) CreateSessionWithRefreshToken(
	ctx context.Context,
	userID uuid.UUID,
	userAgent string,
	refreshTokenHash string,
	now time.Time,
	sessionExpiresAt time.Time,
) (uuid.UUID, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return uuid.Nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var sessionID uuid.UUID
	err = tx.QueryRowContext(
		ctx,
		`INSERT INTO auth_sessions (user_id, user_agent, created_at, expires_at)
		 VALUES ($1, $2, $3, $4)
		 RETURNING id`,
		userID, truncateUserAgent(userAgent), now, sessionExpiresAt,
	).Scan(&sessionID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("insert auth_session: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO refresh_tokens (session_id, token_hash, created_at, expires_at)
		 VALUES ($1, $2, $3, $4)`,
		sessionID, refreshTokenHash, now, sessionExpiresAt,
	)
	if err != nil {
		return uuid.Nil, fmt.Errorf("insert refresh_token: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return uuid.Nil, fmt.Errorf("commit create session: %w", err)
	}

	return sessionID, nil
}

// FindUserByEmail looks up a user by normalized email address.
func (s *AuthStore) FindUserByEmail(ctx context.Context, normalizedEmail string) (domain.User, error) {
	var user domain.User
	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, email, password_hash, created_at, updated_at
		 FROM users
		 WHERE email = $1`,
		normalizedEmail,
	).Scan(&user.ID, &user.Email, &user.PasswordHash, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.User{}, domain.ErrNotFound
		}
		return domain.User{}, fmt.Errorf("find user by email: %w", err)
	}
	return user, nil
}

// FindUserByID looks up a user by UUID primary key.
func (s *AuthStore) FindUserByID(ctx context.Context, userID uuid.UUID) (domain.User, error) {
	var user domain.User
	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, email, password_hash, created_at, updated_at
		 FROM users
		 WHERE id = $1`,
		userID,
	).Scan(&user.ID, &user.Email, &user.PasswordHash, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.User{}, domain.ErrNotFound
		}
		return domain.User{}, fmt.Errorf("find user by id: %w", err)
	}
	return user, nil
}

// GetActiveSession verifies that sessionID belongs to userID, has not been
// revoked, and has not expired at now.
func (s *AuthStore) GetActiveSession(ctx context.Context, sessionID, userID uuid.UUID, now time.Time) (domain.AuthSession, error) {
	var sess domain.AuthSession
	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, user_id, user_agent, created_at, expires_at
		 FROM auth_sessions
		 WHERE id = $1
		   AND user_id = $2
		   AND revoked_at IS NULL
		   AND expires_at > $3`,
		sessionID, userID, now,
	).Scan(&sess.ID, &sess.UserID, &sess.UserAgent, &sess.CreatedAt, &sess.ExpiresAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.AuthSession{}, domain.ErrUnauthorized
		}
		return domain.AuthSession{}, fmt.Errorf("get active session: %w", err)
	}
	return sess, nil
}

// RotateRefreshToken atomically rotates presentedTokenHash to newTokenHash
// inside a single PostgreSQL transaction.
//
// Lock ordering: always lock the parent auth_sessions row BEFORE locking or
// mutating refresh_tokens rows so concurrent refreshes, replays, and logouts
// serialize on the session row without deadlocking.
//
// Security policy (no blind replay grace period): if the presented token has
// already been used or revoked (including after a lost HTTP response where the
// client retries the old token), the entire auth_sessions family and all of its
// refresh tokens are revoked and COMMITTED before returning ErrRefreshTokenReused.
func (s *AuthStore) RotateRefreshToken(
	ctx context.Context,
	presentedTokenHash string,
	newTokenHash string,
	now time.Time,
	newTokenExpiresAt time.Time,
) (RotateResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RotateResult{}, fmt.Errorf("begin rotate tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Step 1: Identify the immutable session_id for the presented token.
	var sessionID uuid.UUID
	err = tx.QueryRowContext(
		ctx,
		`SELECT session_id FROM refresh_tokens WHERE token_hash = $1`,
		presentedTokenHash,
	).Scan(&sessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RotateResult{}, domain.ErrInvalidRefreshToken
		}
		return RotateResult{}, fmt.Errorf("lookup refresh token session: %w", err)
	}

	// Step 2: Acquire row lock on parent auth_sessions first to serialize all
	// concurrent operations on this session family.
	var (
		userID           uuid.UUID
		sessionExpiresAt time.Time
		sessionRevokedAt sql.NullTime
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT user_id, expires_at, revoked_at
		 FROM auth_sessions
		 WHERE id = $1
		 FOR UPDATE`,
		sessionID,
	).Scan(&userID, &sessionExpiresAt, &sessionRevokedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RotateResult{}, domain.ErrInvalidRefreshToken
		}
		return RotateResult{}, fmt.Errorf("lock auth_session: %w", err)
	}

	// Step 3: Lock the presented refresh_tokens row and inspect current state.
	var (
		tokenID        uuid.UUID
		tokenExpiresAt time.Time
		usedAt         sql.NullTime
		tokenRevokedAt sql.NullTime
	)
	err = tx.QueryRowContext(
		ctx,
		`SELECT id, expires_at, used_at, revoked_at
		 FROM refresh_tokens
		 WHERE token_hash = $1
		 FOR UPDATE`,
		presentedTokenHash,
	).Scan(&tokenID, &tokenExpiresAt, &usedAt, &tokenRevokedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RotateResult{}, domain.ErrInvalidRefreshToken
		}
		return RotateResult{}, fmt.Errorf("lock refresh_token: %w", err)
	}

	result := RotateResult{UserID: userID, SessionID: sessionID}

	// Step 4: Replay or revoked-token detection -> revoke entire family and COMMIT.
	if usedAt.Valid || tokenRevokedAt.Valid || sessionRevokedAt.Valid {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE auth_sessions
			 SET revoked_at = COALESCE(revoked_at, $2),
			     revoked_reason = COALESCE(revoked_reason, $3)
			 WHERE id = $1`,
			sessionID, now, domain.RevokedReasonRefreshTokenReuse,
		); err != nil {
			return RotateResult{}, fmt.Errorf("revoke session on replay: %w", err)
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE refresh_tokens
			 SET revoked_at = COALESCE(revoked_at, $2)
			 WHERE session_id = $1 AND revoked_at IS NULL`,
			sessionID, now,
		); err != nil {
			return RotateResult{}, fmt.Errorf("revoke refresh tokens on replay: %w", err)
		}

		if err := tx.Commit(); err != nil {
			return RotateResult{}, fmt.Errorf("commit replay revocation: %w", err)
		}

		return result, domain.ErrRefreshTokenReused
	}

	// Step 5: Check token and session expiration.
	if !tokenExpiresAt.After(now) || !sessionExpiresAt.After(now) {
		return RotateResult{}, domain.ErrInvalidRefreshToken
	}

	// Cap rotated refresh token expiry at the absolute parent session expiry.
	effectiveExpiresAt := newTokenExpiresAt
	if effectiveExpiresAt.After(sessionExpiresAt) {
		effectiveExpiresAt = sessionExpiresAt
	}

	// Step 6: Insert replacement refresh token and mark previous token as used.
	var newTokenID uuid.UUID
	err = tx.QueryRowContext(
		ctx,
		`INSERT INTO refresh_tokens (session_id, token_hash, created_at, expires_at)
		 VALUES ($1, $2, $3, $4)
		 RETURNING id`,
		sessionID, newTokenHash, now, effectiveExpiresAt,
	).Scan(&newTokenID)
	if err != nil {
		return RotateResult{}, fmt.Errorf("insert rotated refresh token: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`UPDATE refresh_tokens
		 SET used_at = $2, replaced_by_id = $3
		 WHERE id = $1`,
		tokenID, now, newTokenID,
	)
	if err != nil {
		return RotateResult{}, fmt.Errorf("mark old refresh token used: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return RotateResult{}, fmt.Errorf("commit refresh rotation: %w", err)
	}

	return result, nil
}

// RevokeSessionByTokenHash atomically revokes the session family associated
// with tokenHash and all its refresh tokens, immediately invalidating any
// access JWTs bound to that session ID. Missing or already-revoked tokens
// succeed idempotently.
func (s *AuthStore) RevokeSessionByTokenHash(ctx context.Context, tokenHash string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin logout tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var sessionID uuid.UUID
	err = tx.QueryRowContext(
		ctx,
		`SELECT session_id FROM refresh_tokens WHERE token_hash = $1`,
		tokenHash,
	).Scan(&sessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("lookup session for logout: %w", err)
	}

	// Acquire parent auth_sessions row lock first (consistent with RotateRefreshToken).
	var lockedID uuid.UUID
	err = tx.QueryRowContext(
		ctx,
		`SELECT id FROM auth_sessions WHERE id = $1 FOR UPDATE`,
		sessionID,
	).Scan(&lockedID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("lock session for logout: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE auth_sessions
		 SET revoked_at = COALESCE(revoked_at, $2),
		     revoked_reason = COALESCE(revoked_reason, $3)
		 WHERE id = $1`,
		sessionID, now, domain.RevokedReasonLogout,
	); err != nil {
		return fmt.Errorf("revoke session on logout: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE refresh_tokens
		 SET revoked_at = COALESCE(revoked_at, $2)
		 WHERE session_id = $1 AND revoked_at IS NULL`,
		sessionID, now,
	); err != nil {
		return fmt.Errorf("revoke refresh tokens on logout: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit logout revocation: %w", err)
	}

	return nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolationCode
}

func truncateUserAgent(ua string) string {
	const maxLen = 512
	if len(ua) <= maxLen {
		return ua
	}
	return ua[:maxLen]
}
