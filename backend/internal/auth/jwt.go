package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"splitpay/backend/internal/clock"
	"splitpay/backend/internal/config"
)

// AccessClaims defines the mandatory JWT payload for SplitPay access tokens.
type AccessClaims struct {
	SessionID string `json:"sid"`
	jwt.RegisteredClaims
}

// VerifiedAccessToken holds strictly validated claims extracted from an access JWT.
type VerifiedAccessToken struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
	TokenID   uuid.UUID
	KeyID     string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// JWTManager issues and verifies HS256 session-bound access tokens with kid key rotation.
type JWTManager struct {
	keys      map[string][]byte
	activeKID string
	issuer    string
	audience  string
	accessTTL time.Duration
	clk       clock.Clock
}

// NewJWTManager validates the signing key ring and creates a JWTManager.
func NewJWTManager(keys map[string][]byte, activeKID, issuer, audience string, accessTTL time.Duration, clk clock.Clock) (*JWTManager, error) {
	if len(keys) == 0 {
		return nil, errors.New("at least one JWT signing key is required")
	}
	if activeKID == "" {
		return nil, errors.New("active JWT key ID is required")
	}
	if issuer == "" || audience == "" {
		return nil, errors.New("JWT issuer and audience are required")
	}
	if accessTTL <= 0 {
		return nil, errors.New("JWT access TTL must be positive")
	}
	if clk == nil {
		clk = clock.RealClock{}
	}

	copied := make(map[string][]byte, len(keys))
	for kid, secret := range keys {
		if kid == "" {
			return nil, errors.New("JWT key ID must not be empty")
		}
		if len(secret) < config.MinSigningKeyBytes {
			return nil, fmt.Errorf("JWT signing key %q must be at least %d bytes", kid, config.MinSigningKeyBytes)
		}
		buf := make([]byte, len(secret))
		copy(buf, secret)
		copied[kid] = buf
	}
	if _, ok := copied[activeKID]; !ok {
		return nil, fmt.Errorf("active JWT key ID %q not present in key ring", activeKID)
	}

	return &JWTManager{
		keys:      copied,
		activeKID: activeKID,
		issuer:    issuer,
		audience:  audience,
		accessTTL: accessTTL,
		clk:       clk,
	}, nil
}

// IssueAccessToken signs a new short-lived HS256 JWT bound to userID and sessionID.
func (m *JWTManager) IssueAccessToken(userID, sessionID uuid.UUID) (string, int64, error) {
	if userID == uuid.Nil || sessionID == uuid.Nil {
		return "", 0, errors.New("userID and sessionID must be non-nil UUIDs")
	}

	now := m.clk.Now().UTC()
	exp := now.Add(m.accessTTL)
	jti := uuid.New()

	claims := AccessClaims{
		SessionID: sessionID.String(),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    m.issuer,
			Subject:   userID.String(),
			Audience:  jwt.ClaimStrings{m.audience},
			ExpiresAt: jwt.NewNumericDate(exp),
			IssuedAt:  jwt.NewNumericDate(now),
			ID:        jti.String(),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	token.Header["kid"] = m.activeKID

	signed, err := token.SignedString(m.keys[m.activeKID])
	if err != nil {
		return "", 0, fmt.Errorf("sign access JWT: %w", err)
	}

	return signed, int64(m.accessTTL.Seconds()), nil
}

// VerifyAccessToken validates signature, algorithm (HS256 only), kid, iss, aud,
// exp, iat, sub, sid, and jti.
func (m *JWTManager) VerifyAccessToken(tokenString string) (VerifiedAccessToken, error) {
	if tokenString == "" {
		return VerifiedAccessToken{}, errors.New("empty access token")
	}

	var matchedKID string
	claims := &AccessClaims{}

	parsed, err := jwt.ParseWithClaims(
		tokenString,
		claims,
		func(t *jwt.Token) (any, error) {
			if t.Method == nil || t.Method.Alg() != jwt.SigningMethodHS256.Alg() {
				return nil, errors.New("unexpected JWT signing method")
			}
			rawKID, ok := t.Header["kid"]
			if !ok {
				return nil, errors.New("missing JWT kid header")
			}
			kid, ok := rawKID.(string)
			if !ok || kid == "" {
				return nil, errors.New("invalid JWT kid header")
			}
			secret, ok := m.keys[kid]
			if !ok {
				return nil, errors.New("unknown JWT kid")
			}
			matchedKID = kid
			return secret, nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(m.issuer),
		jwt.WithAudience(m.audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(m.clk.Now),
	)
	if err != nil || parsed == nil || !parsed.Valid {
		return VerifiedAccessToken{}, errors.New("invalid access token")
	}

	if claims.IssuedAt == nil || claims.ExpiresAt == nil {
		return VerifiedAccessToken{}, errors.New("missing required JWT timestamps")
	}
	if len(claims.Audience) != 1 || claims.Audience[0] != m.audience {
		return VerifiedAccessToken{}, errors.New("invalid JWT audience")
	}

	userID, err := uuid.Parse(claims.Subject)
	if err != nil || userID == uuid.Nil {
		return VerifiedAccessToken{}, errors.New("invalid JWT sub claim")
	}
	sessionID, err := uuid.Parse(claims.SessionID)
	if err != nil || sessionID == uuid.Nil {
		return VerifiedAccessToken{}, errors.New("invalid JWT sid claim")
	}
	tokenID, err := uuid.Parse(claims.ID)
	if err != nil || tokenID == uuid.Nil {
		return VerifiedAccessToken{}, errors.New("invalid JWT jti claim")
	}

	return VerifiedAccessToken{
		UserID:    userID,
		SessionID: sessionID,
		TokenID:   tokenID,
		KeyID:     matchedKID,
		IssuedAt:  claims.IssuedAt.Time.UTC(),
		ExpiresAt: claims.ExpiresAt.Time.UTC(),
	}, nil
}
