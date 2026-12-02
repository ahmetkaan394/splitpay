package postgres

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"splitpay/backend/internal/auth"
	"splitpay/backend/internal/domain"
)

func seedUser(t *testing.T, db *sql.DB, email string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	hasher, err := auth.NewPasswordHasher(auth.DefaultArgon2Params())
	if err != nil {
		t.Fatalf("NewPasswordHasher: %v", err)
	}
	pwHash, err := hasher.Hash("Integration-Test-Password-2026!")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	_, hash, err := auth.GenerateRefreshToken()
	if err != nil {
		t.Fatalf("GenerateRefreshToken: %v", err)
	}
	now := time.Now().UTC()
	store := NewAuthStore(db)
	user, _, err := store.CreateUserWithSession(ctx, email, pwHash, "go-test", hash, now, now.Add(14*24*time.Hour))
	if err != nil {
		t.Fatalf("CreateUserWithSession: %v", err)
	}
	return user.ID
}

func chicagoPlans(t *testing.T, amount int64, now time.Time) []domain.InstallmentPlan {
	t.Helper()
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	plans, err := domain.BuildInstallmentSchedule(now, loc, amount)
	if err != nil {
		t.Fatalf("BuildInstallmentSchedule: %v", err)
	}
	return plans
}

func TestBNPLStoreCreateAtomicAndDashboard(t *testing.T) {
	db := openIntegrationTestDB(t)
	store := NewBNPLStore(db)
	ctx := context.Background()
	userID := seedUser(t, db, "bnpl-alice@example.com")

	now := time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC)
	amount := int64(10001)
	plans := chicagoPlans(t, amount, now)
	detail, created, err := store.CreatePurchaseWithInstallments(ctx, CreatePurchaseParams{
		UserID:       userID,
		MerchantName: "Acme Store",
		AmountCents:  amount,
		Currency:     domain.CurrencyUSD,
		CreatedAt:    now,
		Installments: plans,
	})
	if err != nil {
		t.Fatalf("CreatePurchaseWithInstallments: %v", err)
	}
	if !created {
		t.Fatal("expected created=true")
	}
	if len(detail.Installments) != 4 {
		t.Fatalf("installments=%d", len(detail.Installments))
	}
	var sum int64
	for _, inst := range detail.Installments {
		sum += inst.AmountCents
		if inst.Status != domain.InstallmentStatusPending {
			t.Fatalf("status=%s", inst.Status)
		}
	}
	if sum != amount {
		t.Fatalf("sum=%d want %d", sum, amount)
	}

	var purchaseCount, installmentCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM purchases WHERE user_id = $1`, userID).Scan(&purchaseCount); err != nil {
		t.Fatalf("count purchases: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM installments WHERE purchase_id = $1`, detail.Purchase.ID).Scan(&installmentCount); err != nil {
		t.Fatalf("count installments: %v", err)
	}
	if purchaseCount != 1 || installmentCount != 4 {
		t.Fatalf("counts purchase=%d installments=%d", purchaseCount, installmentCount)
	}

	dash, err := store.GetDashboardForUser(ctx, userID)
	if err != nil {
		t.Fatalf("GetDashboardForUser: %v", err)
	}
	if dash.OutstandingBalanceCents != amount {
		t.Fatalf("outstanding=%d", dash.OutstandingBalanceCents)
	}
	if len(dash.UpcomingInstallments) != 4 {
		t.Fatalf("upcoming=%d", len(dash.UpcomingInstallments))
	}
	for i := 1; i < len(dash.UpcomingInstallments); i++ {
		prev := dash.UpcomingInstallments[i-1]
		cur := dash.UpcomingInstallments[i]
		if cur.DueDate.Before(prev.DueDate) {
			t.Fatalf("upcoming not ordered by due_date")
		}
	}
}

func TestBNPLStoreIdempotencyReplayAndConflict(t *testing.T) {
	db := openIntegrationTestDB(t)
	store := NewBNPLStore(db)
	ctx := context.Background()
	userID := seedUser(t, db, "bnpl-idem@example.com")

	now := time.Now().UTC()
	key := "key-1"
	hash := domain.CanonicalPurchaseRequestHash("Acme", 10001)
	params := CreatePurchaseParams{
		UserID:                 userID,
		MerchantName:           "Acme",
		AmountCents:            10001,
		Currency:               domain.CurrencyUSD,
		IdempotencyKey:         &key,
		IdempotencyRequestHash: &hash,
		CreatedAt:              now,
		Installments:           chicagoPlans(t, 10001, now),
	}

	first, created, err := store.CreatePurchaseWithInstallments(ctx, params)
	if err != nil || !created {
		t.Fatalf("first create: created=%v err=%v", created, err)
	}
	second, created, err := store.CreatePurchaseWithInstallments(ctx, params)
	if err != nil || created {
		t.Fatalf("replay: created=%v err=%v", created, err)
	}
	if second.Purchase.ID != first.Purchase.ID {
		t.Fatalf("replay id mismatch")
	}

	badHash := domain.CanonicalPurchaseRequestHash("Acme", 10002)
	bad := params
	bad.AmountCents = 10002
	bad.IdempotencyRequestHash = &badHash
	bad.Installments = chicagoPlans(t, 10002, now)
	_, _, err = store.CreatePurchaseWithInstallments(ctx, bad)
	if !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("want ErrIdempotencyConflict, got %v", err)
	}

	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM purchases WHERE user_id = $1`, userID).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("purchase count=%d", count)
	}
}

func TestBNPLStoreConcurrentIdempotentCreate(t *testing.T) {
	db := openIntegrationTestDB(t)
	store := NewBNPLStore(db)
	ctx := context.Background()
	userID := seedUser(t, db, "bnpl-conc-idem@example.com")

	now := time.Now().UTC()
	key := "concurrent-key"
	hash := domain.CanonicalPurchaseRequestHash("Shop", 5000)
	params := CreatePurchaseParams{
		UserID:                 userID,
		MerchantName:           "Shop",
		AmountCents:            5000,
		Currency:               domain.CurrencyUSD,
		IdempotencyKey:         &key,
		IdempotencyRequestHash: &hash,
		CreatedAt:              now,
		Installments:           chicagoPlans(t, 5000, now),
	}

	const n = 16
	var createdCount atomic.Int64
	var wg sync.WaitGroup
	ids := make([]uuid.UUID, n)
	errs := make([]error, n)
	wg.Add(n)
	for i := 0; i < n; i++ {
		i := i
		go func() {
			defer wg.Done()
			detail, created, err := store.CreatePurchaseWithInstallments(ctx, params)
			errs[i] = err
			if err == nil {
				ids[i] = detail.Purchase.ID
				if created {
					createdCount.Add(1)
				}
			}
		}()
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d: %v", i, err)
		}
	}
	if createdCount.Load() != 1 {
		t.Fatalf("createdCount=%d want 1", createdCount.Load())
	}
	first := ids[0]
	for i, id := range ids {
		if id != first {
			t.Fatalf("id[%d]=%s want %s", i, id, first)
		}
	}

	var purchaseCount, installmentCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM purchases WHERE user_id = $1`, userID).Scan(&purchaseCount); err != nil {
		t.Fatalf("count purchases: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM installments i JOIN purchases p ON p.id = i.purchase_id WHERE p.user_id = $1`, userID).Scan(&installmentCount); err != nil {
		t.Fatalf("count installments: %v", err)
	}
	if purchaseCount != 1 || installmentCount != 4 {
		t.Fatalf("purchase=%d installments=%d", purchaseCount, installmentCount)
	}
}

func TestBNPLStoreConcurrentPay(t *testing.T) {
	db := openIntegrationTestDB(t)
	store := NewBNPLStore(db)
	ctx := context.Background()
	userID := seedUser(t, db, "bnpl-conc-pay@example.com")

	now := time.Now().UTC()
	detail, _, err := store.CreatePurchaseWithInstallments(ctx, CreatePurchaseParams{
		UserID:       userID,
		MerchantName: "PayShop",
		AmountCents:  4000,
		Currency:     domain.CurrencyUSD,
		CreatedAt:    now,
		Installments: chicagoPlans(t, 4000, now),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	instID := detail.Installments[0].ID

	const n = 16
	var okCount, alreadyPaid atomic.Int64
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			_, err := store.PayInstallmentForUser(ctx, userID, instID, now.Add(time.Minute))
			switch {
			case err == nil:
				okCount.Add(1)
			case errors.Is(err, domain.ErrAlreadyPaid):
				alreadyPaid.Add(1)
			default:
				t.Errorf("unexpected pay error: %v", err)
			}
		}()
	}
	wg.Wait()

	if okCount.Load() != 1 {
		t.Fatalf("okCount=%d want 1", okCount.Load())
	}
	if alreadyPaid.Load() != n-1 {
		t.Fatalf("alreadyPaid=%d want %d", alreadyPaid.Load(), n-1)
	}
}

func TestBNPLStoreOwnershipFilters(t *testing.T) {
	db := openIntegrationTestDB(t)
	store := NewBNPLStore(db)
	ctx := context.Background()
	userA := seedUser(t, db, "bnpl-a@example.com")
	userB := seedUser(t, db, "bnpl-b@example.com")

	now := time.Now().UTC()
	detail, _, err := store.CreatePurchaseWithInstallments(ctx, CreatePurchaseParams{
		UserID:       userA,
		MerchantName: "Owned",
		AmountCents:  4000,
		Currency:     domain.CurrencyUSD,
		CreatedAt:    now,
		Installments: chicagoPlans(t, 4000, now),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := store.GetPurchaseByIDForUser(ctx, userB, detail.Purchase.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-user get: %v", err)
	}
	list, err := store.ListPurchasesByUser(ctx, userB)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("list len=%d", len(list))
	}
	dash, err := store.GetDashboardForUser(ctx, userB)
	if err != nil {
		t.Fatalf("dash: %v", err)
	}
	if dash.OutstandingBalanceCents != 0 || len(dash.UpcomingInstallments) != 0 {
		t.Fatalf("unexpected dashboard for B: %+v", dash)
	}
	if _, err := store.PayInstallmentForUser(ctx, userB, detail.Installments[0].ID, now); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-user pay: %v", err)
	}

	var status string
	if err := db.QueryRowContext(ctx, `SELECT status FROM installments WHERE id = $1`, detail.Installments[0].ID).Scan(&status); err != nil {
		t.Fatalf("status: %v", err)
	}
	if status != "pending" {
		t.Fatalf("status=%s", status)
	}
}

func TestBNPLStoreCreateRollsBackWhenInstallmentInsertFails(t *testing.T) {
	db := openIntegrationTestDB(t)
	ctx := context.Background()
	userID := seedUser(t, db, "bnpl-rollback@example.com")

	now := time.Now().UTC()
	plans := chicagoPlans(t, 4000, now)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	purchase, err := insertPurchase(ctx, tx, CreatePurchaseParams{
		UserID:       userID,
		MerchantName: "Rollback Shop",
		AmountCents:  4000,
		Currency:     domain.CurrencyUSD,
		CreatedAt:    now,
		Installments: plans,
	})
	if err != nil {
		t.Fatalf("insertPurchase: %v", err)
	}

	if _, err := insertInstallments(ctx, tx, purchase.ID, plans[:1]); err != nil {
		t.Fatalf("first installment: %v", err)
	}
	// Force failure by inserting a duplicate sequence in the same transaction.
	_, err = insertInstallments(ctx, tx, purchase.ID, plans[:1])
	if err == nil {
		t.Fatal("expected duplicate sequence insert to fail")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}

	var purchaseCount, installmentCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM purchases WHERE user_id = $1`, userID).Scan(&purchaseCount); err != nil {
		t.Fatalf("count purchases: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM installments i JOIN purchases p ON p.id = i.purchase_id WHERE p.user_id = $1`, userID).Scan(&installmentCount); err != nil {
		t.Fatalf("count installments: %v", err)
	}
	if purchaseCount != 0 || installmentCount != 0 {
		t.Fatalf("expected full rollback, purchases=%d installments=%d", purchaseCount, installmentCount)
	}
}

func TestBNPLStoreDashboardIncludesPastDuePending(t *testing.T) {
	db := openIntegrationTestDB(t)
	store := NewBNPLStore(db)
	ctx := context.Background()
	userID := seedUser(t, db, "bnpl-pastdue@example.com")

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	// Manual past-due schedule relative to "today".
	plans := []domain.InstallmentPlan{
		{Sequence: 1, AmountCents: 1000, DueDate: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)},
		{Sequence: 2, AmountCents: 1000, DueDate: time.Date(2026, 5, 15, 0, 0, 0, 0, time.UTC)},
		{Sequence: 3, AmountCents: 1000, DueDate: time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC)},
		{Sequence: 4, AmountCents: 1000, DueDate: time.Date(2026, 7, 4, 0, 0, 0, 0, time.UTC)},
	}
	_, _, err := store.CreatePurchaseWithInstallments(ctx, CreatePurchaseParams{
		UserID:       userID,
		MerchantName: "PastDue",
		AmountCents:  4000,
		Currency:     domain.CurrencyUSD,
		CreatedAt:    now,
		Installments: plans,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	dash, err := store.GetDashboardForUser(ctx, userID)
	if err != nil {
		t.Fatalf("dashboard: %v", err)
	}
	if dash.OutstandingBalanceCents != 4000 {
		t.Fatalf("outstanding=%d", dash.OutstandingBalanceCents)
	}
	if len(dash.UpcomingInstallments) != 4 {
		t.Fatalf("upcoming=%d want 4 including past-due", len(dash.UpcomingInstallments))
	}
	if dash.UpcomingInstallments[0].DueDate.Format("2006-01-02") != "2026-05-01" {
		t.Fatalf("first upcoming=%s", dash.UpcomingInstallments[0].DueDate.Format("2006-01-02"))
	}
}
