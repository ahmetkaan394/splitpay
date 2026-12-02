package domain

import (
	"time"

	"github.com/google/uuid"
)

const (
	RevokedReasonLogout            = "logout"
	RevokedReasonRefreshTokenReuse = "refresh_token_reuse"
)

// AuthSession is a revocable server-side authentication session family.
type AuthSession struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	UserAgent     string
	CreatedAt     time.Time
	ExpiresAt     time.Time
	RevokedAt     *time.Time
	RevokedReason *string
}

// RefreshToken is a persisted SHA-256-hashed opaque refresh token.
type RefreshToken struct {
	ID           uuid.UUID
	SessionID    uuid.UUID
	TokenHash    string
	ReplacedByID *uuid.UUID
	CreatedAt    time.Time
	ExpiresAt    time.Time
	UsedAt       *time.Time
	RevokedAt    *time.Time
}

// TokenPair is returned on registration, login, and refresh.
type TokenPair struct {
	AccessToken  string
	TokenType    string
	ExpiresIn    int64
	RefreshToken string
}

// AuthResult is an authenticated user plus issued tokens.
type AuthResult struct {
	User   User
	Tokens TokenPair
}

// SessionPrincipal is the verified caller bound to an active session.
type SessionPrincipal struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
}
