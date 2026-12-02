# SplitPay Architecture and Technical Decisions

> **Status:** Approved master architecture (documentation only; implementation proceeds phase-by-phase).  
> **Scope:** Portfolio/educational Buy Now Pay Later (BNPL) simulator engineered with production-oriented standards in Go, PostgreSQL 18, and React Native (Expo SDK 58 + Expo Router + TypeScript).

---

## 1. System Overview

SplitPay is a monolithic Go REST API backed by PostgreSQL 18, paired with the existing Expo SDK 58 React Native application in `mobile/`.

```mermaid
flowchart LR
  subgraph mobileApp [Mobile App - Expo SDK 58]
    router[Expo Router Protected Stack]
    authCtrl[Auth Context + Single-Flight Refresh]
    memToken[In-Memory Access JWT]
    secStore[expo-secure-store Refresh Token]
  end

  subgraph goApi [Go Monolith API]
    mw[TrustedProxy HTTPS / CORS / Bounded RateLimit / RequestID / Session-Verified Auth MW]
    handlers[internal/httpapi]
    services[internal/service]
    domain[internal/domain + internal/auth]
    store[internal/store/postgres]
  end

  pg[(PostgreSQL 18)]

  router --> authCtrl
  authCtrl --> memToken
  authCtrl --> secStore
  authCtrl -->|"Bearer JWT or JSON Refresh"| mw
  mw --> handlers
  handlers --> services
  services --> domain
  services --> store
  store -->|"Parameterized SQL + Tx"| pg
```

### Architectural Principles

- **Monolith over microservices:** One Go binary and one PostgreSQL 18 database keep deployment, transactions, and debugging simple while enforcing strict internal boundaries (`httpapi` -> `service` -> `domain` + `store/postgres`).
- **Domain isolation:** `internal/domain` holds pure domain models, invariants, typed errors, and BNPL schedule math with zero HTTP or database imports.
- **Explicit dependency injection without over-abstraction:** Constructors accept narrow interfaces (`Clock`, store interfaces where useful for unit tests) rather than introducing DI containers or unneeded layers.
- **Minimal, audited dependencies:** Go standard library (`net/http`, `log/slog`, `database/sql`, `crypto/rand`, `crypto/sha256`, `crypto/subtle`) plus `pgx/v5`, `google/uuid`, `golang.org/x/crypto/argon2`, `golang-jwt/jwt/v5`, `golang.org/x/time/rate`, and `pressly/goose/v3`. No custom cryptographic primitives.
- **Existing mobile & DB foundation preserved:** Retain the working Expo SDK 58 (`~58.0.26`), Expo Router (`~58.0.32`), TypeScript `strict: true`, and iOS `expo-dev-client` setup in `mobile/`, while preserving Android compatibility for future builds.

---

## 2. Authentication, Session Revocation, and OWASP Security Model

### 2.1 Password Hashing and Account Enumeration Defense

- **Hashing:** Argon2id (`golang.org/x/crypto/argon2`) with OWASP baseline parameters (`m=19456` KiB, `t=2`, `p=1`, 16-byte CSPRNG salt, 32-byte derived key), stored in standard PHC format (`$argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>`) so parameters can be upgraded transparently on future logins. Verification uses `crypto/subtle.ConstantTimeCompare`.
- **Email normalization:** Lowercase and trim whitespace in Go and enforce `CHECK (email = lower(btrim(email)))` + `UNIQUE (email)` in PostgreSQL.
- **Anti-enumeration:**
  - `POST /api/v1/auth/login` always returns `401 invalid_credentials` (`"Invalid email or password"`) on either unknown email or wrong password. When an email is not found, the service executes a precomputed dummy Argon2id verification to reduce timing differences.
  - `POST /api/v1/auth/register` returns generic `409 registration_failed` (`"Unable to complete registration with the provided details"`) rather than revealing `"email already exists"`. (See Section 7 for the email-verification production gap.)

### 2.2 Session-Bound Access JWTs and Immediate Logout Revocation

- **Access token format:** Short-lived JWT (`JWT_ACCESS_TTL=15m`) signed with `HS256` and header `kid` (selected from `JWT_ACTIVE_KID` in `JWT_SIGNING_KEYS`, where every secret is at least 32 random bytes).
- **Mandatory claims:** `sub` (`user_id` UUID), **`sid` (`auth_sessions.id` UUID)**, `jti` (unique token UUID), `iss`, `aud`, `iat`, and `exp`. Verification strictly pins `HS256` and validates every required claim.
- **Active-session verification on protected endpoints:** `RequireAuth` verifies the JWT signature and claims, then checks PostgreSQL `auth_sessions` by primary key (`WHERE id = $sid AND user_id = $sub AND revoked_at IS NULL AND expires_at > now()`).
- **Effect of logout and replay revocation:** Calling `POST /api/v1/auth/logout` (or detecting refresh-token replay) immediately sets `auth_sessions.revoked_at = now()`. Because every protected endpoint verifies the `sid` against `auth_sessions`, **all already-issued access JWTs for that session are invalidated immediately**, eliminating the 15-minute post-logout window of purely stateless JWTs.
- **Tradeoff:** Adds one indexed primary-key lookup on `auth_sessions` per protected request (~sub-millisecond in Postgres). For a fintech-oriented monolith, immediate revocation is strongly preferable to leaving revoked tokens valid for 15 minutes. If scale ever requires avoiding DB reads on hot paths, a short-TTL revocation cache or Redis session store can sit in front without changing the API contract.

### 2.3 Opaque Refresh Tokens, Rotation, and Failure-Mode Matrix

- **Format & storage:** 32 bytes from `crypto/rand`, base64url-encoded without padding. Only the 64-character **SHA-256 hex digest** (`token_hash`) is persisted in PostgreSQL `refresh_tokens`, linked to a parent `auth_sessions` family (`REFRESH_TOKEN_TTL=336h` / 14 days).
- **Transport:** Access JWTs travel only in the `Authorization: Bearer <token>` header; refresh tokens travel only in JSON request/response bodies. Tokens are never accepted in URLs or logged.
- **Atomic rotation:** `POST /api/v1/auth/refresh` locks the matching `refresh_tokens` row and its parent `auth_sessions` row using `SELECT ... FOR UPDATE` inside a PostgreSQL transaction:
  - Unknown token, expired token, or expired/revoked session -> `401 invalid_refresh_token`.
  - **`used_at IS NOT NULL` or `revoked_at IS NOT NULL` (replay detected):** Immediately set `auth_sessions.revoked_at = now()`, `revoked_reason = 'refresh_token_reuse'`, revoke all tokens in that `session_id` family, **commit the revocation transaction**, log a structured warning (`user_id`, `session_id`, never the token), and return `401 invalid_refresh_token`.
  - **Valid unused token:** Insert a new `refresh_tokens` row in the same `session_id`, mark the old row `used_at = now()`, `replaced_by_id = new_id`, commit, and issue a new `sid`-bound access JWT plus the new opaque refresh token.

#### Refresh Rotation Failure Cases (No Blind Replay Grace Period)

> **Security decision:** SplitPay intentionally does **not** implement a blind replay grace period (e.g., allowing an already-used refresh token to succeed again for 10–30 seconds). A blind grace period creates a race window where an attacker holding a stolen token can silently mint a parallel session without tripping replay revocation. Failing closed to a clean re-login on rare network drops preserves strong token-theft detection.

1. **Backend commits rotation, but the HTTP response is lost (network drop or timeout before mobile receives/persists the new token):**
   - Backend state: `old` has `used_at IS NOT NULL`; `new` is active.
   - Mobile state: `expo-secure-store` still holds `old`.
   - Next refresh attempt sends `old` -> backend detects `used_at IS NOT NULL`, revokes the entire `auth_sessions` family (invalidating both the lost `new` token and all access JWTs carrying that `sid`), and returns `401`.
   - Mobile handles `401` by clearing `expo-secure-store` and in-memory tokens and routing cleanly to `(auth)/login` so the user can sign back in without getting stuck.
2. **Duplicate concurrent requests on mobile while access token is expired:**
   - Primary defense (mobile): Single-flight refresh mutex (`refreshPromise` in `mobile/src/api/client.ts`) coalesces all concurrent `401` responses onto a single `POST /api/v1/auth/refresh` call; waiters retry once with the resulting access JWT.
   - Secondary defense (backend): `SELECT ... FOR UPDATE` serializes concurrent refresh calls with the same token; if a buggy client or attacker sends duplicates anyway, the first rotates and the second triggers family revocation and `401`.
3. **Mobile app / OS process restart mid-refresh:**
   - Mobile persists the newly returned refresh token into `expo-secure-store` immediately upon receiving `200`, before resolving queued API retries, minimizing the crash window.
   - If the OS kills the app *before* backend commit: `expo-secure-store` still has the unconsumed token, and next app launch restores the session normally.
   - If the OS kills the app *after* backend commit but *before* `SecureStore` write completes: next launch sends the old token -> backend revokes the session family and returns `401` -> app clears local credentials and lands cleanly on `(auth)/login`.
4. **True replay attack (stolen refresh token):**
   - Attacker replays `old` after legitimate rotation -> backend revokes the session family; both the attacker's attempt and the legitimate user's session are terminated (including all `sid`-bound access JWTs), forcing a safe re-login.
   - Attacker uses `old` first and rotates to `T_attacker` -> legitimate user's next refresh sends `old` -> backend revokes the session family, immediately terminating `T_attacker` and all access JWTs bound to that `sid`.

### 2.4 Secret Configuration and Key Rotation

- `JWT_SIGNING_KEYS` holds comma-separated `kid:base64_secret` entries (each decoded secret >= 32 bytes); `JWT_ACTIVE_KID` selects the signing key. Startup fails fast if configuration is missing or weak.
- **Zero-downtime rotation procedure:** (1) Generate new 32-byte key `k2` and add `k2:...` to `JWT_SIGNING_KEYS` while keeping `JWT_ACTIVE_KID=k1`; (2) Deploy; (3) Switch `JWT_ACTIVE_KID=k2` and deploy (existing `k1` access tokens still verify); (4) Wait longer than `JWT_ACCESS_TTL` (15m); (5) Remove `k1` from `JWT_SIGNING_KEYS`.
- No secrets are committed to Git or placed in `EXPO_PUBLIC_*` variables.

### 2.5 Trusted-Proxy HTTPS Enforcement and Bounded Rate Limiting

- **HTTPS enforcement (`APP_ENV != "local"`):**
  - Configure `TRUSTED_PROXY_CIDRS` (explicit comma-separated IP/CIDR list; empty by default).
  - Direct TLS (`r.TLS != nil`) is always accepted as HTTPS.
  - `X-Forwarded-Proto: https` (and `X-Forwarded-For` for client IP extraction) is honored **only** when the direct TCP remote peer (`r.RemoteAddr`) matches a configured CIDR in `TRUSTED_PROXY_CIDRS`. Spoofed headers from untrusted peers are ignored, non-HTTPS requests are rejected with `403 https_required`, and HTTPS responses in non-local environments include `Strict-Transport-Security: max-age=31536000; includeSubDomains`.
- **Bounded rate limiting:**
  - Applied to `/api/v1/auth/login`, `/api/v1/auth/register`, and `/api/v1/auth/refresh` using `golang.org/x/time/rate` keyed by trusted client IP (and normalized email for login).
  - **Memory bound:** The limiter map enforces a hard maximum entry count (`RATE_LIMIT_MAX_ENTRIES`, default `10000`) with oldest-entry eviction when full, plus a periodic stale-entry sweep goroutine tied to the server shutdown context so spoofed or distributed traffic cannot cause unbounded memory growth.
  - **Documented limitations:** In-memory rate limiting applies per Go process only (not shared across multiple replicas), resets on process restart, and does not defend against large distributed botnets without an upstream WAF or Redis-backed distributed limiter.

---

## 3. User Ownership and Authorization (IDOR Defense)

- Every purchase row belongs to a `user_id` referencing `users(id)`.
- Every BNPL endpoint sits behind `RequireAuth`, which supplies the verified `userID` and `sessionID` via `context.Context`.
- Request decoders call `DisallowUnknownFields()`, rejecting any client attempt to inject `user_id` or undocumented fields.
- Every BNPL SQL read and mutation filters explicitly by `user_id = $userID` (joining `installments` to `purchases` on `purchase_id`).
- Cross-user lookups and pay attempts return `404 Not Found` (not `403 Forbidden`) so callers cannot probe whether another user's UUID exists.

---

## 4. Database Architecture and Environment Separation (PostgreSQL 18)

- **Primary development database:** Local **`Postgres.app` 18 (`18.7`)** via `DATABASE_URL` (e.g. `postgres://.../splitpay_dev` on port `5432`).
- **Optional isolated test/CI database:** `docker-compose.yml` pins `postgres:18-alpine` (default host port `5433` via `POSTGRES_PORT` so it never collides with local `Postgres.app`) for isolated integration tests and GitHub Actions CI. Developers may also point `TEST_DATABASE_URL` to a dedicated local `splitpay_test` database on `Postgres.app` 18.
- **Destructive-test safety guardrail:**
  - Integration tests read **only** `TEST_DATABASE_URL` and never fall back to `DATABASE_URL`.
  - The Go integration test helper validates at startup that `TEST_DATABASE_URL` is non-empty, distinct from `DATABASE_URL`, and targets a database whose name ends with `_test` (e.g., `splitpay_test`). Otherwise tests abort immediately before running migrations or cleanup queries.
  - Destructive test resets and test migrations must **never** run against `splitpay_dev`.
- **Migrations:** Managed with `goose` SQL files in `backend/migrations/`:
  - Phase 1: `00001_create_users_and_auth.sql` (`users`, `auth_sessions`, `refresh_tokens`).
  - Phase 2: `00002_create_purchases_and_installments.sql` (`purchases`, `installment_status`, `installments`).

---

## 5. BNPL Domain Rules, Concurrency, and Simulation Boundary

- **Monetary representation:** USD integer cents only (`int64` in Go, `BIGINT` in PostgreSQL, integer JSON numbers; `$1.00` to `$100,000.00` allowed per simulated purchase).
- **Schedule & timezone convention:** Four installments scheduled on calendar days `+0, +14, +28, +42` relative to `clock.Now().In(America/Chicago)`. Calendar dates are computed with `time.Date(y, m, d, 0, 0, 0, 0, chicagoLoc).AddDate(0, 0, offsetDays)` (never `+ 14*24*time.Hour`, avoiding DST drift) and persisted as PostgreSQL `DATE`. Timestamps (`created_at`, `paid_at`, `expires_at`, `revoked_at`) are UTC `TIMESTAMPTZ` serialized as RFC3339.
- **Deterministic cent remainder distribution:** `base = amountCents / 4`, `rem = amountCents % 4`; installments `1..rem` receive `base + 1` and the remaining installments receive `base` (e.g., `10001` -> `2501, 2500, 2500, 2500`; `10003` -> `2501, 2501, 2501, 2500`). Sum always equals `amountCents`.
- **Concurrency-safe purchase idempotency with payload comparison:**
  - `POST /api/v1/purchases` accepts an optional `Idempotency-Key` header (`1..128` printable ASCII chars).
  - Backend computes `idempotency_request_hash = SHA-256(trimmed_merchant_name + "\x00" + amount_cents + "\x00USD")` and stores `(idempotency_key, idempotency_request_hash)` on `purchases` under `UNIQUE (user_id, idempotency_key) WHERE idempotency_key IS NOT NULL`.
  - Inside a transaction, `INSERT INTO purchases ... ON CONFLICT (user_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING RETURNING ...` serializes concurrent requests with the same key in PostgreSQL:
    - Winner inserts the purchase and 4 installments, commits, and returns `201 Created`.
    - Concurrent/subsequent duplicate reads the committed purchase for `(user_id, idempotency_key)`: if `idempotency_request_hash` matches, returns `200 OK` with the exact existing purchase and installments; if it differs, returns `409 idempotency_conflict`.
    - If a winning concurrent transaction rolled back before committing, a bounded retry (max 2 attempts) cleanly re-attempts the insert.
- **Concurrency-safe installment payment:** `POST /api/v1/installments/{id}/pay` locks the owned row inside a transaction via `SELECT ... FROM installments i JOIN purchases p ON p.id = i.purchase_id WHERE i.id = $1 AND p.user_id = $2 FOR UPDATE`, returning `404` if missing/unowned, `409 already_paid` if already `paid`, otherwise updating `status = 'paid', paid_at = $now`.
- **Simulated payment disclaimer (critical boundary):**
  - A `paid` status in SplitPay is **purely a simulated database state transition** for educational demonstration.
  - It is **not** evidence of real payment settlement, card authorization/capture, ACH debit, funds availability, bank clearing, or double-entry accounting ledger posting. No card numbers, bank accounts, or real money ever enter the system.

---

## 6. Mobile Client Architecture (Expo SDK 58 + Android Compatibility)

- **Token storage:** Access JWT is kept strictly **in memory**; only the opaque refresh token is persisted in `expo-secure-store` (iOS Keychain / Android Keystore).
- **Boot hydration & protected navigation:** Root `src/app/_layout.tsx` holds splash until `AuthProvider` checks `expo-secure-store`, refreshes if a refresh token exists, and hydrates `/auth/me`, then renders protected Expo Router groups `(auth)` vs `(app)` with zero flash of unauthorized screens.
- **Single-flight refresh:** `mobile/src/api/client.ts` coordinates concurrent `401` retries through a single shared `refreshPromise`, persists the rotated refresh token immediately upon `200`, and forces clean logout on unrecoverable `401`.
- **Money & date hygiene:** Integer string parsing (`"100.01"` -> `10001`) without floating-point rounding drift; calendar `YYYY-MM-DD` strings formatted by splitting components (never `new Date("YYYY-MM-DD")`, which shifts backward one day in US timezones).
- **Android compatibility:** Maintain `android.package` in `mobile/app.json`, platform-aware dev API host (`localhost:8080` iOS / `10.0.2.2:8080` Android), safe-area/keyboard handling, cross-platform RN primitives, and no cleartext traffic enabled in release builds.

---

## 7. Explicit Production-Readiness Gaps

Even after all four phases are completed and tested, SplitPay remains an **educational, production-oriented portfolio application** — NOT a production-ready fintech product. Remaining gaps include:

- **Financial, Ledger & Regulatory:** No payment processor integration, card tokenization, PCI-DSS scope controls, double-entry ledger, settlement reconciliation, ACH returns/chargebacks, refunds, underwriting/credit checks, KYC/AML, or overdue/late-fee workflows.
- **Auth & Abuse Prevention:** No email verification, password reset, MFA/passkeys, breached-password checking (HIBP), or distributed Redis rate limiting + WAF across multiple API instances.
- **Infrastructure & Operations:** No managed KMS/Secrets Manager, no production deployment/TLS termination infrastructure, no automated encrypted DB backups/PITR, no OpenTelemetry/Prometheus alerting, no load testing, and no independent third-party penetration test.
- **Mobile Release Operations:** No EAS production signing credentials, crash telemetry (e.g., Sentry), certificate pinning, or physical multi-device iOS/Android QA matrix.
