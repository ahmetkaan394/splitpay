package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

type purchaseDetailResp struct {
	ID           string `json:"id"`
	MerchantName string `json:"merchant_name"`
	AmountCents  int64  `json:"amount_cents"`
	Currency     string `json:"currency"`
	CreatedAt    string `json:"created_at"`
	Installments []struct {
		ID          string  `json:"id"`
		PurchaseID  string  `json:"purchase_id"`
		Sequence    int     `json:"sequence"`
		AmountCents int64   `json:"amount_cents"`
		DueDate     string  `json:"due_date"`
		Status      string  `json:"status"`
		PaidAt      *string `json:"paid_at"`
	} `json:"installments"`
}

type purchasesListResp struct {
	Purchases []struct {
		ID                     string `json:"id"`
		MerchantName           string `json:"merchant_name"`
		AmountCents            int64  `json:"amount_cents"`
		RemainingCents         int64  `json:"remaining_cents"`
		PaidInstallmentsCount  int    `json:"paid_installments_count"`
		TotalInstallmentsCount int    `json:"total_installments_count"`
	} `json:"purchases"`
}

type dashboardResp struct {
	OutstandingBalanceCents int64 `json:"outstanding_balance_cents"`
	Currency                string `json:"currency"`
	UpcomingInstallments    []struct {
		ID           string `json:"id"`
		PurchaseID   string `json:"purchase_id"`
		MerchantName string `json:"merchant_name"`
		Sequence     int    `json:"sequence"`
		AmountCents  int64  `json:"amount_cents"`
		DueDate      string `json:"due_date"`
		Status       string `json:"status"`
	} `json:"upcoming_installments"`
}

type installmentResp struct {
	ID          string  `json:"id"`
	PurchaseID  string  `json:"purchase_id"`
	Sequence    int     `json:"sequence"`
	AmountCents int64   `json:"amount_cents"`
	DueDate     string  `json:"due_date"`
	Status      string  `json:"status"`
	PaidAt      *string `json:"paid_at"`
}

func doJSONWithHeaders(t *testing.T, handler http.Handler, method, path string, body any, bearer string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		reader = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, reader)
	req.RemoteAddr = "127.0.0.1:45678"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func registerUser(t *testing.T, env *testEnv, email string) authSuccessResp {
	t.Helper()
	rec := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email":    email,
		"password": "Integration-Test-Password-2026!",
	}, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("register %s: %d %s", email, rec.Code, rec.Body.String())
	}
	var resp authSuccessResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode register: %v", err)
	}
	return resp
}

func TestBNPLCreateListGetDashboardPayHappyPath(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)
	user := registerUser(t, env, "bnpl-happy@example.com")
	token := user.Tokens.AccessToken

	rec := doJSONWithHeaders(t, env.handler, http.MethodPost, "/api/v1/purchases", map[string]any{
		"merchant_name": "Acme Store",
		"amount_cents":  10001,
	}, token, map[string]string{"Idempotency-Key": "happy-1"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var detail purchaseDetailResp
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(detail.Installments) != 4 {
		t.Fatalf("installments=%d", len(detail.Installments))
	}
	var sum int64
	for _, inst := range detail.Installments {
		sum += inst.AmountCents
	}
	if sum != 10001 {
		t.Fatalf("sum=%d", sum)
	}
	if detail.Installments[0].AmountCents != 2501 {
		t.Fatalf("first amount=%d", detail.Installments[0].AmountCents)
	}

	listRec := doJSON(t, env.handler, http.MethodGet, "/api/v1/purchases", nil, token)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", listRec.Code, listRec.Body.String())
	}
	var list purchasesListResp
	_ = json.Unmarshal(listRec.Body.Bytes(), &list)
	if len(list.Purchases) != 1 || list.Purchases[0].RemainingCents != 10001 {
		t.Fatalf("list unexpected: %+v", list)
	}

	getRec := doJSON(t, env.handler, http.MethodGet, "/api/v1/purchases/"+detail.ID, nil, token)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get: %d %s", getRec.Code, getRec.Body.String())
	}

	dashRec := doJSON(t, env.handler, http.MethodGet, "/api/v1/dashboard", nil, token)
	if dashRec.Code != http.StatusOK {
		t.Fatalf("dashboard: %d %s", dashRec.Code, dashRec.Body.String())
	}
	var dash dashboardResp
	_ = json.Unmarshal(dashRec.Body.Bytes(), &dash)
	if dash.OutstandingBalanceCents != 10001 {
		t.Fatalf("outstanding=%d", dash.OutstandingBalanceCents)
	}

	payRec := doJSON(t, env.handler, http.MethodPost, "/api/v1/installments/"+detail.Installments[0].ID+"/pay", map[string]any{}, token)
	if payRec.Code != http.StatusOK {
		t.Fatalf("pay: %d %s", payRec.Code, payRec.Body.String())
	}
	var paid installmentResp
	_ = json.Unmarshal(payRec.Body.Bytes(), &paid)
	if paid.Status != "paid" || paid.PaidAt == nil {
		t.Fatalf("paid resp: %+v", paid)
	}

	dashRec = doJSON(t, env.handler, http.MethodGet, "/api/v1/dashboard", nil, token)
	_ = json.Unmarshal(dashRec.Body.Bytes(), &dash)
	if dash.OutstandingBalanceCents != 7500 {
		t.Fatalf("outstanding after pay=%d", dash.OutstandingBalanceCents)
	}
}

func TestBNPLIdempotencyReplayAndConflict(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)
	user := registerUser(t, env, "bnpl-idem-http@example.com")
	token := user.Tokens.AccessToken
	body := map[string]any{"merchant_name": "Acme", "amount_cents": 10001}

	rec1 := doJSONWithHeaders(t, env.handler, http.MethodPost, "/api/v1/purchases", body, token, map[string]string{"Idempotency-Key": "idem-http-1"})
	if rec1.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec1.Code, rec1.Body.String())
	}
	var first purchaseDetailResp
	_ = json.Unmarshal(rec1.Body.Bytes(), &first)

	rec2 := doJSONWithHeaders(t, env.handler, http.MethodPost, "/api/v1/purchases", body, token, map[string]string{"Idempotency-Key": "idem-http-1"})
	if rec2.Code != http.StatusOK {
		t.Fatalf("replay: %d %s", rec2.Code, rec2.Body.String())
	}
	var second purchaseDetailResp
	_ = json.Unmarshal(rec2.Body.Bytes(), &second)
	if second.ID != first.ID || len(second.Installments) != 4 {
		t.Fatalf("replay mismatch: %+v", second)
	}

	rec3 := doJSONWithHeaders(t, env.handler, http.MethodPost, "/api/v1/purchases", map[string]any{
		"merchant_name": "Acme",
		"amount_cents":  10002,
	}, token, map[string]string{"Idempotency-Key": "idem-http-1"})
	if rec3.Code != http.StatusConflict {
		t.Fatalf("conflict: %d %s", rec3.Code, rec3.Body.String())
	}
	var errResp apiErrorResp
	_ = json.Unmarshal(rec3.Body.Bytes(), &errResp)
	if errResp.Error.Code != "idempotency_conflict" {
		t.Fatalf("code=%s", errResp.Error.Code)
	}
}

func TestBNPLConcurrentIdempotentCreateHTTP(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)
	user := registerUser(t, env, "bnpl-conc-http@example.com")
	token := user.Tokens.AccessToken
	body := map[string]any{"merchant_name": "Shop", "amount_cents": 5000}

	const n = 12
	var created atomic.Int64
	var ok atomic.Int64
	ids := make([]string, n)
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		i := i
		go func() {
			defer wg.Done()
			rec := doJSONWithHeaders(t, env.handler, http.MethodPost, "/api/v1/purchases", body, token, map[string]string{"Idempotency-Key": "conc-http"})
			var detail purchaseDetailResp
			_ = json.Unmarshal(rec.Body.Bytes(), &detail)
			ids[i] = detail.ID
			switch rec.Code {
			case http.StatusCreated:
				created.Add(1)
				ok.Add(1)
			case http.StatusOK:
				ok.Add(1)
			default:
				t.Errorf("unexpected status %d: %s", rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()

	if created.Load() != 1 {
		t.Fatalf("created=%d", created.Load())
	}
	if ok.Load() != n {
		t.Fatalf("ok=%d", ok.Load())
	}
	for i := 1; i < n; i++ {
		if ids[i] != ids[0] {
			t.Fatalf("id mismatch")
		}
	}

	var purchaseCount, installmentCount int
	if err := env.db.QueryRow(`SELECT COUNT(*) FROM purchases`).Scan(&purchaseCount); err != nil {
		t.Fatalf("count purchases: %v", err)
	}
	if err := env.db.QueryRow(`SELECT COUNT(*) FROM installments`).Scan(&installmentCount); err != nil {
		t.Fatalf("count installments: %v", err)
	}
	if purchaseCount != 1 || installmentCount != 4 {
		t.Fatalf("purchase=%d installments=%d", purchaseCount, installmentCount)
	}
}

func TestBNPLConcurrentPayHTTP(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)
	user := registerUser(t, env, "bnpl-pay-http@example.com")
	token := user.Tokens.AccessToken

	rec := doJSON(t, env.handler, http.MethodPost, "/api/v1/purchases", map[string]any{
		"merchant_name": "PayMe",
		"amount_cents":  4000,
	}, token)
	var detail purchaseDetailResp
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	instID := detail.Installments[0].ID

	const n = 12
	var paidOK, alreadyPaid atomic.Int64
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			payRec := doJSON(t, env.handler, http.MethodPost, "/api/v1/installments/"+instID+"/pay", map[string]any{}, token)
			switch payRec.Code {
			case http.StatusOK:
				paidOK.Add(1)
			case http.StatusConflict:
				var errResp apiErrorResp
				_ = json.Unmarshal(payRec.Body.Bytes(), &errResp)
				if errResp.Error.Code == "already_paid" {
					alreadyPaid.Add(1)
				} else {
					t.Errorf("unexpected conflict code %s", errResp.Error.Code)
				}
			default:
				t.Errorf("unexpected status %d: %s", payRec.Code, payRec.Body.String())
			}
		}()
	}
	wg.Wait()

	if paidOK.Load() != 1 {
		t.Fatalf("paidOK=%d", paidOK.Load())
	}
	if alreadyPaid.Load() != n-1 {
		t.Fatalf("alreadyPaid=%d", alreadyPaid.Load())
	}
}

func TestBNPLCrossUserIDOR(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)
	userA := registerUser(t, env, "bnpl-idor-a@example.com")
	userB := registerUser(t, env, "bnpl-idor-b@example.com")

	rec := doJSON(t, env.handler, http.MethodPost, "/api/v1/purchases", map[string]any{
		"merchant_name": "Secret",
		"amount_cents":  4000,
	}, userA.Tokens.AccessToken)
	var detail purchaseDetailResp
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)

	listRec := doJSON(t, env.handler, http.MethodGet, "/api/v1/purchases", nil, userB.Tokens.AccessToken)
	var list purchasesListResp
	_ = json.Unmarshal(listRec.Body.Bytes(), &list)
	if len(list.Purchases) != 0 {
		t.Fatalf("B should see empty list")
	}

	dashRec := doJSON(t, env.handler, http.MethodGet, "/api/v1/dashboard", nil, userB.Tokens.AccessToken)
	var dash dashboardResp
	_ = json.Unmarshal(dashRec.Body.Bytes(), &dash)
	if dash.OutstandingBalanceCents != 0 {
		t.Fatalf("B outstanding=%d", dash.OutstandingBalanceCents)
	}

	getRec := doJSON(t, env.handler, http.MethodGet, "/api/v1/purchases/"+detail.ID, nil, userB.Tokens.AccessToken)
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("cross get: %d", getRec.Code)
	}

	payRec := doJSON(t, env.handler, http.MethodPost, "/api/v1/installments/"+detail.Installments[0].ID+"/pay", map[string]any{}, userB.Tokens.AccessToken)
	if payRec.Code != http.StatusNotFound {
		t.Fatalf("cross pay: %d", payRec.Code)
	}

	var status string
	if err := env.db.QueryRow(`SELECT status FROM installments WHERE id = $1`, detail.Installments[0].ID).Scan(&status); err != nil {
		t.Fatalf("status query: %v", err)
	}
	if status != "pending" {
		t.Fatalf("status=%s", status)
	}
}

func TestBNPLRejectsUserIDInjectionAndInvalidUUID(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)
	user := registerUser(t, env, "bnpl-inject@example.com")
	token := user.Tokens.AccessToken

	rec := doJSON(t, env.handler, http.MethodPost, "/api/v1/purchases", map[string]any{
		"merchant_name": "Acme",
		"amount_cents":  1000,
		"user_id":       uuid.NewString(),
	}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("injection: %d %s", rec.Code, rec.Body.String())
	}

	getRec := doJSON(t, env.handler, http.MethodGet, "/api/v1/purchases/not-a-uuid", nil, token)
	if getRec.Code != http.StatusBadRequest {
		t.Fatalf("bad uuid: %d", getRec.Code)
	}
}

func TestBNPLPostLogoutAccessRejected(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)
	user := registerUser(t, env, "bnpl-logout@example.com")
	access := user.Tokens.AccessToken
	refresh := user.Tokens.RefreshToken

	rec := doJSON(t, env.handler, http.MethodPost, "/api/v1/purchases", map[string]any{
		"merchant_name": "BeforeLogout",
		"amount_cents":  1000,
	}, access)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create before logout: %d", rec.Code)
	}

	logoutRec := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/logout", map[string]string{
		"refresh_token": refresh,
	}, "")
	if logoutRec.Code != http.StatusNoContent {
		t.Fatalf("logout: %d", logoutRec.Code)
	}

	dashRec := doJSON(t, env.handler, http.MethodGet, "/api/v1/dashboard", nil, access)
	if dashRec.Code != http.StatusUnauthorized {
		t.Fatalf("dashboard after logout: %d", dashRec.Code)
	}
	createRec := doJSON(t, env.handler, http.MethodPost, "/api/v1/purchases", map[string]any{
		"merchant_name": "AfterLogout",
		"amount_cents":  1000,
	}, access)
	if createRec.Code != http.StatusUnauthorized {
		t.Fatalf("create after logout: %d", createRec.Code)
	}
}
