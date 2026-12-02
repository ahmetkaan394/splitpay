package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"splitpay/backend/internal/domain"
)

const createPurchaseMaxAttempts = 3

// BNPLStore persists purchases and installments with ownership filters.
type BNPLStore struct {
	db *sql.DB
}

// NewBNPLStore returns a BNPLStore using db.
func NewBNPLStore(db *sql.DB) *BNPLStore {
	return &BNPLStore{db: db}
}

// CreatePurchaseParams carries validated create-purchase inputs.
type CreatePurchaseParams struct {
	UserID                 uuid.UUID
	MerchantName           string
	AmountCents            int64
	Currency               string
	IdempotencyKey         *string
	IdempotencyRequestHash *string
	CreatedAt              time.Time
	Installments           []domain.InstallmentPlan
}

// CreatePurchaseWithInstallments atomically inserts a purchase and its four
// installments. When IdempotencyKey is set, concurrent identical requests share
// one committed purchase under READ COMMITTED via ON CONFLICT DO NOTHING.
func (s *BNPLStore) CreatePurchaseWithInstallments(
	ctx context.Context,
	params CreatePurchaseParams,
) (domain.PurchaseDetail, bool, error) {
	if len(params.Installments) != domain.InstallmentCount {
		return domain.PurchaseDetail{}, false, fmt.Errorf("expected %d installments, got %d", domain.InstallmentCount, len(params.Installments))
	}
	if params.IdempotencyKey == nil {
		detail, err := s.insertPurchaseWithInstallments(ctx, params)
		if err != nil {
			return domain.PurchaseDetail{}, false, err
		}
		return detail, true, nil
	}

	for attempt := 1; attempt <= createPurchaseMaxAttempts; attempt++ {
		detail, created, found, err := s.tryCreateOrReplayKeyedPurchase(ctx, params)
		if err != nil {
			return domain.PurchaseDetail{}, false, err
		}
		if found {
			return detail, created, nil
		}
		// Winner rolled back before commit; unique key is free again — retry.
	}
	return domain.PurchaseDetail{}, false, fmt.Errorf(
		"idempotent purchase create exhausted %d attempts without insert or committed lookup for user %s key %q",
		createPurchaseMaxAttempts,
		params.UserID,
		*params.IdempotencyKey,
	)
}

func (s *BNPLStore) tryCreateOrReplayKeyedPurchase(
	ctx context.Context,
	params CreatePurchaseParams,
) (detail domain.PurchaseDetail, created bool, found bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.PurchaseDetail{}, false, false, fmt.Errorf("begin create purchase tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	purchase, inserted, err := insertPurchaseOnConflictDoNothing(ctx, tx, params)
	if err != nil {
		return domain.PurchaseDetail{}, false, false, err
	}
	if inserted {
		installments, err := insertInstallments(ctx, tx, purchase.ID, params.Installments)
		if err != nil {
			return domain.PurchaseDetail{}, false, false, err
		}
		if err := tx.Commit(); err != nil {
			return domain.PurchaseDetail{}, false, false, fmt.Errorf("commit create purchase: %w", err)
		}
		return domain.PurchaseDetail{Purchase: purchase, Installments: installments}, true, true, nil
	}

	// Conflict path: no rows written in this tx.
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		return domain.PurchaseDetail{}, false, false, fmt.Errorf("rollback conflict create: %w", err)
	}

	existing, err := s.getPurchaseByIdempotencyKey(ctx, params.UserID, *params.IdempotencyKey)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.PurchaseDetail{}, false, false, nil
	}
	if err != nil {
		return domain.PurchaseDetail{}, false, false, err
	}
	if existing.Purchase.IdempotencyRequestHash == nil || params.IdempotencyRequestHash == nil ||
		*existing.Purchase.IdempotencyRequestHash != *params.IdempotencyRequestHash {
		return domain.PurchaseDetail{}, false, false, domain.ErrIdempotencyConflict
	}
	return existing, false, true, nil
}

func (s *BNPLStore) insertPurchaseWithInstallments(
	ctx context.Context,
	params CreatePurchaseParams,
) (domain.PurchaseDetail, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.PurchaseDetail{}, fmt.Errorf("begin create purchase tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	purchase, err := insertPurchase(ctx, tx, params)
	if err != nil {
		return domain.PurchaseDetail{}, err
	}
	installments, err := insertInstallments(ctx, tx, purchase.ID, params.Installments)
	if err != nil {
		return domain.PurchaseDetail{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.PurchaseDetail{}, fmt.Errorf("commit create purchase: %w", err)
	}
	return domain.PurchaseDetail{Purchase: purchase, Installments: installments}, nil
}

func insertPurchase(ctx context.Context, tx *sql.Tx, params CreatePurchaseParams) (domain.Purchase, error) {
	var p domain.Purchase
	var key sql.NullString
	var hash sql.NullString
	err := tx.QueryRowContext(
		ctx,
		`INSERT INTO purchases (
			user_id, merchant_name, amount_cents, currency,
			idempotency_key, idempotency_request_hash, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, user_id, merchant_name, amount_cents, currency,
			idempotency_key, idempotency_request_hash, created_at`,
		params.UserID,
		params.MerchantName,
		params.AmountCents,
		params.Currency,
		params.IdempotencyKey,
		params.IdempotencyRequestHash,
		params.CreatedAt,
	).Scan(
		&p.ID, &p.UserID, &p.MerchantName, &p.AmountCents, &p.Currency,
		&key, &hash, &p.CreatedAt,
	)
	if err != nil {
		return domain.Purchase{}, fmt.Errorf("insert purchase: %w", err)
	}
	p.IdempotencyKey = nullStringPtr(key)
	p.IdempotencyRequestHash = nullStringPtr(hash)
	return p, nil
}

func insertPurchaseOnConflictDoNothing(
	ctx context.Context,
	tx *sql.Tx,
	params CreatePurchaseParams,
) (domain.Purchase, bool, error) {
	var p domain.Purchase
	var key sql.NullString
	var hash sql.NullString
	err := tx.QueryRowContext(
		ctx,
		`INSERT INTO purchases (
			user_id, merchant_name, amount_cents, currency,
			idempotency_key, idempotency_request_hash, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (user_id, idempotency_key) WHERE idempotency_key IS NOT NULL
		DO NOTHING
		RETURNING id, user_id, merchant_name, amount_cents, currency,
			idempotency_key, idempotency_request_hash, created_at`,
		params.UserID,
		params.MerchantName,
		params.AmountCents,
		params.Currency,
		params.IdempotencyKey,
		params.IdempotencyRequestHash,
		params.CreatedAt,
	).Scan(
		&p.ID, &p.UserID, &p.MerchantName, &p.AmountCents, &p.Currency,
		&key, &hash, &p.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Purchase{}, false, nil
	}
	if err != nil {
		return domain.Purchase{}, false, fmt.Errorf("insert purchase on conflict: %w", err)
	}
	p.IdempotencyKey = nullStringPtr(key)
	p.IdempotencyRequestHash = nullStringPtr(hash)
	return p, true, nil
}

func insertInstallments(
	ctx context.Context,
	tx *sql.Tx,
	purchaseID uuid.UUID,
	plans []domain.InstallmentPlan,
) ([]domain.Installment, error) {
	out := make([]domain.Installment, 0, len(plans))
	for _, plan := range plans {
		var inst domain.Installment
		var status string
		var paidAt sql.NullTime
		err := tx.QueryRowContext(
			ctx,
			`INSERT INTO installments (purchase_id, sequence, amount_cents, due_date, status)
			 VALUES ($1, $2, $3, $4::date, 'pending')
			 RETURNING id, purchase_id, sequence, amount_cents, due_date, status, paid_at`,
			purchaseID,
			plan.Sequence,
			plan.AmountCents,
			plan.DueDate.Format("2006-01-02"),
		).Scan(
			&inst.ID, &inst.PurchaseID, &inst.Sequence, &inst.AmountCents,
			&inst.DueDate, &status, &paidAt,
		)
		if err != nil {
			return nil, fmt.Errorf("insert installment sequence %d: %w", plan.Sequence, err)
		}
		inst.Status = domain.InstallmentStatus(status)
		if paidAt.Valid {
			t := paidAt.Time.UTC()
			inst.PaidAt = &t
		}
		out = append(out, inst)
	}
	return out, nil
}

// ListPurchasesByUser returns newest-first purchase summaries for the user.
func (s *BNPLStore) ListPurchasesByUser(ctx context.Context, userID uuid.UUID) ([]domain.PurchaseListItem, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT
			p.id,
			p.merchant_name,
			p.amount_cents,
			p.currency,
			p.created_at,
			COUNT(*) FILTER (WHERE i.status = 'paid')::int AS paid_count,
			COUNT(*)::int AS total_count,
			COALESCE(SUM(i.amount_cents) FILTER (WHERE i.status = 'pending'), 0)::bigint AS remaining_cents
		FROM purchases p
		JOIN installments i ON i.purchase_id = p.id
		WHERE p.user_id = $1
		GROUP BY p.id
		ORDER BY p.created_at DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list purchases: %w", err)
	}
	defer rows.Close()

	items := make([]domain.PurchaseListItem, 0)
	for rows.Next() {
		var item domain.PurchaseListItem
		if err := rows.Scan(
			&item.ID,
			&item.MerchantName,
			&item.AmountCents,
			&item.Currency,
			&item.CreatedAt,
			&item.PaidInstallmentsCount,
			&item.TotalInstallmentsCount,
			&item.RemainingCents,
		); err != nil {
			return nil, fmt.Errorf("scan purchase list item: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate purchase list: %w", err)
	}
	return items, nil
}

// GetPurchaseByIDForUser returns a purchase detail owned by userID.
func (s *BNPLStore) GetPurchaseByIDForUser(
	ctx context.Context,
	userID, purchaseID uuid.UUID,
) (domain.PurchaseDetail, error) {
	return s.getPurchaseDetail(ctx, userID, &purchaseID, nil)
}

func (s *BNPLStore) getPurchaseByIdempotencyKey(
	ctx context.Context,
	userID uuid.UUID,
	idempotencyKey string,
) (domain.PurchaseDetail, error) {
	return s.getPurchaseDetail(ctx, userID, nil, &idempotencyKey)
}

func (s *BNPLStore) getPurchaseDetail(
	ctx context.Context,
	userID uuid.UUID,
	purchaseID *uuid.UUID,
	idempotencyKey *string,
) (domain.PurchaseDetail, error) {
	var p domain.Purchase
	var key sql.NullString
	var hash sql.NullString

	var err error
	switch {
	case purchaseID != nil:
		err = s.db.QueryRowContext(
			ctx,
			`SELECT id, user_id, merchant_name, amount_cents, currency,
				idempotency_key, idempotency_request_hash, created_at
			 FROM purchases
			 WHERE id = $1 AND user_id = $2`,
			*purchaseID, userID,
		).Scan(
			&p.ID, &p.UserID, &p.MerchantName, &p.AmountCents, &p.Currency,
			&key, &hash, &p.CreatedAt,
		)
	case idempotencyKey != nil:
		err = s.db.QueryRowContext(
			ctx,
			`SELECT id, user_id, merchant_name, amount_cents, currency,
				idempotency_key, idempotency_request_hash, created_at
			 FROM purchases
			 WHERE user_id = $1 AND idempotency_key = $2`,
			userID, *idempotencyKey,
		).Scan(
			&p.ID, &p.UserID, &p.MerchantName, &p.AmountCents, &p.Currency,
			&key, &hash, &p.CreatedAt,
		)
	default:
		return domain.PurchaseDetail{}, fmt.Errorf("getPurchaseDetail: missing lookup key")
	}
	if errors.Is(err, sql.ErrNoRows) {
		return domain.PurchaseDetail{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.PurchaseDetail{}, fmt.Errorf("get purchase: %w", err)
	}
	p.IdempotencyKey = nullStringPtr(key)
	p.IdempotencyRequestHash = nullStringPtr(hash)

	installments, err := s.listInstallmentsForPurchase(ctx, p.ID)
	if err != nil {
		return domain.PurchaseDetail{}, err
	}
	if len(installments) != domain.InstallmentCount {
		return domain.PurchaseDetail{}, fmt.Errorf(
			"purchase %s has %d installments, want %d",
			p.ID, len(installments), domain.InstallmentCount,
		)
	}
	return domain.PurchaseDetail{Purchase: p, Installments: installments}, nil
}

func (s *BNPLStore) listInstallmentsForPurchase(ctx context.Context, purchaseID uuid.UUID) ([]domain.Installment, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, purchase_id, sequence, amount_cents, due_date, status, paid_at
		 FROM installments
		 WHERE purchase_id = $1
		 ORDER BY sequence ASC`,
		purchaseID,
	)
	if err != nil {
		return nil, fmt.Errorf("list installments: %w", err)
	}
	defer rows.Close()

	out := make([]domain.Installment, 0, domain.InstallmentCount)
	for rows.Next() {
		inst, err := scanInstallment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inst)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate installments: %w", err)
	}
	return out, nil
}

// GetDashboardForUser returns outstanding pending balance and next pending installments
// (including past-due pending rows) for the user.
func (s *BNPLStore) GetDashboardForUser(ctx context.Context, userID uuid.UUID) (domain.Dashboard, error) {
	var outstanding sql.NullInt64
	err := s.db.QueryRowContext(
		ctx,
		`SELECT COALESCE(SUM(i.amount_cents), 0)::bigint
		 FROM installments i
		 JOIN purchases p ON p.id = i.purchase_id
		 WHERE p.user_id = $1 AND i.status = 'pending'`,
		userID,
	).Scan(&outstanding)
	if err != nil {
		return domain.Dashboard{}, fmt.Errorf("dashboard outstanding: %w", err)
	}

	rows, err := s.db.QueryContext(
		ctx,
		`SELECT i.id, i.purchase_id, p.merchant_name, i.sequence, i.amount_cents, i.due_date, i.status
		 FROM installments i
		 JOIN purchases p ON p.id = i.purchase_id
		 WHERE p.user_id = $1 AND i.status = 'pending'
		 ORDER BY i.due_date ASC, i.sequence ASC
		 LIMIT 10`,
		userID,
	)
	if err != nil {
		return domain.Dashboard{}, fmt.Errorf("dashboard upcoming: %w", err)
	}
	defer rows.Close()

	upcoming := make([]domain.UpcomingInstallment, 0)
	for rows.Next() {
		var u domain.UpcomingInstallment
		var status string
		if err := rows.Scan(
			&u.ID, &u.PurchaseID, &u.MerchantName, &u.Sequence,
			&u.AmountCents, &u.DueDate, &status,
		); err != nil {
			return domain.Dashboard{}, fmt.Errorf("scan upcoming installment: %w", err)
		}
		u.Status = domain.InstallmentStatus(status)
		upcoming = append(upcoming, u)
	}
	if err := rows.Err(); err != nil {
		return domain.Dashboard{}, fmt.Errorf("iterate upcoming installments: %w", err)
	}

	balance := int64(0)
	if outstanding.Valid {
		balance = outstanding.Int64
	}
	return domain.Dashboard{
		OutstandingBalanceCents: balance,
		Currency:                domain.CurrencyUSD,
		UpcomingInstallments:    upcoming,
	}, nil
}

// PayInstallmentForUser locks the owned installment row and transitions pending → paid.
func (s *BNPLStore) PayInstallmentForUser(
	ctx context.Context,
	userID, installmentID uuid.UUID,
	now time.Time,
) (domain.Installment, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Installment{}, fmt.Errorf("begin pay installment tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var inst domain.Installment
	var status string
	var paidAt sql.NullTime
	err = tx.QueryRowContext(
		ctx,
		`SELECT i.id, i.purchase_id, i.sequence, i.amount_cents, i.due_date, i.status, i.paid_at
		 FROM installments i
		 JOIN purchases p ON p.id = i.purchase_id
		 WHERE i.id = $1 AND p.user_id = $2
		 FOR UPDATE OF i`,
		installmentID, userID,
	).Scan(
		&inst.ID, &inst.PurchaseID, &inst.Sequence, &inst.AmountCents,
		&inst.DueDate, &status, &paidAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Installment{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Installment{}, fmt.Errorf("lock installment: %w", err)
	}
	inst.Status = domain.InstallmentStatus(status)
	if paidAt.Valid {
		t := paidAt.Time.UTC()
		inst.PaidAt = &t
	}
	if inst.Status == domain.InstallmentStatusPaid {
		return domain.Installment{}, domain.ErrAlreadyPaid
	}

	err = tx.QueryRowContext(
		ctx,
		`UPDATE installments
		 SET status = 'paid', paid_at = $2
		 WHERE id = $1
		 RETURNING id, purchase_id, sequence, amount_cents, due_date, status, paid_at`,
		installmentID, now.UTC(),
	).Scan(
		&inst.ID, &inst.PurchaseID, &inst.Sequence, &inst.AmountCents,
		&inst.DueDate, &status, &paidAt,
	)
	if err != nil {
		return domain.Installment{}, fmt.Errorf("update installment paid: %w", err)
	}
	inst.Status = domain.InstallmentStatus(status)
	if paidAt.Valid {
		t := paidAt.Time.UTC()
		inst.PaidAt = &t
	}

	if err := tx.Commit(); err != nil {
		return domain.Installment{}, fmt.Errorf("commit pay installment: %w", err)
	}
	return inst, nil
}

type scannable interface {
	Scan(dest ...any) error
}

func scanInstallment(row scannable) (domain.Installment, error) {
	var inst domain.Installment
	var status string
	var paidAt sql.NullTime
	if err := row.Scan(
		&inst.ID, &inst.PurchaseID, &inst.Sequence, &inst.AmountCents,
		&inst.DueDate, &status, &paidAt,
	); err != nil {
		return domain.Installment{}, fmt.Errorf("scan installment: %w", err)
	}
	inst.Status = domain.InstallmentStatus(status)
	if paidAt.Valid {
		t := paidAt.Time.UTC()
		inst.PaidAt = &t
	}
	return inst, nil
}

func nullStringPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	s := ns.String
	return &s
}
