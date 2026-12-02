package httpapi_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"splitpay/backend/internal/auth"
	"splitpay/backend/internal/clock"
	"splitpay/backend/internal/config"
	"splitpay/backend/internal/httpapi"
	"splitpay/backend/internal/ratelimit"
	"splitpay/backend/internal/service"
	"splitpay/backend/internal/store/postgres"
)

type failingPinger struct{}

func (failingPinger) Ping(context.Context) error {
	return errors.New("pq: password authentication failed for user secret_internal_info")
}

type apiErrorResp struct {
	Error struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"request_id"`
	} `json:"error"`
}

type authSuccessResp struct {
	User struct {
		ID        string `json:"id"`
		Email     string `json:"email"`
		CreatedAt string `json:"created_at"`
	} `json:"user"`
	Tokens struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	} `json:"tokens"`
}

type refreshSuccessResp struct {
	Tokens struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	} `json:"tokens"`
}

type meResp struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	CreatedAt string `json:"created_at"`
}

// --- Pure unit/middleware tests (run even in -short mode) ---

func TestHTTPSPolicyMiddlewareTrustedProxyEnforcement(t *testing.T) {
	trustedProxy := netip.MustParsePrefix("10.0.0.0/8")
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	handler := httpapi.RequestIDMiddleware(
		httpapi.HTTPSPolicyMiddleware(config.EnvProduction, []netip.Prefix{trustedProxy})(next),
	)

	// 1. Plain HTTP without proxy header -> 403.
	req := httptest.NewRequest(http.MethodGet, "http://api.example.com/health", nil)
	req.RemoteAddr = "203.0.113.5:54321"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for plain HTTP, got %d", rec.Code)
	}

	// 2. Spoofed X-Forwarded-Proto: https from untrusted peer -> 403.
	req = httptest.NewRequest(http.MethodGet, "http://api.example.com/health", nil)
	req.RemoteAddr = "203.0.113.5:54321"
	req.Header.Set("X-Forwarded-Proto", "https")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for spoofed X-Forwarded-Proto from untrusted IP, got %d", rec.Code)
	}

	// 3. X-Forwarded-Proto: https from trusted proxy CIDR -> 200 + HSTS.
	req = httptest.NewRequest(http.MethodGet, "http://api.example.com/health", nil)
	req.RemoteAddr = "10.1.2.3:44321"
	req.Header.Set("X-Forwarded-Proto", "https")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from trusted proxy with HTTPS proto, got %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Strict-Transport-Security"), "max-age=31536000") {
		t.Fatalf("expected HSTS header, got %q", rec.Header().Get("Strict-Transport-Security"))
	}

	// 4. Direct TLS -> 200 + HSTS.
	req = httptest.NewRequest(http.MethodGet, "https://api.example.com/health", nil)
	req.RemoteAddr = "203.0.113.5:54321"
	req.TLS = &tls.ConnectionState{}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for direct TLS, got %d", rec.Code)
	}
}

func TestExtractClientIPIgnoresSpoofedForwardedFor(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}

	// Untrusted peer spoofing X-Forwarded-For must be ignored.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.77:12345"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := httpapi.ExtractClientIP(req, trusted); got != "198.51.100.77" {
		t.Fatalf("expected direct peer IP 198.51.100.77, got %q", got)
	}

	// Trusted proxy appending real client IP right-most.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.5:12345"
	req.Header.Set("X-Forwarded-For", "9.9.9.9, 198.51.100.88")
	if got := httpapi.ExtractClientIP(req, trusted); got != "198.51.100.88" {
		t.Fatalf("expected right-most untrusted IP 198.51.100.88, got %q", got)
	}
}

func TestRateLimitMiddlewareReturns429WithRetryAfter(t *testing.T) {
	clk := clock.NewFakeClock(time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC))
	lim := ratelimit.NewBoundedLimiter(rate.Every(10*time.Second), 1, 100, time.Minute, clk)

	handler := httpapi.RequestIDMiddleware(
		httpapi.RateLimitByIPMiddleware(lim, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})),
	)

	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req1.RemoteAddr = "192.0.2.10:1111"
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 1st request 200, got %d", rec1.Code)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req2.RemoteAddr = "192.0.2.10:1112"
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 2nd request 429, got %d", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429 response")
	}
}

// --- Full PostgreSQL 18 HTTP Integration Tests ---

type testEnv struct {
	db         *sql.DB
	handler    http.Handler
	clk        *clock.FakeClock
	keys       map[string][]byte
	jwtManager *auth.JWTManager
	authStore  *postgres.AuthStore
	authSvc    *service.AuthService
	cfg        config.Config
	logBuf     *bytes.Buffer
}

func setupHTTPIntegrationEnv(t *testing.T) *testEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping PostgreSQL HTTP integration test in -short mode")
	}

	testURL := os.Getenv("TEST_DATABASE_URL")
	devURL := os.Getenv("DATABASE_URL")
	if err := postgres.ValidateTestDatabaseURL(testURL, devURL); err != nil {
		t.Fatalf("unsafe TEST_DATABASE_URL configuration: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := postgres.Open(ctx, testURL)
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// Serialize migrate/truncate against packages sharing TEST_DATABASE_URL.
	lockCtx, lockCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer lockCancel()
	const integrationTestLockKey int64 = 0x53504C54 // must match postgres testdb lock key
	lockConn, err := db.Conn(lockCtx)
	if err != nil {
		t.Fatalf("open lock connection: %v", err)
	}
	if _, err := lockConn.ExecContext(lockCtx, `SELECT pg_advisory_lock($1)`, integrationTestLockKey); err != nil {
		_ = lockConn.Close()
		t.Fatalf("acquire integration test advisory lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = lockConn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, integrationTestLockKey)
		_ = lockConn.Close()
	})

	if _, err := postgres.MigrateUp(ctx, db); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	if _, err := db.ExecContext(ctx, `TRUNCATE TABLE installments, purchases, refresh_tokens, auth_sessions, users CASCADE`); err != nil {
		t.Fatalf("truncate test tables: %v", err)
	}

	clk := clock.NewFakeClock(time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC))
	keys := map[string][]byte{
		"k1": []byte("0123456789abcdef0123456789abcdef"),
		"k2": []byte("fedcba9876543210fedcba9876543210"),
	}
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatalf("LoadLocation America/Chicago: %v", err)
	}
	cfg := config.Config{
		AppEnv:              config.EnvLocal,
		Port:                8080,
		JWTSigningKeys:      keys,
		JWTActiveKID:        "k1",
		JWTIssuer:           "splitpay-api",
		JWTAudience:         "splitpay-mobile",
		JWTAccessTTL:        15 * time.Minute,
		RefreshTokenTTL:     336 * time.Hour,
		AppTimezone:         "America/Chicago",
		AppLocation:         chicago,
		RateLimitMaxEntries: 1000,
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	hasher, err := auth.NewPasswordHasher(auth.DefaultArgon2Params())
	if err != nil {
		t.Fatalf("NewPasswordHasher: %v", err)
	}
	jwtMgr, err := auth.NewJWTManager(keys, cfg.JWTActiveKID, cfg.JWTIssuer, cfg.JWTAudience, cfg.JWTAccessTTL, clk)
	if err != nil {
		t.Fatalf("NewJWTManager: %v", err)
	}

	store := postgres.NewAuthStore(db)
	svc := service.NewAuthService(store, hasher, jwtMgr, clk, cfg.RefreshTokenTTL, logger)
	bnplStore := postgres.NewBNPLStore(db)
	purchaseSvc := service.NewPurchaseService(bnplStore, clk, cfg.AppLocation, logger)

	// Generous rate limiters so functional & concurrency tests exercise endpoints without tripping burst limits.
	limiters := &httpapi.RateLimiters{
		RegisterIP: ratelimit.NewBoundedLimiter(rate.Limit(100), 100, 1000, time.Minute, clk),
		LoginIP:    ratelimit.NewBoundedLimiter(rate.Limit(100), 100, 1000, time.Minute, clk),
		LoginEmail: ratelimit.NewBoundedLimiter(rate.Limit(100), 100, 1000, time.Minute, clk),
		RefreshIP:  ratelimit.NewBoundedLimiter(rate.Limit(100), 100, 1000, time.Minute, clk),
	}

	handler := httpapi.NewHandler(httpapi.Dependencies{
		Config:          cfg,
		Logger:          logger,
		JWTManager:      jwtMgr,
		AuthService:     svc,
		PurchaseService: purchaseSvc,
		HealthPinger:    store,
		RateLimiters:    limiters,
	})

	return &testEnv{
		db:         db,
		handler:    handler,
		clk:        clk,
		keys:       keys,
		jwtManager: jwtMgr,
		authStore:  store,
		authSvc:    svc,
		cfg:        cfg,
		logBuf:     &logBuf,
	}
}

func doJSON(t *testing.T, handler http.Handler, method, path string, body any, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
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
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestHealthEndpointAndFailureHidesInternalErrors(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)

	rec := doJSON(t, env.handler, http.MethodGet, "/health", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 /health, got %d: %s", rec.Code, rec.Body.String())
	}

	// Failing DB ping must return 503 without leaking internal error text.
	badHandler := httpapi.NewHandler(httpapi.Dependencies{
		Config:       env.cfg,
		Logger:       slog.New(slog.NewJSONHandler(io.Discard, nil)),
		JWTManager:   env.jwtManager,
		AuthService:  env.authSvc,
		HealthPinger: failingPinger{},
	})
	recFail := doJSON(t, badHandler, http.MethodGet, "/health", nil, "")
	if recFail.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on failing ping, got %d", recFail.Code)
	}
	if strings.Contains(recFail.Body.String(), "secret_internal_info") {
		t.Fatalf("503 response leaked internal DB error: %s", recFail.Body.String())
	}
}

func TestRegisterLoginValidationAndAntiEnumeration(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)
	password := "Strong-SplitPay-Pass-2026!"

	// Unknown JSON field must be rejected with 400.
	recUnknown := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "alice@example.com",
		"password": password,
		"role":     "admin",
	}, "")
	if recUnknown.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown field, got %d", recUnknown.Code)
	}

	// Body > 1 MiB must be rejected with 413.
	hugeReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(`{"email":"`+strings.Repeat("a", 1<<20+64)+`"}`))
	hugeReq.RemoteAddr = "127.0.0.1:45678"
	hugeRec := httptest.NewRecorder()
	env.handler.ServeHTTP(hugeRec, hugeReq)
	if hugeRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized body, got %d", hugeRec.Code)
	}

	// Valid registration.
	recReg := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email":    "  Alice@Example.COM ",
		"password": password,
	}, "")
	if recReg.Code != http.StatusCreated {
		t.Fatalf("expected 201 register, got %d: %s", recReg.Code, recReg.Body.String())
	}
	var regResp authSuccessResp
	if err := json.Unmarshal(recReg.Body.Bytes(), &regResp); err != nil {
		t.Fatalf("decode register resp: %v", err)
	}
	if regResp.User.Email != "alice@example.com" || regResp.Tokens.TokenType != "Bearer" || regResp.Tokens.ExpiresIn != 900 {
		t.Fatalf("unexpected register payload: %+v", regResp)
	}
	if recReg.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on auth response")
	}

	// Duplicate email (different casing) -> generic 409 registration_failed.
	recDup := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email":    "ALICE@example.com",
		"password": password,
	}, "")
	if recDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate email, got %d: %s", recDup.Code, recDup.Body.String())
	}
	var dupErr apiErrorResp
	_ = json.Unmarshal(recDup.Body.Bytes(), &dupErr)
	if dupErr.Error.Code != "registration_failed" || strings.Contains(strings.ToLower(dupErr.Error.Message), "exists") {
		t.Fatalf("duplicate registration leaked existence or wrong code: %+v", dupErr)
	}

	// Login: wrong password vs unknown email must return identical 401 code & message.
	recWrongPW := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email":    "alice@example.com",
		"password": "Wrong-Password-2026!",
	}, "")
	recUnknownEmail := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email":    "nobody@example.com",
		"password": password,
	}, "")
	if recWrongPW.Code != http.StatusUnauthorized || recUnknownEmail.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for both invalid login cases, got %d and %d", recWrongPW.Code, recUnknownEmail.Code)
	}
	var errWrongPW, errUnknownEmail apiErrorResp
	_ = json.Unmarshal(recWrongPW.Body.Bytes(), &errWrongPW)
	_ = json.Unmarshal(recUnknownEmail.Body.Bytes(), &errUnknownEmail)
	if errWrongPW.Error.Code != "invalid_credentials" ||
		errWrongPW.Error.Code != errUnknownEmail.Error.Code ||
		errWrongPW.Error.Message != errUnknownEmail.Error.Message {
		t.Fatalf("login error responses differ: wrongPW=%+v unknown=%+v", errWrongPW, errUnknownEmail)
	}

	// Valid login succeeds.
	recLogin := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email":    "ALICE@example.com",
		"password": password,
	}, "")
	if recLogin.Code != http.StatusOK {
		t.Fatalf("expected 200 login, got %d: %s", recLogin.Code, recLogin.Body.String())
	}
}

func TestProtectedMeJWTValidationAndImmediateLogoutRevocation(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)
	password := "Logout-Revocation-Password-2026!"

	recReg := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email":    "logout@example.com",
		"password": password,
	}, "")
	if recReg.Code != http.StatusCreated {
		t.Fatalf("register failed: %d %s", recReg.Code, recReg.Body.String())
	}
	var reg authSuccessResp
	_ = json.Unmarshal(recReg.Body.Bytes(), &reg)

	// Valid JWT accesses /api/v1/auth/me -> 200.
	recMe := doJSON(t, env.handler, http.MethodGet, "/api/v1/auth/me", nil, reg.Tokens.AccessToken)
	if recMe.Code != http.StatusOK {
		t.Fatalf("expected 200 /auth/me, got %d: %s", recMe.Code, recMe.Body.String())
	}
	var me meResp
	_ = json.Unmarshal(recMe.Body.Bytes(), &me)
	if me.ID != reg.User.ID || me.Email != "logout@example.com" {
		t.Fatalf("unexpected /auth/me body: %+v", me)
	}

	// Missing, malformed, and tampered JWTs -> 401.
	for _, tok := range []string{"", "not-a-jwt", reg.Tokens.AccessToken + "tampered"} {
		rec := doJSON(t, env.handler, http.MethodGet, "/api/v1/auth/me", nil, tok)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for token %q, got %d", tok, rec.Code)
		}
	}

	// Key rotation: server rotated to active k2 still accepts existing k1 JWT on /auth/me.
	rotatedJWTMgr, err := auth.NewJWTManager(env.keys, "k2", env.cfg.JWTIssuer, env.cfg.JWTAudience, env.cfg.JWTAccessTTL, env.clk)
	if err != nil {
		t.Fatalf("NewJWTManager k2: %v", err)
	}
	rotatedHandler := httpapi.NewHandler(httpapi.Dependencies{
		Config:       env.cfg,
		Logger:       slog.New(slog.NewJSONHandler(io.Discard, nil)),
		JWTManager:   rotatedJWTMgr,
		AuthService:  env.authSvc,
		HealthPinger: env.authStore,
	})
	recRotated := doJSON(t, rotatedHandler, http.MethodGet, "/api/v1/auth/me", nil, reg.Tokens.AccessToken)
	if recRotated.Code != http.StatusOK {
		t.Fatalf("expected k1 JWT to remain valid after active key rotated to k2, got %d", recRotated.Code)
	}

	// Logout -> 204 No Content.
	recLogout := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/logout", map[string]string{
		"refresh_token": reg.Tokens.RefreshToken,
	}, "")
	if recLogout.Code != http.StatusNoContent {
		t.Fatalf("expected 204 logout, got %d: %s", recLogout.Code, recLogout.Body.String())
	}

	// Immediate revocation: the SAME already-issued access JWT MUST now return 401!
	recMeAfterLogout := doJSON(t, env.handler, http.MethodGet, "/api/v1/auth/me", nil, reg.Tokens.AccessToken)
	if recMeAfterLogout.Code != http.StatusUnauthorized {
		t.Fatalf("expected already-issued access JWT to be immediately rejected after logout, got %d", recMeAfterLogout.Code)
	}

	// Refresh with logged-out token MUST return 401.
	recRefreshAfterLogout := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/refresh", map[string]string{
		"refresh_token": reg.Tokens.RefreshToken,
	}, "")
	if recRefreshAfterLogout.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 refreshing logged-out token, got %d", recRefreshAfterLogout.Code)
	}

	// Second logout is idempotent -> 204.
	recLogoutAgain := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/logout", map[string]string{
		"refresh_token": reg.Tokens.RefreshToken,
	}, "")
	if recLogoutAgain.Code != http.StatusNoContent {
		t.Fatalf("expected idempotent 204 on second logout, got %d", recLogoutAgain.Code)
	}
}

func TestExpiredJWTRejectedOnProtectedEndpoint(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)

	recReg := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email":    "expiry@example.com",
		"password": "Expiry-Test-Password-2026!",
	}, "")
	var reg authSuccessResp
	_ = json.Unmarshal(recReg.Body.Bytes(), &reg)

	// Advance fake clock past 15m access TTL.
	env.clk.Advance(16 * time.Minute)

	recMe := doJSON(t, env.handler, http.MethodGet, "/api/v1/auth/me", nil, reg.Tokens.AccessToken)
	if recMe.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired JWT, got %d", recMe.Code)
	}
}

func TestRefreshRotationReplayDetectionAndLogNonDisclosure(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)
	password := "Replay-NonDisclosure-Pass-2026!"

	recReg := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email":    "replay@example.com",
		"password": password,
	}, "")
	var reg authSuccessResp
	_ = json.Unmarshal(recReg.Body.Bytes(), &reg)
	t1 := reg.Tokens.RefreshToken

	// Rotate T1 -> T2.
	recR1 := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/refresh", map[string]string{
		"refresh_token": t1,
	}, "")
	if recR1.Code != http.StatusOK {
		t.Fatalf("expected 200 refresh T1->T2, got %d: %s", recR1.Code, recR1.Body.String())
	}
	var r1 refreshSuccessResp
	_ = json.Unmarshal(recR1.Body.Bytes(), &r1)
	t2 := r1.Tokens.RefreshToken
	jwt2 := r1.Tokens.AccessToken

	// Verify T2 access JWT works before replay.
	if rec := doJSON(t, env.handler, http.MethodGet, "/api/v1/auth/me", nil, jwt2); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 /auth/me with jwt2, got %d", rec.Code)
	}

	// Replay T1 (models both stolen-token replay and lost-response retry) -> 401 and revokes family!
	recReplay := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/refresh", map[string]string{
		"refresh_token": t1,
	}, "")
	if recReplay.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on T1 replay, got %d", recReplay.Code)
	}

	// Both T2 AND jwt2 (same sid) must now immediately fail with 401.
	if rec := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/refresh", map[string]string{"refresh_token": t2}, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected T2 to fail with 401 after family revocation, got %d", rec.Code)
	}
	if rec := doJSON(t, env.handler, http.MethodGet, "/api/v1/auth/me", nil, jwt2); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected jwt2 to fail with 401 after family revocation, got %d", rec.Code)
	}

	// Non-disclosure check: logs and error bodies must never contain password, JWTs, or refresh tokens.
	logs := env.logBuf.String()
	if !strings.Contains(logs, "refresh_token_reuse_detected") {
		t.Fatalf("expected structured replay warning in logs, got: %s", logs)
	}
	secrets := []string{password, t1, t2, reg.Tokens.AccessToken, jwt2}
	for _, secret := range secrets {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret %q leaked into server logs", secret)
		}
		if strings.Contains(recReplay.Body.String(), secret) {
			t.Fatalf("secret %q leaked into HTTP error response", secret)
		}
	}
}

func TestConcurrentHTTPRefreshRace(t *testing.T) {
	env := setupHTTPIntegrationEnv(t)

	recReg := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email":    "concurrent@example.com",
		"password": "Concurrent-HTTP-Password-2026!",
	}, "")
	var reg authSuccessResp
	_ = json.Unmarshal(recReg.Body.Bytes(), &reg)
	t1 := reg.Tokens.RefreshToken

	const workers = 6
	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount atomic.Int32
	var unauthCount atomic.Int32
	var otherCount atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rec := doJSON(t, env.handler, http.MethodPost, "/api/v1/auth/refresh", map[string]string{
				"refresh_token": t1,
			}, "")
			switch rec.Code {
			case http.StatusOK:
				okCount.Add(1)
			case http.StatusUnauthorized:
				unauthCount.Add(1)
			default:
				otherCount.Add(1)
				t.Errorf("unexpected status %d: %s", rec.Code, rec.Body.String())
			}
		}()
	}

	close(start)
	wg.Wait()

	if otherCount.Load() != 0 {
		t.Fatalf("expected zero 5xx/unexpected responses, got %d", otherCount.Load())
	}
	if okCount.Load() != 1 || unauthCount.Load() != workers-1 {
		t.Fatalf("expected 1x200 and %dx401, got %dx200 and %dx401", workers-1, okCount.Load(), unauthCount.Load())
	}
}
