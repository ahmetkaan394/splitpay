package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"splitpay/backend/internal/clock"
	"splitpay/backend/internal/domain"
	"splitpay/backend/internal/store/postgres"
)

// PurchaseRepository is the persistence surface used by PurchaseService.
type PurchaseRepository interface {
	CreatePurchaseWithInstallments(
		ctx context.Context,
		params postgres.CreatePurchaseParams,
	) (domain.PurchaseDetail, bool, error)
	ListPurchasesByUser(ctx context.Context, userID uuid.UUID) ([]domain.PurchaseListItem, error)
	GetPurchaseByIDForUser(ctx context.Context, userID, purchaseID uuid.UUID) (domain.PurchaseDetail, error)
	GetDashboardForUser(ctx context.Context, userID uuid.UUID) (domain.Dashboard, error)
	PayInstallmentForUser(ctx context.Context, userID, installmentID uuid.UUID, now time.Time) (domain.Installment, error)
}

// PurchaseService implements authenticated BNPL purchase and installment flows.
type PurchaseService struct {
	repo   PurchaseRepository
	clk    clock.Clock
	loc    *time.Location
	logger *slog.Logger
}

// NewPurchaseService returns a PurchaseService.
func NewPurchaseService(
	repo PurchaseRepository,
	clk clock.Clock,
	loc *time.Location,
	logger *slog.Logger,
) *PurchaseService {
	if clk == nil {
		clk = clock.RealClock{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &PurchaseService{
		repo:   repo,
		clk:    clk,
		loc:    loc,
		logger: logger,
	}
}

// CreatePurchase validates input, builds the installment schedule, and persists atomically.
func (s *PurchaseService) CreatePurchase(
	ctx context.Context,
	userID uuid.UUID,
	merchantName string,
	amountCents int64,
	idempotencyKey *string,
) (domain.PurchaseDetail, bool, error) {
	merchant := domain.NormalizeMerchantName(merchantName)
	if err := domain.ValidateMerchantName(merchant); err != nil {
		return domain.PurchaseDetail{}, false, err
	}
	if err := domain.ValidateAmountCents(amountCents); err != nil {
		return domain.PurchaseDetail{}, false, err
	}

	var keyPtr *string
	var hashPtr *string
	if idempotencyKey != nil {
		key := strings.TrimSpace(*idempotencyKey)
		if err := domain.ValidateIdempotencyKey(key); err != nil {
			return domain.PurchaseDetail{}, false, err
		}
		hash := domain.CanonicalPurchaseRequestHash(merchant, amountCents)
		keyPtr = &key
		hashPtr = &hash
	}

	if s.loc == nil {
		return domain.PurchaseDetail{}, false, fmt.Errorf("%w: application timezone is not configured", domain.ErrInvalidInput)
	}

	now := s.clk.Now().UTC()
	plans, err := domain.BuildInstallmentSchedule(now, s.loc, amountCents)
	if err != nil {
		return domain.PurchaseDetail{}, false, err
	}

	return s.repo.CreatePurchaseWithInstallments(ctx, postgres.CreatePurchaseParams{
		UserID:                 userID,
		MerchantName:           merchant,
		AmountCents:            amountCents,
		Currency:               domain.CurrencyUSD,
		IdempotencyKey:         keyPtr,
		IdempotencyRequestHash: hashPtr,
		CreatedAt:              now,
		Installments:           plans,
	})
}

// ListPurchases returns newest-first purchases for the authenticated user.
func (s *PurchaseService) ListPurchases(ctx context.Context, userID uuid.UUID) ([]domain.PurchaseListItem, error) {
	return s.repo.ListPurchasesByUser(ctx, userID)
}

// GetPurchase returns a purchase detail owned by the authenticated user.
func (s *PurchaseService) GetPurchase(ctx context.Context, userID, purchaseID uuid.UUID) (domain.PurchaseDetail, error) {
	return s.repo.GetPurchaseByIDForUser(ctx, userID, purchaseID)
}

// GetDashboard returns outstanding balances and upcoming pending installments.
func (s *PurchaseService) GetDashboard(ctx context.Context, userID uuid.UUID) (domain.Dashboard, error) {
	return s.repo.GetDashboardForUser(ctx, userID)
}

// PayInstallment performs a simulated pending→paid transition for an owned installment.
func (s *PurchaseService) PayInstallment(ctx context.Context, userID, installmentID uuid.UUID) (domain.Installment, error) {
	return s.repo.PayInstallmentForUser(ctx, userID, installmentID, s.clk.Now().UTC())
}
