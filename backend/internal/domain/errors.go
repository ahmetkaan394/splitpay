package domain

import "errors"

var (
	// ErrInvalidInput is returned for client validation failures.
	ErrInvalidInput = errors.New("invalid input")
	// ErrEmailAlreadyExists is returned on unique email conflicts.
	ErrEmailAlreadyExists = errors.New("email already exists")
	// ErrInvalidCredentials is returned for unknown accounts and wrong passwords.
	ErrInvalidCredentials = errors.New("invalid credentials")
	// ErrInvalidRefreshToken is returned for missing, expired, malformed, or revoked refresh tokens.
	ErrInvalidRefreshToken = errors.New("invalid refresh token")
	// ErrRefreshTokenReused indicates a used/revoked refresh token was presented and
	// the parent session family has been revoked.
	ErrRefreshTokenReused = errors.New("refresh token reused")
	// ErrUnauthorized is returned for missing, invalid, expired, or revoked auth.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrNotFound is returned when a requested entity does not exist.
	ErrNotFound = errors.New("not found")
	// ErrIdempotencyConflict is returned when an Idempotency-Key is reused with a different payload.
	ErrIdempotencyConflict = errors.New("idempotency conflict")
	// ErrAlreadyPaid is returned when a pending-to-paid transition is attempted on a paid installment.
	ErrAlreadyPaid = errors.New("already paid")
)
