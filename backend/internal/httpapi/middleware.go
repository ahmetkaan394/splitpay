package httpapi

import (
	"context"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"splitpay/backend/internal/auth"
	"splitpay/backend/internal/config"
	"splitpay/backend/internal/domain"
	"splitpay/backend/internal/ratelimit"
)

type contextKey int

const (
	requestIDContextKey contextKey = iota + 1
	principalContextKey
)

// RequestIDFromContext returns the server-generated request ID for the current request.
func RequestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDContextKey).(string); ok {
		return v
	}
	return ""
}

// PrincipalFromContext returns the verified SessionPrincipal attached by RequireAuth.
func PrincipalFromContext(ctx context.Context) (domain.SessionPrincipal, bool) {
	p, ok := ctx.Value(principalContextKey).(domain.SessionPrincipal)
	return p, ok
}

// SessionVerifier validates that a session is active in PostgreSQL.
type SessionVerifier interface {
	VerifyActiveSession(ctx context.Context, sessionID, userID uuid.UUID) error
}

// RequestIDMiddleware generates a fresh UUIDv4 request ID per request and sets
// the X-Request-Id response header.
func RequestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := uuid.NewString()
		w.Header().Set("X-Request-Id", reqID)
		ctx := context.WithValue(r.Context(), requestIDContextKey, reqID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RecovererMiddleware catches panics and returns a structured 500 JSON error
// without leaking stack traces or sensitive payloads to clients.
func RecovererMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.ErrorContext(
						r.Context(),
						"http handler panic recovered",
						slog.String("request_id", RequestIDFromContext(r.Context())),
						slog.String("method", r.Method),
						slog.String("path", r.URL.Path),
					)
					writeError(w, r, http.StatusInternalServerError, "internal_error", "An unexpected error occurred")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// SecurityHeadersMiddleware attaches baseline security headers.
func SecurityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/v1/auth/") {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Pragma", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}

// HTTPSPolicyMiddleware enforces HTTPS in non-local environments.
//
// Direct TLS (r.TLS != nil) is always trusted. X-Forwarded-Proto: https is
// honored ONLY when the direct TCP remote peer matches TRUSTED_PROXY_CIDRS.
// Spoofed headers from untrusted peers are ignored.
func HTTPSPolicyMiddleware(appEnv string, trustedProxies []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if appEnv == config.EnvLocal {
				next.ServeHTTP(w, r)
				return
			}

			isHTTPS := r.TLS != nil
			if !isHTTPS && isTrustedProxy(r.RemoteAddr, trustedProxies) {
				proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
				// Take the right-most value if comma-separated proxies appended headers.
				if idx := strings.LastIndex(proto, ","); idx != -1 {
					proto = strings.TrimSpace(proto[idx+1:])
				}
				if strings.EqualFold(proto, "https") {
					isHTTPS = true
				}
			}

			if !isHTTPS {
				writeError(w, r, http.StatusForbidden, "https_required", "HTTPS is required")
				return
			}

			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			next.ServeHTTP(w, r)
		})
	}
}

// CORSMiddleware validates the Origin header against allowedOrigins and handles
// CORS preflight requests.
func CORSMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
	allowAll := false
	allowedSet := make(map[string]struct{}, len(allowedOrigins))
	for _, o := range allowedOrigins {
		if o == "*" {
			allowAll = true
			continue
		}
		allowedSet[o] = struct{}{}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin != "" {
				_, exactMatch := allowedSet[origin]
				if allowAll || exactMatch {
					if allowAll {
						w.Header().Set("Access-Control-Allow-Origin", "*")
					} else {
						w.Header().Set("Access-Control-Allow-Origin", origin)
						w.Header().Add("Vary", "Origin")
					}
					w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
					w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key")
					w.Header().Set("Access-Control-Max-Age", "600")
				}
			}

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

// AccessLoggerMiddleware emits structured logs for every request without ever
// logging query strings, headers, request bodies, passwords, or tokens.
func AccessLoggerMiddleware(logger *slog.Logger, trustedProxies []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)

			logger.InfoContext(
				r.Context(),
				"http request completed",
				slog.String("request_id", RequestIDFromContext(r.Context())),
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", rec.status),
				slog.Int64("duration_ms", time.Since(start).Milliseconds()),
				slog.String("client_ip", ExtractClientIP(r, trustedProxies)),
			)
		})
	}
}

// RateLimitByIPMiddleware applies a bounded token-bucket rate limiter keyed by
// the trusted client IP.
func RateLimitByIPMiddleware(limiter *ratelimit.BoundedLimiter, trustedProxies []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limiter == nil {
				next.ServeHTTP(w, r)
				return
			}
			ip := ExtractClientIP(r, trustedProxies)
			allowed, retryAfter := limiter.Allow(ip)
			if !allowed {
				writeRateLimited(w, r, retryAfter)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeRateLimited(w http.ResponseWriter, r *http.Request, retryAfter time.Duration) {
	secs := int(math.Ceil(retryAfter.Seconds()))
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeError(w, r, http.StatusTooManyRequests, "rate_limited", "Too many requests; please try again later")
}

// RequireAuth verifies the Authorization Bearer JWT (HS256, kid, claims) AND
// checks PostgreSQL auth_sessions to guarantee immediate post-logout and
// post-replay revocation.
func RequireAuth(jwtManager *auth.JWTManager, verifier SessionVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawToken, ok := extractBearerToken(r.Header.Get("Authorization"))
			if !ok {
				writeError(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required")
				return
			}

			verified, err := jwtManager.VerifyAccessToken(rawToken)
			if err != nil {
				writeError(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required")
				return
			}

			if err := verifier.VerifyActiveSession(r.Context(), verified.SessionID, verified.UserID); err != nil {
				writeError(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required")
				return
			}

			principal := domain.SessionPrincipal{
				UserID:    verified.UserID,
				SessionID: verified.SessionID,
			}
			ctx := context.WithValue(r.Context(), principalContextKey, principal)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func extractBearerToken(header string) (string, bool) {
	header = strings.TrimSpace(header)
	if header == "" {
		return "", false
	}
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", false
	}
	return token, true
}

// ExtractClientIP determines the client IP address. X-Forwarded-For is honored
// ONLY when r.RemoteAddr belongs to trustedProxies; otherwise r.RemoteAddr is
// used directly so clients cannot spoof rate-limit buckets.
func ExtractClientIP(r *http.Request, trustedProxies []netip.Prefix) string {
	remoteIP, ok := parseRemoteAddrIP(r.RemoteAddr)
	if !ok {
		return "unknown"
	}
	if !ipInPrefixes(remoteIP, trustedProxies) {
		return remoteIP.String()
	}

	xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
	if xff == "" {
		return remoteIP.String()
	}

	parts := strings.Split(xff, ",")
	// Walk right-to-left skipping trusted proxy hops to find the closest
	// untrusted client IP appended by our trusted edge proxy.
	for i := len(parts) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(parts[i])
		addr, err := netip.ParseAddr(candidate)
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		if !ipInPrefixes(addr, trustedProxies) {
			return addr.String()
		}
	}
	return remoteIP.String()
}

func isTrustedProxy(remoteAddr string, trustedProxies []netip.Prefix) bool {
	if len(trustedProxies) == 0 {
		return false
	}
	remoteIP, ok := parseRemoteAddrIP(remoteAddr)
	if !ok {
		return false
	}
	return ipInPrefixes(remoteIP, trustedProxies)
}

func parseRemoteAddrIP(remoteAddr string) (netip.Addr, bool) {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return netip.Addr{}, false
	}
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func ipInPrefixes(ip netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}
