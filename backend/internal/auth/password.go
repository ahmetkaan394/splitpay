package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2Params holds Argon2id password hashing parameters.
type Argon2Params struct {
	MemoryKiB uint32
	Time      uint32
	Threads   uint8
	SaltLen   uint32
	KeyLen    uint32
}

// DefaultArgon2Params returns OWASP baseline Argon2id parameters.
func DefaultArgon2Params() Argon2Params {
	return Argon2Params{
		MemoryKiB: 19456, // 19 MiB
		Time:      2,
		Threads:   1,
		SaltLen:   16,
		KeyLen:    32,
	}
}

// PasswordHasher hashes and verifies passwords as Argon2id PHC strings.
type PasswordHasher struct {
	params    Argon2Params
	dummyHash string
}

// NewPasswordHasher creates a hasher and precomputes a dummy Argon2id hash used
// to reduce login timing differences when an email does not exist.
func NewPasswordHasher(params Argon2Params) (*PasswordHasher, error) {
	if params.MemoryKiB < 8192 || params.Time < 1 || params.Threads < 1 || params.SaltLen < 16 || params.KeyLen < 16 {
		return nil, errors.New("argon2 parameters below minimum safety thresholds")
	}
	h := &PasswordHasher{params: params}
	dummy, err := h.Hash("splitpay-dummy-password-for-timing-mitigation")
	if err != nil {
		return nil, fmt.Errorf("create dummy password hash: %w", err)
	}
	h.dummyHash = dummy
	return h, nil
}

// Hash returns an Argon2id PHC string using a per-password random salt.
func (h *PasswordHasher) Hash(password string) (string, error) {
	salt := make([]byte, h.params.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}

	derived := argon2.IDKey([]byte(password), salt, h.params.Time, h.params.MemoryKiB, h.params.Threads, h.params.KeyLen)

	b64Salt := base64.RawStdEncoding.EncodeToString(salt)
	b64Hash := base64.RawStdEncoding.EncodeToString(derived)

	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		h.params.MemoryKiB,
		h.params.Time,
		h.params.Threads,
		b64Salt,
		b64Hash,
	), nil
}

// Verify compares password to an Argon2id PHC string with constant-time
// comparison. Parameters are read from the stored PHC string so they can be
// upgraded without invalidating existing hashes.
func (h *PasswordHasher) Verify(password, encodedHash string) (bool, error) {
	params, salt, expectedHash, err := decodeArgon2PHC(encodedHash)
	if err != nil {
		return false, err
	}

	derived := argon2.IDKey([]byte(password), salt, params.Time, params.MemoryKiB, params.Threads, params.KeyLen)
	if len(derived) != len(expectedHash) {
		return false, nil
	}
	return subtle.ConstantTimeCompare(derived, expectedHash) == 1, nil
}

// VerifyDummy runs Argon2id against the dummy hash to reduce timing side
// channels on unknown-email login attempts.
func (h *PasswordHasher) VerifyDummy(password string) {
	_, _ = h.Verify(password, h.dummyHash)
}

func decodeArgon2PHC(encoded string) (Argon2Params, []byte, []byte, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return Argon2Params{}, nil, nil, errors.New("invalid argon2id PHC format")
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return Argon2Params{}, nil, nil, errors.New("unsupported argon2id version")
	}

	var mem uint32
	var timeCost uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &timeCost, &threads); err != nil {
		return Argon2Params{}, nil, nil, errors.New("invalid argon2id parameters")
	}
	if mem == 0 || mem > 1024*1024 || timeCost == 0 || timeCost > 100 || threads == 0 || threads > 64 {
		return Argon2Params{}, nil, nil, errors.New("argon2id parameters out of safe bounds")
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 || len(salt) > 64 {
		return Argon2Params{}, nil, nil, errors.New("invalid argon2id salt")
	}

	hash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(hash) < 16 || len(hash) > 128 {
		return Argon2Params{}, nil, nil, errors.New("invalid argon2id hash")
	}

	return Argon2Params{
		MemoryKiB: mem,
		Time:      timeCost,
		Threads:   threads,
		SaltLen:   uint32(len(salt)),
		KeyLen:    uint32(len(hash)),
	}, salt, hash, nil
}
