# SplitPay Security Design and Controls (Phase 1)

> **Important disclaimer:** SplitPay is a production-oriented **educational/portfolio** application. Passing unit and integration tests verifies specific behaviors and regressions, **not** formal security guarantees or production readiness. See [docs/architecture.md](./architecture.md) Section 7 for explicit production-readiness gaps.

---

## 1. Password Storage and Account Enumeration Defenses

- **Hashing primitive:** Argon2id (`golang.org/x/crypto/argon2.IDKey`) with OWASP baseline parameters (`m=19456` KiB, `t=2`, `p=1`, 16-byte `crypto/rand` salt, 32-byte derived key), encoded as standard PHC strings (`$argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>`).
- **Constant-time verification:** Derived digests are compared using `crypto/subtle.ConstantTimeCompare`. Verification parses parameters from each stored PHC string so parameters can be upgraded transparently without invalidating existing hashes.
- **Normalized email uniqueness:** Emails are trimmed and lowercased in Go (`domain.NormalizeEmail`) and enforced in PostgreSQL via `CHECK (email = lower(btrim(email)))` and `UNIQUE (email)`.
- **Anti-enumeration:**
  - `POST /api/v1/auth/login` returns identical `401 invalid_credentials` (`"Invalid email or password"`) for both unknown emails and wrong passwords, and executes a precomputed dummy Argon2id check when the email does not exist to reduce timing differences.
  - `POST /api/v1/auth/register` returns generic `409 registration_failed` (`"Unable to complete registration with the provided details"`) on duplicate emails rather than revealing account existence.

## 2. Session-Bound Access JWTs and Key Rotation

- **Format & algorithm pinning:** Short-lived HS256 JWTs (`JWT_ACCESS_TTL=15m`) issued via `github.com/golang-jwt/jwt/v5` with header `kid` set to `JWT_ACTIVE_KID`. Verification strictly pins `HS256` (`jwt.WithValidMethods(["HS256"])`), rejecting `none`, `RS256`, or any unexpected algorithm.
- **Mandatory claims:** `sub` (`user_id` UUID), `sid` (`auth_sessions.id` UUID), `jti` (UUID), `iss`, `aud` (single expected audience), `iat`, and `exp`.
- **Immediate server-side revocation (`RequireAuth`):** After cryptographic and claim validation, `RequireAuth` verifies that `auth_sessions` has an active, non-revoked, non-expired row matching `(id = sid, user_id = sub)`. Logging out or triggering refresh-token replay revocation immediately invalidates all already-issued access JWTs bound to that `sid`.
- **Zero-downtime signing-key rotation runbook:**
  1. Generate a new 32-byte random secret: `openssl rand -base64 32`.
  2. Append `k2:<new_base64_secret>` to `JWT_SIGNING_KEYS` while keeping `JWT_ACTIVE_KID=k1`.
  3. Deploy so all instances can verify `k2` before any instance signs with it.
  4. Switch `JWT_ACTIVE_KID=k2` and deploy. Existing `k1` tokens remain valid until expiry (`<= 15m`), while newly minted tokens carry `kid=k2`.
  5. After waiting longer than `JWT_ACCESS_TTL`, remove `k1:...` from `JWT_SIGNING_KEYS` and deploy.

## 3. Refresh Token Rotation, Replay Detection, and Lost-Response Policy

- **Token generation & storage:** 32 bytes from `crypto/rand` encoded with unpadded `base64url` (`base64.RawURLEncoding`). Only the 64-character lowercase hex SHA-256 digest (`token_hash`) is stored in PostgreSQL `refresh_tokens`.
- **Transport:** Refresh tokens are accepted only in JSON request bodies (never URL query parameters) and auth responses include `Cache-Control: no-store`.
- **Parent-first row locking:** Both `RotateRefreshToken` and `RevokeSessionByTokenHash` lock the parent `auth_sessions` row (`SELECT ... FOR UPDATE`) before locking or mutating `refresh_tokens`, serializing concurrent operations per session family without deadlocks.
- **Replay detection & committed family revocation:** Presenting a refresh token whose `used_at IS NOT NULL`, `revoked_at IS NOT NULL`, or whose parent `auth_sessions.revoked_at IS NOT NULL` immediately revokes the entire `auth_sessions` row (`revoked_reason = 'refresh_token_reuse'`) and all `refresh_tokens` in that family, **explicitly commits the revocation transaction**, emits a structured `slog.Warn` event (`user_id`, `session_id`, never the token), and returns `401 invalid_refresh_token`.
- **Explicit handling of lost refresh responses (no blind grace period):**
  - SplitPay deliberately omits a blind replay grace period because allowing a previously used token to succeed again opens a race window for silent token theft.
  - If the server commits a refresh rotation (`T1 -> T2`) but the HTTP `200` response is lost in transit, the client still holds `T1`. Retrying `T1` triggers replay revocation (`401`), invalidating both the unreceived `T2` and all `sid`-bound access JWTs, and the client clears local credentials and prompts a clean sign-in.

## 4. Transport Security, Trusted Proxies, and Bounded Rate Limiting

- **Trusted-proxy-only HTTPS enforcement (`APP_ENV != "local"`):**
  - Direct TLS (`r.TLS != nil`) is always accepted.
  - `X-Forwarded-Proto: https` and `X-Forwarded-For` are honored **only** when the direct TCP remote peer (`r.RemoteAddr`) falls inside a configured CIDR in `TRUSTED_PROXY_CIDRS` (empty by default).
  - Plain HTTP or spoofed `X-Forwarded-Proto` from untrusted peers is rejected with `403 https_required`. Accepted HTTPS requests in non-local environments receive `Strict-Transport-Security: max-age=31536000; includeSubDomains`.
- **Bounded in-memory rate limiting:**
  - Applied to `/api/v1/auth/register` (by trusted client IP), `/api/v1/auth/login` (by trusted client IP and normalized email), and `/api/v1/auth/refresh` (by trusted client IP) using `golang.org/x/time/rate`.
  - Memory is capped at `RATE_LIMIT_MAX_ENTRIES` (default `10000`) with O(1) least-recently-seen eviction plus a periodic stale-entry sweep tied to the server shutdown context.
  - **Known limitations:** Applies per Go process only (not shared across multiple replicas), resets on restart, and does not replace an upstream WAF or Redis-backed distributed limiter in production.
- **Request bounds & safe logging:**
  - Request bodies are capped at `1 MiB` (`http.MaxBytesReader`) with strict `DisallowUnknownFields()` JSON decoding.
  - Structured `slog` access logs record method, URL path (never query string), status, latency, `request_id`, and trusted client IP. Passwords, `Authorization` headers, cookies, JWTs, refresh tokens, and request/response bodies are never logged.

## 5. Known Phase 1 Residual Risks and Gaps

- No email verification, password reset flow, MFA/passkeys, or breached-password checking (HIBP).
- No distributed rate limiting or WAF for multi-instance deployments.
- No managed KMS/Secrets Manager (keys are supplied via environment variables).
- No independent security audit or penetration test; automated tests cover defined failure modes but cannot prove the absence of vulnerabilities.
