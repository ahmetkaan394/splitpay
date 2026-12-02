package service

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"splitpay/backend/internal/clock"
	"splitpay/backend/internal/domain"
	"splitpay/backend/internal/store/postgres"
)

type stubPurchaseRepo struct {
	createFn   func(ctx context.Context, params postgres.CreatePurchaseParams) (domain.PurchaseDetail, bool, error)
	listFn     func(ctx context.Context, userID uuid.UUID) ([]domain.PurchaseListItem, error)
	getFn      func(ctx context.Context, userID, purchaseID uuid.UUID) (domain.PurchaseDetail, error)
	dashFn     func(ctx context.Context, userID uuid.UUID) (domain.Dashboard, error)
	payFn      func(ctx context.Context, userID, installmentID uuid.UUID, now time.Time) (domain.Installment, error)
	lastParams postgres.CreatePurchaseParams
}

func (s *stubPurchaseRepo) CreatePurchaseWithInstallments(
	ctx context.Context,
	params postgres.CreatePurchaseParams,
) (domain.PurchaseDetail, bool, error) {
	s.lastParams = params
	if s.createFn != nil {
		return s.createFn(ctx, params)
	}
	return domain.PurchaseDetail{}, true, nil
}

func (s *stubPurchaseRepo) ListPurchasesByUser(ctx context.Context, userID uuid.UUID) ([]domain.PurchaseListItem, error) {
	if s.listFn != nil {
		return s.listFn(ctx, userID)
	}
	return nil, nil
}

func (s *stubPurchaseRepo) GetPurchaseByIDForUser(ctx context.Context, userID, purchaseID uuid.UUID) (domain.PurchaseDetail, error) {
	if s.getFn != nil {
		return s.getFn(ctx, userID, purchaseID)
	}
	return domain.PurchaseDetail{}, domain.ErrNotFound
}

func (s *stubPurchaseRepo) GetDashboardForUser(ctx context.Context, userID uuid.UUID) (domain.Dashboard, error) {
	if s.dashFn != nil {
		return s.dashFn(ctx, userID)
	}
	return domain.Dashboard{}, nil
}

func (s *stubPurchaseRepo) PayInstallmentForUser(ctx context.Context, userID, installmentID uuid.UUID, now time.Time) (domain.Installment, error) {
	if s.payFn != nil {
		return s.payFn(ctx, userID, installmentID, now)
	}
	return domain.Installment{}, nil
}

func newTestPurchaseService(t *testing.T, repo *stubPurchaseRepo) *PurchaseService {
	t.Helper()
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	clk := clock.NewFakeClock(time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC))
	return NewPurchaseService(repo, clk, loc, slog.Default())
}

func TestPurchaseServiceCreateValidation(t *testing.T) {
	repo := &stubPurchaseRepo{}
	svc := newTestPurchaseService(t, repo)
	ctx := context.Background()
	userID := uuid.New()

	if _, _, err := svc.CreatePurchase(ctx, userID, "", 1000, nil); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("empty merchant: %v", err)
	}
	if _, _, err := svc.CreatePurchase(ctx, userID, "Acme", 99, nil); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("low amount: %v", err)
	}
	badKey := "bad key"
	if _, _, err := svc.CreatePurchase(ctx, userID, "Acme", 1000, &badKey); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("bad key: %v", err)
	}
}

func TestPurchaseServiceCreateBuildsScheduleAndHash(t *testing.T) {
	repo := &stubPurchaseRepo{
		createFn: func(ctx context.Context, params postgres.CreatePurchaseParams) (domain.PurchaseDetail, bool, error) {
			return domain.PurchaseDetail{
				Purchase: domain.Purchase{
					ID:          uuid.New(),
					UserID:      params.UserID,
					MerchantName: params.MerchantName,
					AmountCents: params.AmountCents,
					Currency:    params.Currency,
					CreatedAt:   params.CreatedAt,
				},
			}, true, nil
		},
	}
	svc := newTestPurchaseService(t, repo)
	ctx := context.Background()
	userID := uuid.New()
	key := "idem-1"

	_, created, err := svc.CreatePurchase(ctx, userID, "  Acme Store  ", 10001, &key)
	if err != nil {
		t.Fatalf("CreatePurchase: %v", err)
	}
	if !created {
		t.Fatal("expected created")
	}
	if repo.lastParams.MerchantName != "Acme Store" {
		t.Fatalf("merchant=%q", repo.lastParams.MerchantName)
	}
	if len(repo.lastParams.Installments) != 4 {
		t.Fatalf("installments=%d", len(repo.lastParams.Installments))
	}
	wantHash := domain.CanonicalPurchaseRequestHash("Acme Store", 10001)
	if repo.lastParams.IdempotencyRequestHash == nil || *repo.lastParams.IdempotencyRequestHash != wantHash {
		t.Fatalf("hash=%v want %s", repo.lastParams.IdempotencyRequestHash, wantHash)
	}
	var sum int64
	for _, p := range repo.lastParams.Installments {
		sum += p.AmountCents
	}
	if sum != 10001 {
		t.Fatalf("sum=%d", sum)
	}
}

func TestPurchaseServiceMapsRepoConflicts(t *testing.T) {
	repo := &stubPurchaseRepo{
		createFn: func(ctx context.Context, params postgres.CreatePurchaseParams) (domain.PurchaseDetail, bool, error) {
			return domain.PurchaseDetail{}, false, domain.ErrIdempotencyConflict
		},
		payFn: func(ctx context.Context, userID, installmentID uuid.UUID, now time.Time) (domain.Installment, error) {
			return domain.Installment{}, domain.ErrAlreadyPaid
		},
	}
	svc := newTestPurchaseService(t, repo)
	ctx := context.Background()
	key := "k"
	_, _, err := svc.CreatePurchase(ctx, uuid.New(), "Acme", 1000, &key)
	if !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("create: %v", err)
	}
	_, err = svc.PayInstallment(ctx, uuid.New(), uuid.New())
	if !errors.Is(err, domain.ErrAlreadyPaid) {
		t.Fatalf("pay: %v", err)
	}
}
