package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	EnvLocal      = "local"
	EnvStaging    = "staging"
	EnvProduction = "production"

	MinSigningKeyBytes = 32
	MinAccessTTL       = 1 * time.Second
	MaxAccessTTL       = 1 * time.Hour
)

// Config holds all validated runtime settings for the SplitPay API server.
type Config struct {
	AppEnv              string
	Port                int
	LogLevel            slog.Level
	DatabaseURL         string
	JWTSigningKeys      map[string][]byte
	JWTActiveKID        string
	JWTIssuer           string
	JWTAudience         string
	JWTAccessTTL        time.Duration
	RefreshTokenTTL     time.Duration
	AppTimezone         string
	AppLocation         *time.Location
	CORSAllowedOrigins  []string
	TrustedProxyCIDRs   []netip.Prefix
	RateLimitMaxEntries int
}

// IsLocal reports whether the server is running in the local development environment.
func (c Config) IsLocal() bool {
	return c.AppEnv == EnvLocal
}

// LoadFromEnv loads and validates configuration from process environment variables.
func LoadFromEnv() (Config, error) {
	return Load(os.Getenv)
}

// Load parses and validates configuration using the supplied getenv lookup function.
func Load(getenv func(string) string) (Config, error) {
	var cfg Config

	cfg.AppEnv = strings.ToLower(strings.TrimSpace(getenv("APP_ENV")))
	if cfg.AppEnv == "" {
		cfg.AppEnv = EnvLocal
	}
	switch cfg.AppEnv {
	case EnvLocal, EnvStaging, EnvProduction:
	default:
		return Config{}, fmt.Errorf("APP_ENV must be one of local, staging, production; got %q", cfg.AppEnv)
	}

	portRaw := strings.TrimSpace(getenv("PORT"))
	if portRaw == "" {
		cfg.Port = 8080
	} else {
		p, err := strconv.Atoi(portRaw)
		if err != nil || p < 1 || p > 65535 {
			return Config{}, fmt.Errorf("PORT must be an integer between 1 and 65535; got %q", portRaw)
		}
		cfg.Port = p
	}

	logLevel, err := parseLogLevel(getenv("LOG_LEVEL"))
	if err != nil {
		return Config{}, err
	}
	cfg.LogLevel = logLevel

	cfg.DatabaseURL = strings.TrimSpace(getenv("DATABASE_URL"))
	if err := validatePostgresURL("DATABASE_URL", cfg.DatabaseURL); err != nil {
		return Config{}, err
	}

	keys, err := parseSigningKeys(getenv("JWT_SIGNING_KEYS"))
	if err != nil {
		return Config{}, err
	}
	cfg.JWTSigningKeys = keys

	cfg.JWTActiveKID = strings.TrimSpace(getenv("JWT_ACTIVE_KID"))
	if cfg.JWTActiveKID == "" {
		return Config{}, errors.New("JWT_ACTIVE_KID is required")
	}
	if _, ok := cfg.JWTSigningKeys[cfg.JWTActiveKID]; !ok {
		return Config{}, fmt.Errorf("JWT_ACTIVE_KID %q not found in JWT_SIGNING_KEYS", cfg.JWTActiveKID)
	}

	cfg.JWTIssuer = strings.TrimSpace(getenv("JWT_ISSUER"))
	if cfg.JWTIssuer == "" {
		cfg.JWTIssuer = "splitpay-api"
	}

	cfg.JWTAudience = strings.TrimSpace(getenv("JWT_AUDIENCE"))
	if cfg.JWTAudience == "" {
		cfg.JWTAudience = "splitpay-mobile"
	}

	accessTTL, err := parseDurationDefault(getenv("JWT_ACCESS_TTL"), 15*time.Minute, "JWT_ACCESS_TTL")
	if err != nil {
		return Config{}, err
	}
	if accessTTL < MinAccessTTL || accessTTL > MaxAccessTTL {
		return Config{}, fmt.Errorf("JWT_ACCESS_TTL must be between %s and %s", MinAccessTTL, MaxAccessTTL)
	}
	cfg.JWTAccessTTL = accessTTL

	refreshTTL, err := parseDurationDefault(getenv("REFRESH_TOKEN_TTL"), 336*time.Hour, "REFRESH_TOKEN_TTL")
	if err != nil {
		return Config{}, err
	}
	if refreshTTL <= cfg.JWTAccessTTL {
		return Config{}, errors.New("REFRESH_TOKEN_TTL must be greater than JWT_ACCESS_TTL")
	}
	cfg.RefreshTokenTTL = refreshTTL

	tzName := strings.TrimSpace(getenv("APP_TIMEZONE"))
	if tzName == "" {
		tzName = "America/Chicago"
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		return Config{}, fmt.Errorf("APP_TIMEZONE %q is invalid: %w", tzName, err)
	}
	cfg.AppTimezone = tzName
	cfg.AppLocation = loc

	origins, err := parseCORSOrigins(getenv("CORS_ALLOWED_ORIGINS"), cfg.AppEnv)
	if err != nil {
		return Config{}, err
	}
	cfg.CORSAllowedOrigins = origins

	cidrs, err := parseTrustedProxyCIDRs(getenv("TRUSTED_PROXY_CIDRS"))
	if err != nil {
		return Config{}, err
	}
	cfg.TrustedProxyCIDRs = cidrs

	maxEntriesRaw := strings.TrimSpace(getenv("RATE_LIMIT_MAX_ENTRIES"))
	if maxEntriesRaw == "" {
		cfg.RateLimitMaxEntries = 10000
	} else {
		n, err := strconv.Atoi(maxEntriesRaw)
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("RATE_LIMIT_MAX_ENTRIES must be a positive integer; got %q", maxEntriesRaw)
		}
		cfg.RateLimitMaxEntries = n
	}

	return cfg, nil
}

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("LOG_LEVEL must be debug, info, warn, or error; got %q", raw)
	}
}

func validatePostgresURL(name, raw string) error {
	if raw == "" {
		return fmt.Errorf("%s is required", name)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s is not a valid URL", name)
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return fmt.Errorf("%s must use postgres:// or postgresql:// scheme", name)
	}
	if u.Host == "" {
		return fmt.Errorf("%s must include a host", name)
	}
	dbName := strings.TrimPrefix(u.Path, "/")
	if dbName == "" {
		return fmt.Errorf("%s must include a database name", name)
	}
	return nil
}

// parseSigningKeys parses comma-separated "kid:base64_secret" entries without
// ever echoing secret values in error messages.
func parseSigningKeys(raw string) (map[string][]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("JWT_SIGNING_KEYS is required")
	}

	keys := make(map[string][]byte)
	entries := strings.Split(raw, ",")
	for i, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return nil, fmt.Errorf("JWT_SIGNING_KEYS entry %d is empty", i)
		}
		kid, b64Secret, ok := strings.Cut(entry, ":")
		if !ok {
			return nil, fmt.Errorf("JWT_SIGNING_KEYS entry %d must use kid:base64_secret format", i)
		}
		kid = strings.TrimSpace(kid)
		b64Secret = strings.TrimSpace(b64Secret)
		if kid == "" {
			return nil, fmt.Errorf("JWT_SIGNING_KEYS entry %d has empty kid", i)
		}
		if _, exists := keys[kid]; exists {
			return nil, fmt.Errorf("JWT_SIGNING_KEYS contains duplicate kid %q", kid)
		}

		decoded, err := decodeBase64Secret(b64Secret)
		if err != nil {
			return nil, fmt.Errorf("JWT_SIGNING_KEYS key %q is not valid base64", kid)
		}
		if len(decoded) < MinSigningKeyBytes {
			return nil, fmt.Errorf("JWT_SIGNING_KEYS key %q must decode to at least %d bytes", kid, MinSigningKeyBytes)
		}
		keys[kid] = decoded
	}

	return keys, nil
}

func decodeBase64Secret(s string) ([]byte, error) {
	if s == "" {
		return nil, errors.New("empty secret")
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

func parseDurationDefault(raw string, def time.Duration, name string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s must be a valid positive Go duration; got %q", name, raw)
	}
	return d, nil
}

func parseCORSOrigins(raw, appEnv string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	origins := make([]string, 0, len(parts))
	for _, part := range parts {
		origin := strings.TrimSpace(part)
		if origin == "" {
			continue
		}
		if origin == "*" && appEnv != EnvLocal {
			return nil, errors.New("CORS_ALLOWED_ORIGINS cannot contain wildcard '*' when APP_ENV != local")
		}
		if origin != "*" {
			u, err := url.Parse(origin)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return nil, fmt.Errorf("CORS_ALLOWED_ORIGINS contains invalid origin %q", origin)
			}
		}
		origins = append(origins, origin)
	}
	return origins, nil
}

// ParseTrustedProxyCIDRs parses comma-separated IP addresses or CIDRs.
func ParseTrustedProxyCIDRs(raw string) ([]netip.Prefix, error) {
	return parseTrustedProxyCIDRs(raw)
}

func parseTrustedProxyCIDRs(raw string) ([]netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	prefixes := make([]netip.Prefix, 0, len(parts))
	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			prefix, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("TRUSTED_PROXY_CIDRS contains invalid CIDR %q", item)
			}
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXY_CIDRS contains invalid IP %q", item)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}
