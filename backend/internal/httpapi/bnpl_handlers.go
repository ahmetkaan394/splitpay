package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"splitpay/backend/internal/domain"
	"splitpay/backend/internal/service"
)

type bnplHandlers struct {
	purchaseService *service.PurchaseService
	logger          *slog.Logger
}

type createPurchaseRequest struct {
	MerchantName string `json:"merchant_name"`
	AmountCents  int64  `json:"amount_cents"`
}

type installmentResponse struct {
	ID          string  `json:"id"`
	PurchaseID  string  `json:"purchase_id"`
	Sequence    int     `json:"sequence"`
	AmountCents int64   `json:"amount_cents"`
	DueDate     string  `json:"due_date"`
	Status      string  `json:"status"`
	PaidAt      *string `json:"paid_at"`
}

type purchaseDetailResponse struct {
	ID           string                `json:"id"`
	MerchantName string                `json:"merchant_name"`
	AmountCents  int64                 `json:"amount_cents"`
	Currency     string                `json:"currency"`
	CreatedAt    string                `json:"created_at"`
	Installments []installmentResponse `json:"installments"`
}

type purchaseListItemResponse struct {
	ID                     string `json:"id"`
	MerchantName           string `json:"merchant_name"`
	AmountCents            int64  `json:"amount_cents"`
	Currency               string `json:"currency"`
	CreatedAt              string `json:"created_at"`
	PaidInstallmentsCount  int    `json:"paid_installments_count"`
	TotalInstallmentsCount int    `json:"total_installments_count"`
	RemainingCents         int64  `json:"remaining_cents"`
}

type purchasesListResponse struct {
	Purchases []purchaseListItemResponse `json:"purchases"`
}

type upcomingInstallmentResponse struct {
	ID           string `json:"id"`
	PurchaseID   string `json:"purchase_id"`
	MerchantName string `json:"merchant_name"`
	Sequence     int    `json:"sequence"`
	AmountCents  int64  `json:"amount_cents"`
	DueDate      string `json:"due_date"`
	Status       string `json:"status"`
}

type dashboardResponse struct {
	OutstandingBalanceCents int64                          `json:"outstanding_balance_cents"`
	Currency                string                         `json:"currency"`
	UpcomingInstallments    []upcomingInstallmentResponse  `json:"upcoming_installments"`
}

func toInstallmentResponse(inst domain.Installment) installmentResponse {
	var paidAt *string
	if inst.PaidAt != nil {
		s := inst.PaidAt.UTC().Format(time.RFC3339)
		paidAt = &s
	}
	return installmentResponse{
		ID:          inst.ID.String(),
		PurchaseID:  inst.PurchaseID.String(),
		Sequence:    inst.Sequence,
		AmountCents: inst.AmountCents,
		DueDate:     formatDueDate(inst.DueDate),
		Status:      string(inst.Status),
		PaidAt:      paidAt,
	}
}

func toPurchaseDetailResponse(detail domain.PurchaseDetail) purchaseDetailResponse {
	installments := make([]installmentResponse, 0, len(detail.Installments))
	for _, inst := range detail.Installments {
		installments = append(installments, toInstallmentResponse(inst))
	}
	return purchaseDetailResponse{
		ID:           detail.Purchase.ID.String(),
		MerchantName: detail.Purchase.MerchantName,
		AmountCents:  detail.Purchase.AmountCents,
		Currency:     detail.Purchase.Currency,
		CreatedAt:    detail.Purchase.CreatedAt.UTC().Format(time.RFC3339),
		Installments: installments,
	}
}

func formatDueDate(t time.Time) string {
	return t.Format("2006-01-02")
}

func (h *bnplHandlers) requirePrincipal(w http.ResponseWriter, r *http.Request) (domain.SessionPrincipal, bool) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return domain.SessionPrincipal{}, false
	}
	return principal, true
}

func (h *bnplHandlers) writeBNPLError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalidInput):
		writeError(w, r, http.StatusBadRequest, "validation_error", validationMessage(err))
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, r, http.StatusNotFound, "not_found", "Resource not found")
	case errors.Is(err, domain.ErrIdempotencyConflict):
		writeError(w, r, http.StatusConflict, "idempotency_conflict", "Idempotency-Key was reused with a different request payload")
	case errors.Is(err, domain.ErrAlreadyPaid):
		writeError(w, r, http.StatusConflict, "already_paid", "Installment is already paid")
	default:
		h.logger.ErrorContext(
			r.Context(),
			op+" failed",
			slog.String("request_id", RequestIDFromContext(r.Context())),
			slog.String("error", err.Error()),
		)
		writeError(w, r, http.StatusInternalServerError, "internal_error", "An unexpected error occurred")
	}
}

func (h *bnplHandlers) handleDashboard(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}

	dash, err := h.purchaseService.GetDashboard(r.Context(), principal.UserID)
	if err != nil {
		h.writeBNPLError(w, r, "dashboard", err)
		return
	}

	upcoming := make([]upcomingInstallmentResponse, 0, len(dash.UpcomingInstallments))
	for _, u := range dash.UpcomingInstallments {
		upcoming = append(upcoming, upcomingInstallmentResponse{
			ID:           u.ID.String(),
			PurchaseID:   u.PurchaseID.String(),
			MerchantName: u.MerchantName,
			Sequence:     u.Sequence,
			AmountCents:  u.AmountCents,
			DueDate:      formatDueDate(u.DueDate),
			Status:       string(u.Status),
		})
	}
	writeJSON(w, http.StatusOK, dashboardResponse{
		OutstandingBalanceCents: dash.OutstandingBalanceCents,
		Currency:                dash.Currency,
		UpcomingInstallments:    upcoming,
	})
}

func (h *bnplHandlers) handleCreatePurchase(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}

	var req createPurchaseRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		writeDecodeError(w, r, err)
		return
	}

	var keyPtr *string
	if raw := strings.TrimSpace(r.Header.Get("Idempotency-Key")); raw != "" {
		keyPtr = &raw
	}

	detail, created, err := h.purchaseService.CreatePurchase(
		r.Context(),
		principal.UserID,
		req.MerchantName,
		req.AmountCents,
		keyPtr,
	)
	if err != nil {
		h.writeBNPLError(w, r, "create purchase", err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, toPurchaseDetailResponse(detail))
}

func (h *bnplHandlers) handleListPurchases(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}

	items, err := h.purchaseService.ListPurchases(r.Context(), principal.UserID)
	if err != nil {
		h.writeBNPLError(w, r, "list purchases", err)
		return
	}

	out := make([]purchaseListItemResponse, 0, len(items))
	for _, item := range items {
		out = append(out, purchaseListItemResponse{
			ID:                     item.ID.String(),
			MerchantName:           item.MerchantName,
			AmountCents:            item.AmountCents,
			Currency:               item.Currency,
			CreatedAt:              item.CreatedAt.UTC().Format(time.RFC3339),
			PaidInstallmentsCount:  item.PaidInstallmentsCount,
			TotalInstallmentsCount: item.TotalInstallmentsCount,
			RemainingCents:         item.RemainingCents,
		})
	}
	writeJSON(w, http.StatusOK, purchasesListResponse{Purchases: out})
}

func (h *bnplHandlers) handleGetPurchase(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}

	purchaseID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "validation_error", "purchase id must be a valid UUID")
		return
	}

	detail, err := h.purchaseService.GetPurchase(r.Context(), principal.UserID, purchaseID)
	if err != nil {
		h.writeBNPLError(w, r, "get purchase", err)
		return
	}
	writeJSON(w, http.StatusOK, toPurchaseDetailResponse(detail))
}

func (h *bnplHandlers) handlePayInstallment(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}

	installmentID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "validation_error", "installment id must be a valid UUID")
		return
	}

	inst, err := h.purchaseService.PayInstallment(r.Context(), principal.UserID, installmentID)
	if err != nil {
		h.writeBNPLError(w, r, "pay installment", err)
		return
	}
	writeJSON(w, http.StatusOK, toInstallmentResponse(inst))
}
