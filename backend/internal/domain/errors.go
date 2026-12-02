package domain

import "errors"

var (
	// ErrInvalidInput indicates a client validation error.
	ErrInvalidInput = errors.New("invalid input")
	// ErrEmailAlreadyExists indicates a unique email constraint conflict.
	ErrEmailAlreadyExists = errors.New("email already exists")
	// ErrInvalidCredentials indicates an email/password mismatch or unknown account.
	ErrInvalidCredentials = errors.New("invalid credentials")
	// ErrInvalidRefreshToken indicates a missing, expired, malformed, or revoked refresh token.
	ErrInvalidRefreshToken = errors.New("invalid refresh token")
	// ErrRefreshTokenReused indicates an already-used or revoked refresh token was replayed
	// and the parent session family was revoked.
	ErrRefreshTokenReused = errors.New("refresh token reused")
	// ErrUnauthorized indicates missing, invalid, expired, or revoked authentication.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrNotFound indicates a requested entity does not exist.
	ErrNotFound = errors.New("not found")
)
