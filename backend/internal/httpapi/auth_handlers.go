package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"splitpay/backend/internal/domain"
	"splitpay/backend/internal/ratelimit"
	"splitpay/backend/internal/service"
)

type healthPinger interface {
	Ping(ctx context.Context) error
}

type authHandlers struct {
	authService       *service.AuthService
	pinger            healthPinger
	loginEmailLimiter *ratelimit.BoundedLimiter
	logger            *slog.Logger
}

type userResponse struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	CreatedAt string `json:"created_at"`
}

type tokensResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

type authResponse struct {
	User   userResponse   `json:"user"`
	Tokens tokensResponse `json:"tokens"`
}

type refreshResponse struct {
	Tokens tokensResponse `json:"tokens"`
}

type registerRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type refreshTokenRequest struct {
	RefreshToken string `json:"refresh_token"`
}

func toUserResponse(u domain.User) userResponse {
	return userResponse{
		ID:        u.ID.String(),
		Email:     u.Email,
		CreatedAt: u.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func toTokensResponse(tp domain.TokenPair) tokensResponse {
	return tokensResponse{
		AccessToken:  tp.AccessToken,
		TokenType:    tp.TokenType,
		ExpiresIn:    tp.ExpiresIn,
		RefreshToken: tp.RefreshToken,
	}
}

func (h *authHandlers) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	if err := h.pinger.Ping(ctx); err != nil {
		h.logger.ErrorContext(
			r.Context(),
			"health check database ping failed",
			slog.String("request_id", RequestIDFromContext(r.Context())),
			slog.String("error", err.Error()),
		)
		writeError(w, r, http.StatusServiceUnavailable, "service_unavailable", "Service unavailable")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *authHandlers) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		writeDecodeError(w, r, err)
		return
	}

	res, err := h.authService.Register(r.Context(), req.Email, req.Password, r.UserAgent())
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrInvalidInput):
			writeError(w, r, http.StatusBadRequest, "validation_error", validationMessage(err))
		case errors.Is(err, domain.ErrEmailAlreadyExists):
			writeError(w, r, http.StatusConflict, "registration_failed", "Unable to complete registration with the provided details")
		default:
			h.logger.ErrorContext(
				r.Context(),
				"register failed",
				slog.String("request_id", RequestIDFromContext(r.Context())),
				slog.String("error", err.Error()),
			)
			writeError(w, r, http.StatusInternalServerError, "internal_error", "An unexpected error occurred")
		}
		return
	}

	writeJSON(w, http.StatusCreated, authResponse{
		User:   toUserResponse(res.User),
		Tokens: toTokensResponse(res.Tokens),
	})
}

func (h *authHandlers) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		writeDecodeError(w, r, err)
		return
	}

	normalizedEmail := domain.NormalizeEmail(req.Email)
	if h.loginEmailLimiter != nil && normalizedEmail != "" {
		if allowed, retryAfter := h.loginEmailLimiter.Allow(normalizedEmail); !allowed {
			writeRateLimited(w, r, retryAfter)
			return
		}
	}

	res, err := h.authService.Login(r.Context(), req.Email, req.Password, r.UserAgent())
	if err != nil {
		if errors.Is(err, domain.ErrInvalidCredentials) {
			writeError(w, r, http.StatusUnauthorized, "invalid_credentials", "Invalid email or password")
			return
		}
		h.logger.ErrorContext(
			r.Context(),
			"login failed",
			slog.String("request_id", RequestIDFromContext(r.Context())),
			slog.String("error", err.Error()),
		)
		writeError(w, r, http.StatusInternalServerError, "internal_error", "An unexpected error occurred")
		return
	}

	writeJSON(w, http.StatusOK, authResponse{
		User:   toUserResponse(res.User),
		Tokens: toTokensResponse(res.Tokens),
	})
}

func (h *authHandlers) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req refreshTokenRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		writeDecodeError(w, r, err)
		return
	}

	tokens, err := h.authService.Refresh(r.Context(), req.RefreshToken)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidRefreshToken) {
			writeError(w, r, http.StatusUnauthorized, "invalid_refresh_token", "Invalid or expired refresh token")
			return
		}
		h.logger.ErrorContext(
			r.Context(),
			"refresh failed",
			slog.String("request_id", RequestIDFromContext(r.Context())),
			slog.String("error", err.Error()),
		)
		writeError(w, r, http.StatusInternalServerError, "internal_error", "An unexpected error occurred")
		return
	}

	writeJSON(w, http.StatusOK, refreshResponse{
		Tokens: toTokensResponse(tokens),
	})
}

func (h *authHandlers) handleLogout(w http.ResponseWriter, r *http.Request) {
	var req refreshTokenRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		writeDecodeError(w, r, err)
		return
	}

	if err := h.authService.Logout(r.Context(), req.RefreshToken); err != nil {
		h.logger.ErrorContext(
			r.Context(),
			"logout failed",
			slog.String("request_id", RequestIDFromContext(r.Context())),
			slog.String("error", err.Error()),
		)
		writeError(w, r, http.StatusInternalServerError, "internal_error", "An unexpected error occurred")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *authHandlers) handleMe(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return
	}

	user, err := h.authService.GetMe(r.Context(), principal.UserID)
	if err != nil {
		if errors.Is(err, domain.ErrUnauthorized) {
			writeError(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required")
			return
		}
		h.logger.ErrorContext(
			r.Context(),
			"get me failed",
			slog.String("request_id", RequestIDFromContext(r.Context())),
			slog.String("error", err.Error()),
		)
		writeError(w, r, http.StatusInternalServerError, "internal_error", "An unexpected error occurred")
		return
	}

	writeJSON(w, http.StatusOK, toUserResponse(user))
}

func validationMessage(err error) string {
	msg := err.Error()
	prefix := domain.ErrInvalidInput.Error() + ": "
	if strings.HasPrefix(msg, prefix) {
		return strings.TrimPrefix(msg, prefix)
	}
	return "Invalid input"
}
