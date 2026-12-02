package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"splitpay/backend/internal/auth"
	"splitpay/backend/internal/clock"
	"splitpay/backend/internal/config"
	"splitpay/backend/internal/httpapi"
	"splitpay/backend/internal/service"
	"splitpay/backend/internal/store/postgres"
)

const shutdownTimeout = 10 * time.Second

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "fatal: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger := newLogger(cfg)
	slog.SetDefault(logger)

	rootCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	db, err := postgres.Open(rootCtx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			logger.Error("failed closing database pool", slog.String("error", closeErr.Error()))
		}
	}()

	clk := clock.RealClock{}

	hasher, err := auth.NewPasswordHasher(auth.DefaultArgon2Params())
	if err != nil {
		return fmt.Errorf("init password hasher: %w", err)
	}

	jwtManager, err := auth.NewJWTManager(
		cfg.JWTSigningKeys,
		cfg.JWTActiveKID,
		cfg.JWTIssuer,
		cfg.JWTAudience,
		cfg.JWTAccessTTL,
		clk,
	)
	if err != nil {
		return fmt.Errorf("init jwt manager: %w", err)
	}

	authStore := postgres.NewAuthStore(db)
	authService := service.NewAuthService(authStore, hasher, jwtManager, clk, cfg.RefreshTokenTTL, logger)
	bnplStore := postgres.NewBNPLStore(db)
	purchaseService := service.NewPurchaseService(bnplStore, clk, cfg.AppLocation, logger)
	limiters := httpapi.NewDefaultRateLimiters(rootCtx, cfg.RateLimitMaxEntries, clk)

	handler := httpapi.NewHandler(httpapi.Dependencies{
		Config:          cfg,
		Logger:          logger,
		JWTManager:      jwtManager,
		AuthService:     authService,
		PurchaseService: purchaseService,
		HealthPinger:    authStore,
		RateLimiters:    limiters,
	})
	srv := httpapi.NewHTTPServer(cfg, handler)

	errCh := make(chan error, 1)
	go func() {
		logger.Info(
			"starting splitpay api server",
			slog.String("env", cfg.AppEnv),
			slog.Int("port", cfg.Port),
			slog.String("active_kid", cfg.JWTActiveKID),
			slog.String("timezone", cfg.AppTimezone),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("http server error: %w", err)
		}
		return nil
	case <-rootCtx.Done():
		logger.Info("shutdown signal received; draining connections")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown failed: %w", err)
		}
		logger.Info("splitpay api server stopped cleanly")
		return nil
	}
}

func newLogger(cfg config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.IsLocal() {
		return slog.New(slog.NewTextHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, opts))
}
