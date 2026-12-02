package domain

import (
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	MinEmailLength    = 3
	MaxEmailLength    = 254
	MinPasswordRunes  = 12
	MaxPasswordRunes  = 128
	MaxPasswordBytes  = 512
)

// User represents an authenticated SplitPay account.
type User struct {
	ID           uuid.UUID
	Email        string
	PasswordHash string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// NormalizeEmail trims surrounding whitespace and lowercases an email address.
func NormalizeEmail(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// ValidateEmail verifies that an already-normalized email address meets format
// and length constraints.
func ValidateEmail(email string) error {
	if len(email) < MinEmailLength || len(email) > MaxEmailLength {
		return fmt.Errorf("%w: email must be between %d and %d characters", ErrInvalidInput, MinEmailLength, MaxEmailLength)
	}
	if !utf8.ValidString(email) {
		return fmt.Errorf("%w: email must be valid UTF-8", ErrInvalidInput)
	}
	for _, r := range email {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("%w: email must not contain whitespace or control characters", ErrInvalidInput)
		}
	}

	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Name != "" || parsed.Address != email {
		return fmt.Errorf("%w: email format is invalid", ErrInvalidInput)
	}

	parts := strings.Split(email, "@")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return fmt.Errorf("%w: email format is invalid", ErrInvalidInput)
	}
	domainPart := parts[1]
	if !strings.Contains(domainPart, ".") || strings.HasPrefix(domainPart, ".") || strings.HasSuffix(domainPart, ".") || strings.Contains(domainPart, "..") {
		return fmt.Errorf("%w: email domain is invalid", ErrInvalidInput)
	}

	return nil
}

// ValidatePassword enforces minimum and maximum password lengths.
func ValidatePassword(password string) error {
	if !utf8.ValidString(password) {
		return fmt.Errorf("%w: password must be valid UTF-8", ErrInvalidInput)
	}
	if len(password) > MaxPasswordBytes {
		return fmt.Errorf("%w: password exceeds maximum allowed size", ErrInvalidInput)
	}
	runeCount := utf8.RuneCountInString(password)
	if runeCount < MinPasswordRunes || runeCount > MaxPasswordRunes {
		return fmt.Errorf("%w: password must be between %d and %d characters", ErrInvalidInput, MinPasswordRunes, MaxPasswordRunes)
	}
	return nil
}
