package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"golang.org/x/time/rate"

	"splitpay/backend/internal/auth"
	"splitpay/backend/internal/clock"
	"splitpay/backend/internal/config"
	"splitpay/backend/internal/ratelimit"
	"splitpay/backend/internal/service"
)

const (
	DefaultReadHeaderTimeout = 5 * time.Second
	DefaultReadTimeout       = 10 * time.Second
	DefaultWriteTimeout      = 15 * time.Second
	DefaultIdleTimeout       = 60 * time.Second
	DefaultMaxHeaderBytes    = 1 << 20 // 1 MiB
)

// RateLimiters holds the bounded rate limiters protecting auth endpoints.
type RateLimiters struct {
	RegisterIP *ratelimit.BoundedLimiter
	LoginIP    *ratelimit.BoundedLimiter
	LoginEmail *ratelimit.BoundedLimiter
	RefreshIP  *ratelimit.BoundedLimiter
}

// NewDefaultRateLimiters constructs production-oriented bounded limiters and
// starts their shutdown-aware stale-entry cleanup goroutines.
func NewDefaultRateLimiters(ctx context.Context, maxEntries int, clk clock.Clock) *RateLimiters {
	limiters := &RateLimiters{
		RegisterIP: ratelimit.NewBoundedLimiter(rate.Every(12*time.Second), 10, maxEntries, 15*time.Minute, clk),
		LoginIP:    ratelimit.NewBoundedLimiter(rate.Every(6*time.Second), 15, maxEntries, 15*time.Minute, clk),
		LoginEmail: ratelimit.NewBoundedLimiter(rate.Every(12*time.Second), 10, maxEntries, 15*time.Minute, clk),
		RefreshIP:  ratelimit.NewBoundedLimiter(rate.Every(3*time.Second), 30, maxEntries, 15*time.Minute, clk),
	}
	limiters.StartCleanup(ctx, 2*time.Minute)
	return limiters
}

// StartCleanup starts background stale-entry sweep goroutines tied to ctx.
func (rl *RateLimiters) StartCleanup(ctx context.Context, interval time.Duration) {
	if rl == nil {
		return
	}
	for _, lim := range []*ratelimit.BoundedLimiter{rl.RegisterIP, rl.LoginIP, rl.LoginEmail, rl.RefreshIP} {
		if lim != nil {
			lim.StartCleanup(ctx, interval)
		}
	}
}

// Dependencies collects the collaborators needed to construct the HTTP handler.
type Dependencies struct {
	Config       config.Config
	Logger       *slog.Logger
	JWTManager   *auth.JWTManager
	AuthService  *service.AuthService
	HealthPinger healthPinger
	RateLimiters *RateLimiters
}

// NewHandler wires all Phase 1 routes and security middleware.
func NewHandler(deps Dependencies) http.Handler {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}

	var registerIPLim, loginIPLim, loginEmailLim, refreshIPLim *ratelimit.BoundedLimiter
	if deps.RateLimiters != nil {
		registerIPLim = deps.RateLimiters.RegisterIP
		loginIPLim = deps.RateLimiters.LoginIP
		loginEmailLim = deps.RateLimiters.LoginEmail
		refreshIPLim = deps.RateLimiters.RefreshIP
	}

	h := &authHandlers{
		authService:       deps.AuthService,
		pinger:            deps.HealthPinger,
		loginEmailLimiter: loginEmailLim,
		logger:            logger,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", h.handleHealth)
	mux.Handle("POST /api/v1/auth/register", RateLimitByIPMiddleware(registerIPLim, deps.Config.TrustedProxyCIDRs)(http.HandlerFunc(h.handleRegister)))
	mux.Handle("POST /api/v1/auth/login", RateLimitByIPMiddleware(loginIPLim, deps.Config.TrustedProxyCIDRs)(http.HandlerFunc(h.handleLogin)))
	mux.Handle("POST /api/v1/auth/refresh", RateLimitByIPMiddleware(refreshIPLim, deps.Config.TrustedProxyCIDRs)(http.HandlerFunc(h.handleRefresh)))
	mux.HandleFunc("POST /api/v1/auth/logout", h.handleLogout)
	mux.Handle("GET /api/v1/auth/me", RequireAuth(deps.JWTManager, deps.AuthService)(http.HandlerFunc(h.handleMe)))

	// Outer-to-inner middleware order:
	// RequestID -> Recoverer -> AccessLogger -> SecurityHeaders -> HTTPSPolicy -> CORS -> mux
	var handler http.Handler = mux
	handler = CORSMiddleware(deps.Config.CORSAllowedOrigins)(handler)
	handler = HTTPSPolicyMiddleware(deps.Config.AppEnv, deps.Config.TrustedProxyCIDRs)(handler)
	handler = SecurityHeadersMiddleware(handler)
	handler = AccessLoggerMiddleware(logger, deps.Config.TrustedProxyCIDRs)(handler)
	handler = RecovererMiddleware(logger)(handler)
	handler = RequestIDMiddleware(handler)
	return handler
}

// NewHTTPServer constructs an http.Server with explicit production timeouts.
func NewHTTPServer(cfg config.Config, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           handler,
		ReadHeaderTimeout: DefaultReadHeaderTimeout,
		ReadTimeout:       DefaultReadTimeout,
		WriteTimeout:      DefaultWriteTimeout,
		IdleTimeout:       DefaultIdleTimeout,
		MaxHeaderBytes:    DefaultMaxHeaderBytes,
	}
}
