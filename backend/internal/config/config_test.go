package config

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func validTestEnv() map[string]string {
	k1 := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	k2 := base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210"))
	return map[string]string{
		"APP_ENV":                "local",
		"PORT":                   "8080",
		"DATABASE_URL":           "postgres://localhost:5432/splitpay_dev?sslmode=disable",
		"JWT_SIGNING_KEYS":       "k1:" + k1 + ",k2:" + k2,
		"JWT_ACTIVE_KID":         "k2",
		"JWT_ISSUER":             "splitpay-api",
		"JWT_AUDIENCE":           "splitpay-mobile",
		"JWT_ACCESS_TTL":         "15m",
		"REFRESH_TOKEN_TTL":      "336h",
		"APP_TIMEZONE":           "America/Chicago",
		"CORS_ALLOWED_ORIGINS":   "http://localhost:8081",
		"TRUSTED_PROXY_CIDRS":    "127.0.0.1/32,10.0.0.0/8",
		"RATE_LIMIT_MAX_ENTRIES": "5000",
	}
}

func mapGetenv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadValidConfig(t *testing.T) {
	cfg, err := Load(mapGetenv(validTestEnv()))
	if err != nil {
		t.Fatalf("expected valid config, got error: %v", err)
	}
	if cfg.Port != 8080 {
		t.Fatalf("expected port 8080, got %d", cfg.Port)
	}
	if cfg.JWTActiveKID != "k2" || len(cfg.JWTSigningKeys) != 2 {
		t.Fatalf("expected 2 signing keys with active kid k2, got %d (%q)", len(cfg.JWTSigningKeys), cfg.JWTActiveKID)
	}
	if cfg.JWTAccessTTL != 15*time.Minute || cfg.RefreshTokenTTL != 336*time.Hour {
		t.Fatalf("unexpected TTLs: access=%s refresh=%s", cfg.JWTAccessTTL, cfg.RefreshTokenTTL)
	}
	if len(cfg.TrustedProxyCIDRs) != 2 {
		t.Fatalf("expected 2 trusted proxy CIDRs, got %d", len(cfg.TrustedProxyCIDRs))
	}
	if cfg.RateLimitMaxEntries != 5000 {
		t.Fatalf("expected RateLimitMaxEntries 5000, got %d", cfg.RateLimitMaxEntries)
	}
}

func TestLoadRejectsWeakAndInvalidConfig(t *testing.T) {
	shortSecret := base64.StdEncoding.EncodeToString([]byte("too-short-secret"))

	tests := []struct {
		name   string
		mutate func(m map[string]string)
	}{
		{
			name:   "missing database url",
			mutate: func(m map[string]string) { delete(m, "DATABASE_URL") },
		},
		{
			name:   "missing signing keys",
			mutate: func(m map[string]string) { delete(m, "JWT_SIGNING_KEYS") },
		},
		{
			name: "short signing key rejected without leaking secret",
			mutate: func(m map[string]string) {
				m["JWT_SIGNING_KEYS"] = "k1:" + shortSecret
				m["JWT_ACTIVE_KID"] = "k1"
			},
		},
		{
			name: "unknown active kid",
			mutate: func(m map[string]string) {
				m["JWT_ACTIVE_KID"] = "k99"
			},
		},
		{
			name: "duplicate kid",
			mutate: func(m map[string]string) {
				k := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
				m["JWT_SIGNING_KEYS"] = "k1:" + k + ",k1:" + k
				m["JWT_ACTIVE_KID"] = "k1"
			},
		},
		{
			name: "invalid trusted proxy cidr",
			mutate: func(m map[string]string) {
				m["TRUSTED_PROXY_CIDRS"] = "not-a-cidr"
			},
		},
		{
			name: "wildcard cors forbidden in production",
			mutate: func(m map[string]string) {
				m["APP_ENV"] = "production"
				m["CORS_ALLOWED_ORIGINS"] = "*"
			},
		},
		{
			name: "refresh ttl must exceed access ttl",
			mutate: func(m map[string]string) {
				m["JWT_ACCESS_TTL"] = "15m"
				m["REFRESH_TOKEN_TTL"] = "10m"
			},
		},
		{
			name: "invalid rate limit max entries",
			mutate: func(m map[string]string) {
				m["RATE_LIMIT_MAX_ENTRIES"] = "0"
			},
		},
		{
			name: "invalid app env",
			mutate: func(m map[string]string) {
				m["APP_ENV"] = "dev"
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := validTestEnv()
			tc.mutate(env)
			_, err := Load(mapGetenv(env))
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if strings.Contains(err.Error(), shortSecret) {
				t.Fatalf("error message leaked secret value: %v", err)
			}
		})
	}
}
