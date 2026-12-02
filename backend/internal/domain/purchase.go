package domain

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	MinAmountCents          int64 = 100
	MaxAmountCents          int64 = 10_000_000
	InstallmentCount              = 4
	MinMerchantNameLength         = 1
	MaxMerchantNameLength         = 100
	MinIdempotencyKeyLength       = 1
	MaxIdempotencyKeyLength       = 128
	CurrencyUSD                   = "USD"
)

// InstallmentDueDayOffsets are calendar-day offsets from the purchase date in APP_TIMEZONE.
var InstallmentDueDayOffsets = [InstallmentCount]int{0, 14, 28, 42}

// InstallmentStatus is the simulated payment state of an installment.
type InstallmentStatus string

const (
	InstallmentStatusPending InstallmentStatus = "pending"
	InstallmentStatusPaid    InstallmentStatus = "paid"
)

// Purchase is a BNPL purchase owned by a user.
type Purchase struct {
	ID                     uuid.UUID
	UserID                 uuid.UUID
	MerchantName           string
	AmountCents            int64
	Currency               string
	IdempotencyKey         *string
	IdempotencyRequestHash *string
	CreatedAt              time.Time
}

// Installment is one scheduled payment for a purchase.
type Installment struct {
	ID          uuid.UUID
	PurchaseID  uuid.UUID
	Sequence    int
	AmountCents int64
	DueDate     time.Time // calendar date (date portion significant)
	Status      InstallmentStatus
	PaidAt      *time.Time
}

// InstallmentPlan is a pure schedule row before persistence.
type InstallmentPlan struct {
	Sequence    int
	AmountCents int64
	DueDate     time.Time
}

// PurchaseDetail is a purchase with its installments.
type PurchaseDetail struct {
	Purchase     Purchase
	Installments []Installment
}

// PurchaseListItem is a summary row for GET /purchases.
type PurchaseListItem struct {
	ID                     uuid.UUID
	MerchantName           string
	AmountCents            int64
	Currency               string
	CreatedAt              time.Time
	PaidInstallmentsCount  int
	TotalInstallmentsCount int
	RemainingCents         int64
}

// UpcomingInstallment is a dashboard pending installment with merchant context.
type UpcomingInstallment struct {
	ID           uuid.UUID
	PurchaseID   uuid.UUID
	MerchantName string
	Sequence     int
	AmountCents  int64
	DueDate      time.Time
	Status       InstallmentStatus
}

// Dashboard summarizes outstanding BNPL obligations for a user.
type Dashboard struct {
	OutstandingBalanceCents int64
	Currency                string
	UpcomingInstallments    []UpcomingInstallment
}

// NormalizeMerchantName trims surrounding whitespace.
func NormalizeMerchantName(raw string) string {
	return strings.TrimSpace(raw)
}

// ValidateMerchantName checks merchant name length after normalization.
func ValidateMerchantName(name string) error {
	if !utf8.ValidString(name) {
		return fmt.Errorf("%w: merchant_name must be valid UTF-8", ErrInvalidInput)
	}
	n := utf8.RuneCountInString(name)
	if n < MinMerchantNameLength || n > MaxMerchantNameLength {
		return fmt.Errorf("%w: merchant_name must be between %d and %d characters", ErrInvalidInput, MinMerchantNameLength, MaxMerchantNameLength)
	}
	return nil
}

// ValidateAmountCents checks purchase amount bounds.
func ValidateAmountCents(amountCents int64) error {
	if amountCents < MinAmountCents || amountCents > MaxAmountCents {
		return fmt.Errorf("%w: amount_cents must be between %d and %d", ErrInvalidInput, MinAmountCents, MaxAmountCents)
	}
	return nil
}

// ValidateIdempotencyKey checks optional Idempotency-Key header values.
func ValidateIdempotencyKey(key string) error {
	if key == "" {
		return fmt.Errorf("%w: Idempotency-Key must not be empty", ErrInvalidInput)
	}
	n := len(key)
	if n < MinIdempotencyKeyLength || n > MaxIdempotencyKeyLength {
		return fmt.Errorf("%w: Idempotency-Key must be between %d and %d characters", ErrInvalidInput, MinIdempotencyKeyLength, MaxIdempotencyKeyLength)
	}
	for _, r := range key {
		if r < 0x20 || r > 0x7E || unicode.IsSpace(r) {
			return fmt.Errorf("%w: Idempotency-Key must be printable ASCII without whitespace", ErrInvalidInput)
		}
	}
	return nil
}
