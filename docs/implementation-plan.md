# SplitPay Four-Phase Master Implementation Plan

> **Governance Rule (Critical):** This document is the **master blueprint** and must **never** be executed as a single giant build task. Each phase below will be implemented in its own separately scoped Cursor Plan + Build action, followed by a mandatory manual verification, code/security review, and clean Git commit before starting the next phase.  
> **Companion document:** See [`docs/architecture.md`](./architecture.md) for full architectural decisions, refresh-rotation failure analysis, security tradeoffs, and explicit production-readiness gaps.

---

## Current Repository State (Inspected, Unchanged)

- `mobile/`: Working Expo SDK 58 (`~58.0.26`), Expo Router (`~58.0.32`) under `mobile/src/app/`, TypeScript `strict: true`, and `expo-dev-client` with a prebuilt `mobile/ios/` project. Currently default starter screens only (`index.tsx`, `explore.tsx`). No API client, auth flow, `expo-secure-store`, or tests yet. Contains a stray duplicate `mobile/splitpay/` starter folder (to be cleaned up in Phase 3).
- `backend/`: Empty directory.
- `docs/`: Contains `architecture.md` and `implementation-plan.md` (documentation only).
- Local environment verified: Go `1.27.4`, PostgreSQL `18.7` (`Postgres.app` — primary local dev DB), and Docker (optional isolated Postgres 18 for integration tests/CI).

## Target Repository Layout

```text
splitpay/
├── .gitignore
├── .github/workflows/ci.yml           # Phase 4 minimal CI quality gate
├── README.md                          # Phase 4 complete quickstart & docs
├── docker-compose.yml                 # Optional postgres:18-alpine (port 5433) for isolated tests/CI
├── docs/
│   ├── architecture.md                # Technical decisions, failure modes, production gaps
│   ├── implementation-plan.md         # This master plan
│   ├── security.md                    # OWASP checklist, key rotation, Phase 4 audit findings
│   ├── bnpl-domain.md                 # Timezone rules, cent math, simulated vs real settlement
│   ├── api.md                         # Complete REST contracts & error codes
│   └── manual-e2e-test.md             # End-to-end manual verification runbook
├── backend/
│   ├── .env.example
│   ├── Makefile
│   ├── go.mod / go.sum
│   ├── cmd/server/main.go
│   ├── migrations/
│   │   ├── 00001_create_users_and_auth.sql
│   │   └── 00002_create_purchases_and_installments.sql
│   └── internal/
│       ├── config/
│       ├── clock/
│       ├── domain/
│       ├── auth/
│       ├── ratelimit/
│       ├── store/postgres/
│       ├── service/
│       └── httpapi/
└── mobile/                            # Untouched during Phases 1 & 2
    ├── .env.example
    ├── app.json
    ├── jest.config.js                 # Added in Phase 3 for essential unit tests
    └── src/
        ├── app/
        │   ├── _layout.tsx
        │   ├── (auth)/                # login.tsx, register.tsx
        │   └── (app)/                 # tabs (dashboard, purchases) + [id].tsx + new.tsx
        ├── api/
        ├── auth/
        ├── components/
        ├── hooks/
        └── lib/
```

## Phase Execution Rules and Scope Prioritization

- **One phase per scoped Cursor Plan + Build:** Never pull work from a later phase forward unless strictly required by an interface boundary.
- **Mandatory gate between phases:** Automated tests green -> manual verification complete -> manual code/architecture review -> Git commit -> open a new scoped plan for the next phase.
- **Passing tests do not prove security:** Every phase requires reviewing SQL ownership filters, logs, error responses, and threat assumptions manually.
- **Vertical-slice fallback rule:** If calendar time becomes tight while working full time, prioritize a working, correctly secured vertical slice across Phases 1 -> 2 -> 3 (auth + session revocation + create/list/pay purchase with IDOR, concurrency, and essential mobile unit tests) before lower-priority Phase 4 enhancements, and explicitly record any incomplete items in `docs/architecture.md`.

---

## PHASE 1: Go/PostgreSQL 18 Foundation, Authentication, Sessions, and Authorization Middleware

### 1.1 Exact Scope and Dependencies

- **In scope:** Root `.gitignore`, optional `docker-compose.yml` (`postgres:18-alpine` on host port `5433`), Go module + layered scaffold, env config + fail-fast validation, structured `log/slog` logging, graceful shutdown, `goose` SQL migration for users/sessions/refresh tokens, Argon2id password hashing, session-bound (`sid`) HS256 JWTs with `kid` key-rotation support, opaque SHA-256-hashed refresh tokens with atomic rotation and replay family revocation (no blind grace period), `RequireAuth` middleware with active-session DB verification (making logout immediately revoke existing access JWTs), trusted-proxy-only HTTPS enforcement, bounded in-memory rate limiting, `TEST_DATABASE_URL` safety guardrails, and comprehensive unit + PostgreSQL 18 integration tests.
- **Out of scope:** BNPL tables (`purchases`, `installments`), BNPL endpoints, and any changes inside `mobile/`.
- **Dependencies:** Local Go `1.27+` and `Postgres.app` 18 (`splitpay_dev` + `splitpay_test`), or Docker `postgres:18-alpine` for `TEST_DATABASE_URL`.

### 1.2 Files and Packages to Create or Modify

- Root: `.gitignore`, `docker-compose.yml`.
- Backend config & entry: `backend/.env.example`, `backend/Makefile`, `backend/go.mod`, `backend/cmd/server/main.go`.
- Migrations: `backend/migrations/00001_create_users_and_auth.sql`.
- Packages:
  - `backend/internal/config/` (`config.go`, `config_test.go`)
  - `backend/internal/clock/` (`clock.go`)
  - `backend/internal/domain/` (`user.go`, `session.go`, `errors.go`)
  - `backend/internal/auth/` (`password.go`, `jwt.go`, `refresh.go`, `*_test.go`)
  - `backend/internal/ratelimit/` (`limiter.go`, `limiter_test.go`)
  - `backend/internal/store/postgres/` (`db.go`, `migrate.go`, `testdb_test.go`, `auth_store.go`, `auth_store_integration_test.go`)
  - `backend/internal/service/` (`auth_service.go`, `auth_service_test.go`)
  - `backend/internal/httpapi/` (`server.go`, `middleware.go`, `response.go`, `auth_handlers.go`, `auth_handlers_test.go`)
- Docs: `docs/security.md` (OWASP auth controls, key rotation runbook, rate-limiter limitations, trusted-proxy config).

### 1.3 Database Migrations

- **`backend/migrations/00001_create_users_and_auth.sql`**:
  - `users`: `id UUID PRIMARY KEY DEFAULT gen_random_uuid()`, `email TEXT NOT NULL`, `password_hash TEXT NOT NULL`, `created_at TIMESTAMPTZ NOT NULL DEFAULT now()`, `updated_at TIMESTAMPTZ NOT NULL DEFAULT now()`. Constraints: `CHECK (email = lower(btrim(email)))`, `CHECK (char_length(email) BETWEEN 3 AND 254)`, `UNIQUE (email)`.
  - `auth_sessions`: `id UUID PRIMARY KEY DEFAULT gen_random_uuid()`, `user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE`, `user_agent TEXT NOT NULL DEFAULT ''`, `created_at TIMESTAMPTZ NOT NULL DEFAULT now()`, `expires_at TIMESTAMPTZ NOT NULL`, `revoked_at TIMESTAMPTZ NULL`, `revoked_reason TEXT NULL`. Index on `(user_id)` and partial index on `(expires_at) WHERE revoked_at IS NULL`.
  - `refresh_tokens`: `id UUID PRIMARY KEY DEFAULT gen_random_uuid()`, `session_id UUID NOT NULL REFERENCES auth_sessions(id) ON DELETE CASCADE`, `token_hash CHAR(64) NOT NULL UNIQUE`, `replaced_by_id UUID NULL REFERENCES refresh_tokens(id)`, `created_at TIMESTAMPTZ NOT NULL DEFAULT now()`, `expires_at TIMESTAMPTZ NOT NULL`, `used_at TIMESTAMPTZ NULL`, `revoked_at TIMESTAMPTZ NULL`. Index on `(session_id)`.

### 1.4 API Contract Changes

- Standard error envelope: `{ "error": { "code": "...", "message": "...", "request_id": "..." } }`.
- `GET /health`: `200` `{ "status": "ok" }` (checks DB ping; `503` without internal error details if DB unreachable).
- `POST /api/v1/auth/register`:
  - Request: `{ "email": "...", "password": "..." }` (`DisallowUnknownFields`, password 12..128 chars).
  - `201`: `{ "user": { "id", "email", "created_at" }, "tokens": { "access_token", "token_type": "Bearer", "expires_in": 900, "refresh_token" } }`.
  - Duplicate email: generic `409` `{ "error": { "code": "registration_failed", "message": "Unable to complete registration with the provided details" } }`.
- `POST /api/v1/auth/login`:
  - Request: `{ "email": "...", "password": "..." }`.
  - `200`: same `{ "user", "tokens" }` shape.
  - Failure: generic `401 invalid_credentials` (`"Invalid email or password"`) with dummy Argon2id check when email does not exist.
- `POST /api/v1/auth/refresh`:
  - Request: `{ "refresh_token": "..." }` (body only, never URL).
  - `200`: `{ "tokens": { "access_token", "token_type": "Bearer", "expires_in": 900, "refresh_token": "<rotated-token>" } }`.
  - Invalid, expired, revoked, or replayed token: `401 invalid_refresh_token` (replay atomically revokes entire `auth_sessions` family and invalidates all `sid`-bound access JWTs).
- `POST /api/v1/auth/logout`:
  - Request: `{ "refresh_token": "..." }`.
  - Atomically revokes the `auth_sessions` row and all its refresh tokens (immediately invalidating all already-issued access JWTs bound to that `sid`); idempotent `204 No Content`.
- `GET /api/v1/auth/me` (protected by `RequireAuth`):
  - `200`: `{ "id", "email", "created_at" }`.

### 1.5 Detailed Implementation Tasks

- Create `.gitignore`, optional `docker-compose.yml` (`postgres:18-alpine` on configurable `POSTGRES_PORT=5433`), `backend/.env.example`, and `backend/Makefile` (with explicit dev vs test DB targets).
- Implement `internal/config`: `APP_ENV`, `PORT`, `DATABASE_URL`, `TEST_DATABASE_URL`, `JWT_SIGNING_KEYS`, `JWT_ACTIVE_KID`, `JWT_ISSUER`, `JWT_AUDIENCE`, `JWT_ACCESS_TTL`, `REFRESH_TOKEN_TTL`, `APP_TIMEZONE`, `CORS_ALLOWED_ORIGINS`, `TRUSTED_PROXY_CIDRS`, `RATE_LIMIT_MAX_ENTRIES`; fail fast on weak/missing keys or invalid CIDRs.
- Implement `internal/auth`: Argon2id PHC hashing/verification + dummy hash; HS256 JWT issue/verify enforcing `alg`, `kid`, `iss`, `aud`, `exp`, `iat`, `sub`, `sid`, `jti`; 32-byte `crypto/rand` opaque refresh token + SHA-256 hex digest.
- Implement `internal/store/postgres`: `pgx/v5/stdlib` pool, `goose` migrations, `testdb_test.go` safety guard (requiring `TEST_DATABASE_URL` distinct from `DATABASE_URL` with `_test` suffix), and transactional `AuthStore` (`CreateUserWithSession`, `FindUserByEmail`, `GetActiveSession`, `RotateRefreshToken` with `FOR UPDATE` + committed replay revocation, `RevokeSessionByTokenHash`, `FindUserByID`).
- Implement `internal/service/AuthService` and `internal/ratelimit` (bounded map with `RATE_LIMIT_MAX_ENTRIES` eviction + shutdown-aware cleanup goroutine + `Retry-After`).
- Implement `internal/httpapi`: request ID, structured `slog` access logging (never logging tokens/passwords/bodies), panic recovery, `1 MiB` body limit, strict JSON decode, trusted-proxy-only HTTPS middleware + HSTS in non-local envs, CORS, `RequireAuth` verifying JWT + active `auth_sessions` row, and graceful shutdown in `cmd/server/main.go`.

### 1.6 Automated Tests

- Unit tests (`internal/auth`, `internal/config`, `internal/ratelimit`): Argon2id hash/verify/PHC; JWT valid, expired (fake clock), wrong `alg` (`none`/`RS256`), wrong `iss`/`aud`, missing `sid`, unknown `kid`, multi-key rotation (`k1` -> `k2`); rate limiter `429` + bounded max-entries eviction; trusted-proxy CIDR parsing and spoofed `X-Forwarded-Proto` rejection.
- PostgreSQL 18 integration + HTTP tests (`TEST_DATABASE_URL` only):
  - Register + case-normalized duplicate email rejection.
  - Login valid + identical `401` payload for wrong password vs unknown email.
  - `GET /auth/me` with valid, missing, malformed, tampered, and expired JWT.
  - **Immediate logout revocation test:** issue access JWT -> confirm `GET /auth/me` returns `200` -> call `POST /auth/logout` -> confirm the **same already-issued access JWT** immediately returns `401` on `GET /auth/me` and refresh token returns `401`.
  - **Refresh rotation + replay detection test:** rotate `T1 -> T2` -> verify `T2` works -> replay `T1` -> assert `401` AND assert `T2` AND the already-issued access JWT (same `sid`) now both fail with `401`.
  - **Concurrent refresh race test:** two goroutines call `/auth/refresh` with the same `T1` simultaneously -> verify one succeeds and the second triggers family revocation (`401`) without DB deadlocks or dual active chains.
  - DB inspection assertions: no plaintext passwords or refresh tokens stored.
  - Non-local HTTPS middleware test: rejects plain HTTP and rejects spoofed `X-Forwarded-Proto: https` from untrusted IP; accepts `X-Forwarded-Proto: https` from an IP inside `TRUSTED_PROXY_CIDRS`.

### 1.7 Manual Verification Steps

- Create `splitpay_dev` and `splitpay_test` in local `Postgres.app` 18; populate `backend/.env` from `.env.example`; run `make migrate-up`.
- Start API with `make run`; verify `/health` and structured logs.
- Execute `curl` walkthrough: register -> `/auth/me` -> refresh -> replay old token (verify both new refresh token and existing access JWT immediately fail) -> login -> logout -> verify already-issued access JWT immediately fails with `401`.
- Inspect `users`, `auth_sessions`, and `refresh_tokens` in `psql` to confirm Argon2id PHC hashes and 64-char SHA-256 digests only.
- Send `SIGINT` (`Ctrl+C`) and verify clean graceful shutdown.

### 1.8 Explicit Acceptance Criteria

- `go test -race ./...` passes across all unit and PostgreSQL 18 integration tests against `TEST_DATABASE_URL` (with `splitpay_dev` completely untouched by tests).
- Logout and replay detection immediately invalidate already-issued access JWTs via `sid` active-session verification.
- Trusted-proxy HTTPS enforcement, bounded rate limiting, anti-enumeration responses, and zero secret/token logging are verified.
- Zero files under `mobile/` modified.
- Manual code/security review completed and Phase 1 committed to Git.

### 1.9 Complexity, Risk Assessment, and Realistic Verification Time

- **Complexity:** High. Session-bound JWTs, transactional refresh rotation with replay revocation, and trusted-proxy/rate-limit middleware are the most security-critical components in the system.
- **Major risks:**
  - Rolling back the replay-revocation update when returning `ErrRefreshTokenReused` leaves a compromised session active. Mitigation: commit the revocation transaction explicitly before returning the error, and enforce via integration test.
  - Accidentally trusting `X-Forwarded-Proto` or `X-Forwarded-For` from untrusted callers. Mitigation: check `r.RemoteAddr` against parsed `TRUSTED_PROXY_CIDRS` before reading proxy headers.
  - Running destructive integration tests against `splitpay_dev`. Mitigation: hard fail in `testdb_test.go` unless `TEST_DATABASE_URL` is set, distinct from `DATABASE_URL`, and ends with `_test`.
- **Realistic verification effort:** Expect roughly 35–40% of Phase 1 time to go to writing integration tests, verifying replay/logout edge cases with `psql`/`curl`, and reviewing security code line by line.

### 1.10 Engineering Interview Takeaways

- Tradeoff between purely stateless JWTs and `sid`-bound JWTs verified against `auth_sessions` for immediate revocation.
- Why refresh rotation + family revocation rejects a blind replay grace period, and how network-drop failure modes are handled safely.
- Why Argon2id is used for low-entropy passwords while SHA-256 suffices for 256-bit CSPRNG refresh tokens.
- Why `X-Forwarded-Proto` / `X-Forwarded-For` must only be trusted from explicit proxy CIDRs, and why in-memory rate limiters must bound memory.

---

## PHASE 2: Authenticated BNPL Business Logic, Persistence, REST API, and Domain Tests

### 2.1 Exact Scope and Dependencies

- **In scope:** PostgreSQL 18 migration for `purchases` and `installments`, pure Go BNPL schedule math (`America/Chicago` calendar dates `+0/+14/+28/+42`, deterministic remainder distribution), injectable `clock.Clock`, concurrency-safe `Idempotency-Key` purchase creation with canonical payload hash comparison, concurrency-safe `SELECT ... FOR UPDATE` installment payment, ownership-enforced REST endpoints behind `RequireAuth`, cross-user IDOR and concurrency integration tests, and `docs/bnpl-domain.md` + `docs/api.md`.
- **Out of scope:** Any changes inside `mobile/`, real payment rails, card storage, overdue/late-fee workflows, or Swift native modules.
- **Dependencies:** Phase 1 reviewed and committed to Git.

### 2.2 Files and Packages to Create or Modify

- Migrations: `backend/migrations/00002_create_purchases_and_installments.sql`.
- Domain: `backend/internal/domain/purchase.go`, `backend/internal/domain/schedule.go`, `backend/internal/domain/schedule_test.go`.
- Store: `backend/internal/store/postgres/bnpl_store.go`, `backend/internal/store/postgres/bnpl_store_integration_test.go`.
- Service: `backend/internal/service/purchase_service.go`, `backend/internal/service/purchase_service_test.go`.
- HTTP: `backend/internal/httpapi/bnpl_handlers.go`, `backend/internal/httpapi/bnpl_handlers_test.go`, route wiring in `backend/internal/httpapi/server.go`.
- Docs: `docs/bnpl-domain.md`, `docs/api.md`.

### 2.3 Database Migrations

- **`backend/migrations/00002_create_purchases_and_installments.sql`**:
  - `purchases`:
    - `id UUID PRIMARY KEY DEFAULT gen_random_uuid()`
    - `user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE`
    - `merchant_name TEXT NOT NULL CHECK (char_length(btrim(merchant_name)) BETWEEN 1 AND 100)`
    - `amount_cents BIGINT NOT NULL CHECK (amount_cents BETWEEN 100 AND 10000000)`
    - `currency CHAR(3) NOT NULL DEFAULT 'USD' CHECK (currency = 'USD')`
    - `idempotency_key TEXT NULL CHECK (idempotency_key IS NULL OR char_length(idempotency_key) BETWEEN 1 AND 128)`
    - `idempotency_request_hash CHAR(64) NULL CHECK ((idempotency_key IS NULL AND idempotency_request_hash IS NULL) OR (idempotency_key IS NOT NULL AND idempotency_request_hash IS NOT NULL))`
    - `created_at TIMESTAMPTZ NOT NULL DEFAULT now()`
    - Indexes: `INDEX purchases_user_created_idx ON purchases (user_id, created_at DESC)`, `UNIQUE INDEX purchases_user_idempotency_uidx ON purchases (user_id, idempotency_key) WHERE idempotency_key IS NOT NULL`.
  - `CREATE TYPE installment_status AS ENUM ('pending', 'paid');`
  - `installments`:
    - `id UUID PRIMARY KEY DEFAULT gen_random_uuid()`
    - `purchase_id UUID NOT NULL REFERENCES purchases(id) ON DELETE CASCADE`
    - `sequence SMALLINT NOT NULL CHECK (sequence BETWEEN 1 AND 4)`
    - `amount_cents BIGINT NOT NULL CHECK (amount_cents > 0)`
    - `due_date DATE NOT NULL` (`America/Chicago` calendar date)
    - `status installment_status NOT NULL DEFAULT 'pending'`
    - `paid_at TIMESTAMPTZ NULL`
    - Constraints: `UNIQUE (purchase_id, sequence)`, `CHECK ((status = 'paid' AND paid_at IS NOT NULL) OR (status = 'pending' AND paid_at IS NULL))`.
    - Indexes: `INDEX installments_purchase_seq_idx ON installments (purchase_id, sequence)`, `INDEX installments_due_pending_idx ON installments (due_date, sequence) WHERE status = 'pending'`.

### 2.4 API Contract Changes

All routes require `Authorization: Bearer <access_token>` (verified JWT + active `auth_sessions` row) and scope strictly to context `user_id`:

- `GET /api/v1/dashboard`:
  - `200`: `{ "outstanding_balance_cents": 7500, "currency": "USD", "upcoming_installments": [{ "id", "purchase_id", "merchant_name", "sequence", "amount_cents", "due_date", "status" }] }` (next 10 pending installments ordered by `due_date ASC, sequence ASC`).
- `POST /api/v1/purchases`:
  - Optional header: `Idempotency-Key` (`1..128` printable ASCII chars).
  - Request: `{ "merchant_name": "Acme Store", "amount_cents": 10001 }` (rejects unknown fields such as `user_id`).
  - `201 Created`: newly created Purchase Detail with 4 installments.
  - `200 OK`: idempotent replay with matching `Idempotency-Key` and identical canonical payload hash (returns the exact existing purchase + installments).
  - `409 idempotency_conflict`: reused `Idempotency-Key` with a different merchant or amount.
- `GET /api/v1/purchases`:
  - `200`: `{ "purchases": [{ "id", "merchant_name", "amount_cents", "currency", "created_at", "paid_installments_count", "total_installments_count", "remaining_cents" }] }` ordered newest first.
- `GET /api/v1/purchases/{id}`:
  - `200`: Purchase Detail with `installments` ordered `sequence 1..4`.
  - `400` on invalid UUID; `404` if missing or owned by another user.
- `POST /api/v1/installments/{id}/pay`:
  - `200`: updated installment (simulated status transition only, not real payment settlement).
  - `404` if missing or owned by another user; `409 already_paid` if already `paid`.

### 2.5 Detailed Implementation Tasks

- Write `00002_create_purchases_and_installments.sql` with all foreign keys, check constraints, and partial unique idempotency index.
- Implement `domain.BuildInstallmentSchedule` using `America/Chicago` calendar dates via `AddDate(0, 0, offset)` and deterministic `+1` cent distribution across installments `1..rem`.
- Implement `store/postgres/bnpl_store.go`:
  - Concurrency-safe `CreatePurchaseWithInstallments` using `INSERT ... ON CONFLICT (user_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING RETURNING ...` + canonical `idempotency_request_hash` comparison on conflict (with bounded retry if a concurrent winner rolled back).
  - Ownership-filtered `ListPurchasesByUser`, `GetPurchaseByIDForUser`, `GetDashboardForUser`.
  - Concurrency-safe `PayInstallmentForUser` via `SELECT ... FROM installments i JOIN purchases p ON p.id = i.purchase_id WHERE i.id = $1 AND p.user_id = $2 FOR UPDATE`.
- Implement `service/PurchaseService` and `httpapi/bnpl_handlers.go` behind `RequireAuth`.
- Write `docs/bnpl-domain.md` (explicitly documenting that `paid` is a simulated state and **not** evidence of real payment settlement, alongside DST/timezone and remainder rules) and `docs/api.md`.

### 2.6 Automated Tests

- Pure domain unit tests: exact division, remainders 1/2/3, bounds (`100`, `10000000`, invalid `< 100`), sum invariant, UTC-to-Chicago midnight boundary and DST spring-forward/fall-back date tests via `FakeClock`.
- PostgreSQL 18 integration + HTTP tests (`TEST_DATABASE_URL`):
  - Purchase creation inserts 1 purchase + 4 installments atomically; dashboard computes exact pending sum and ordering.
  - **Concurrent idempotency test:** N parallel `POST /api/v1/purchases` with identical `Idempotency-Key` and identical payload -> exactly 1 `purchases` row, 4 `installments` rows, one `201` and `N-1` `200`s returning the same purchase ID.
  - **Idempotency payload-mismatch test:** reuse an existing `Idempotency-Key` with a different `amount_cents` or `merchant_name` -> `409 idempotency_conflict`; no extra purchase created.
  - **Concurrent installment pay test:** N parallel `POST /api/v1/installments/{id}/pay` calls -> exactly one `200` and `N-1` `409 already_paid`.
  - **Cross-user IDOR tests:** User A creates a purchase; User B sees empty `GET /purchases`, `0` on `GET /dashboard`, `404` on `GET /purchases/{A_id}`, and `404` on `POST /installments/{A_inst_id}/pay`; User A's installment remains `pending`.
  - **Payload injection & post-logout tests:** sending `"user_id"` in `POST /purchases` returns `400`; calling BNPL endpoints with a logged-out user's access JWT immediately returns `401`.

### 2.7 Manual Verification Steps

- Run `make migrate-up` against `splitpay_dev` and inspect schema/constraints in `psql`.
- Run two-user `curl` flow: User A creates `$100.01` purchase with `Idempotency-Key` -> replays same key (confirms `200` same ID) -> reuses key with `$100.02` (confirms `409`) -> pays installment 1 -> confirms dashboard drops to `7500` -> User B tries viewing/paying User A's IDs and receives `404`.

### 2.8 Explicit Acceptance Criteria

- `go test -race ./...` passes across all Phase 1 and Phase 2 tests.
- Every BNPL read/mutation enforces `user_id` ownership from verified JWT + active session context.
- Purchase idempotency is concurrency-safe with payload comparison; installment payment is concurrency-safe.
- `docs/bnpl-domain.md` clearly documents simulated vs real payment settlement and timezone conventions; `docs/api.md` matches all implemented endpoints.
- Zero files under `mobile/` modified.
- Manual review completed and Phase 2 committed to Git.

### 2.9 Complexity, Risk Assessment, and Realistic Verification Time

- **Complexity:** Medium. Business math is compact, while concurrency-safe idempotency and IDOR coverage require careful SQL and test design.
- **Major risks:**
  - `ON CONFLICT DO NOTHING` subtle race if a concurrent winning insert rolls back after blocking a follower. Mitigation: bounded retry (max 2 attempts) when post-conflict lookup finds no committed row, verified with concurrent tests.
  - DST off-by-one bug if using `time.Add(14*24*time.Hour)`. Mitigation: `AddDate(0, 0, offsetDays)` tested across DST transition dates.
  - Missing `user_id` filter on a query. Mitigation: mandatory `userID` parameter in every BNPL store method + cross-user tests for every endpoint.
- **Realistic verification effort:** Roughly 30–35% of Phase 2 time goes to concurrency tests, IDOR verification, `psql` constraint checks, and contract review against `docs/api.md`.

### 2.10 Engineering Interview Takeaways

- How PostgreSQL partial unique indexes + `ON CONFLICT DO NOTHING` + canonical request-hash comparison make `Idempotency-Key` safe under concurrency.
- Why `SELECT ... FOR UPDATE` beats application-level read-then-write checks for state transitions.
- Why returning `404` instead of `403` on cross-user UUID access reduces IDOR information leakage.
- Key gaps between a simulated `paid` flag and real BNPL settlement (payment gateway state machines, webhooks, double-entry ledgers, chargebacks).

---

## PHASE 3: React Native Authentication, Essential Unit Tests, and Complete Mobile/API Integration

### 3.1 Exact Scope and Dependencies

- **In scope:** Clean up stray `mobile/splitpay/` duplicate, preserve working Expo SDK 58 + iOS dev client setup, set `android.package` in `mobile/app.json`, add `mobile/.env.example` (no secrets in `EXPO_PUBLIC_*`), install `expo-secure-store` via `npx expo install` and rebuild iOS dev client, build typed API client with in-memory access token + `expo-secure-store` refresh token + single-flight refresh mutex (handling lost-response/replay `401` cleanly with no blind grace period), build Expo Router protected navigation (`(auth)` vs `(app)`), implement all 6 screens (Login, Register, Dashboard, Purchases List, Purchase Detail with simulated-payment disclosure & Pay action, Create Purchase modal with `Idempotency-Key` + duplicate-submit protection) with loading/empty/error/offline states, AND configure Jest (`jest-expo`) to ship **essential mobile unit tests** (token restoration, single-flight refresh, money parsing/formatting, duplicate submission).
- **Out of scope:** Full RNTL screen component test suite, CI workflow, security audit report, Android emulator smoke/release checklist, and root README polish (all in Phase 4).
- **Dependencies:** Phases 1 and 2 reviewed and committed; Go backend running locally against `Postgres.app` 18. Before writing Expo SDK 58 APIs, verify current SDK 58 docs per `mobile/AGENTS.md`.

### 3.2 Files and Packages to Create or Modify

- Remove stray duplicate: `mobile/splitpay/` (after confirming zero references).
- Modify: `mobile/package.json` (`expo-secure-store`, plus Jest unit test deps `jest-expo`, `@types/jest`), `mobile/app.json` (SplitPay display name, `android.package`, preserving working iOS config), create `mobile/.env.example` and `mobile/jest.config.js`.
- Create API & Auth:
  - `mobile/src/api/config.ts` (`EXPO_PUBLIC_API_BASE_URL`, iOS `http://localhost:8080`, Android `http://10.0.2.2:8080`; zero secrets)
  - `mobile/src/api/types.ts`, `mobile/src/api/client.ts` (timeouts, error normalization, offline detection, single-flight refresh mutex), `mobile/src/api/auth.ts`, `mobile/src/api/bnpl.ts`
  - `mobile/src/auth/token-storage.ts` (in-memory access token + `expo-secure-store` refresh token)
  - `mobile/src/auth/auth-context.tsx` (`AuthProvider`: boot hydration, login, register, logout, forced sign-out on `401` refresh failure)
- Create pure helpers & hooks:
  - `mobile/src/lib/money.ts` (strict integer-cent string parser + USD formatter)
  - `mobile/src/lib/date.ts` (calendar `YYYY-MM-DD` formatter without UTC-to-local shift)
  - `mobile/src/lib/idempotency.ts` (per-attempt idempotency key helper)
  - `mobile/src/hooks/use-submit-guard.ts` (reusable duplicate-submission guard)
- Create essential unit tests (moved into Phase 3):
  - `mobile/src/lib/__tests__/money.test.ts`
  - `mobile/src/lib/__tests__/date.test.ts`
  - `mobile/src/api/__tests__/client.test.ts` (single-flight refresh under concurrent `401`s, rotated token persisted before retrying, session-expired clear on `401`)
  - `mobile/src/auth/__tests__/auth-restoration.test.ts` (boot token restoration: valid stored refresh, missing token, expired/revoked refresh clearing `SecureStore`)
  - `mobile/src/hooks/__tests__/use-submit-guard.test.ts` (duplicate submission prevention + stable idempotency key across retry)
- Create components & screens:
  - `mobile/src/components/state-views.tsx`, `mobile/src/components/installment-row.tsx`, `mobile/src/components/purchase-card.tsx`
  - `mobile/src/app/_layout.tsx`, `(auth)/_layout.tsx`, `(auth)/login.tsx`, `(auth)/register.tsx`
  - `mobile/src/app/(app)/_layout.tsx`, `(app)/(tabs)/_layout.tsx`, `(app)/(tabs)/index.tsx`, `(app)/(tabs)/purchases.tsx`, `(app)/purchases/[id].tsx`, `(app)/purchases/new.tsx`

### 3.3 Database Migrations

- None.

### 3.4 API Contract Changes

- None (consumes Phase 1 and Phase 2 contracts verbatim).

### 3.5 Detailed Implementation Tasks

- Install `expo-secure-store` via `npx expo install expo-secure-store` and rebuild the iOS custom development client (`npx expo run:ios`).
- Implement `token-storage.ts` keeping access JWT in memory only and persisting refresh token exclusively in `expo-secure-store`.
- Implement `api/client.ts`:
  - `AbortController` timeout (10s), normalized `ApiError` (`offline`, `timeout`, `unauthorized`, `conflict`, `validation`, `rate_limited`, `server`).
  - Single-flight refresh mutex (`refreshPromise`): concurrent `401` responses coalesce onto one `POST /api/v1/auth/refresh`, persist the rotated refresh token to `expo-secure-store` immediately upon `200`, update in-memory access JWT, and retry each queued caller once; on refresh `401`, clear `SecureStore` + memory and invoke `onSessionExpired`.
- Implement `AuthProvider` boot restoration (holding splash until hydration resolves) and clean logout (calling `/auth/logout` with refresh token best-effort, clearing memory + `SecureStore`, resetting state, redirecting to `(auth)/login`).
- Implement protected Expo Router groups `(auth)` and `(app)` and all 6 cross-platform screens (with clear simulated-payment copy in Create Purchase and Purchase Detail noting no real money is moved).
- Implement `use-submit-guard.ts` + per-form `Idempotency-Key` so double-tapping Create Purchase or Pay Installment cannot fire duplicate requests and retrying after a transient network error reuses the same key safely.
- Set up Jest (`jest-expo`) and write the essential Phase 3 unit tests.

### 3.6 Automated Tests

- `npm test` in `mobile/` passing all Phase 3 essential unit tests:
  - Token restoration on app launch (valid, empty, expired/revoked).
  - Single-flight refresh (5 concurrent `401` calls trigger exactly 1 `/auth/refresh` call; refresh `401` clears credentials).
  - Money parsing/formatting (`"100.01"` -> `10001`, `"0.99"` rejected by min bound, `"10.123"` rejected, no float drift) and calendar date formatting.
  - Duplicate submission guard (concurrent taps fire once; retry retains stable `Idempotency-Key`).
- `npx tsc --noEmit` and `npx expo lint` pass with zero errors.

### 3.7 Manual Verification Steps

- Launch rebuilt iOS dev client (`npx expo run:ios`) against local Go API + `Postgres.app` 18.
- Full user flow: Register -> Dashboard empty state -> Create `$100.01` purchase -> verify `$25.01 / $25.00 / $25.00 / $25.00` and Chicago dates -> Pay installment 1 -> verify Dashboard updates to `$75.00`.
- Force-quit and relaunch -> confirm automatic session restoration via `expo-secure-store` refresh.
- Temporarily set `JWT_ACCESS_TTL=10s`, wait 15s, trigger concurrent fetches -> confirm transparent single-flight refresh succeeds without triggering backend replay revocation.
- Stop Go API -> confirm clear offline/network error UI with working Retry after restart.
- Log out -> confirm redirect to Login, confirm relaunch stays on Login, and confirm the backend session is revoked in `psql`.

### 3.8 Explicit Acceptance Criteria

- Existing Expo SDK 58 iOS custom dev client remains working with `expo-secure-store` linked.
- Essential Phase 3 mobile unit tests (token restoration, single-flight refresh, money parsing, duplicate submission), `npx tsc --noEmit`, and `npx expo lint` all pass.
- All 6 screens work end-to-end with loading, empty, error, offline, and duplicate-submit handling, and clear simulated-payment wording.
- Access tokens never touch disk; refresh tokens live only in `expo-secure-store`; no backend secrets in `EXPO_PUBLIC_*`.
- Manual review completed and Phase 3 committed to Git.

### 3.9 Complexity, Risk Assessment, and Realistic Verification Time

- **Complexity:** High. Combines Expo Router protected navigation, native dev-client rebuild for `expo-secure-store`, single-flight refresh correctness, and Jest setup on Expo SDK 58 + React 19.
- **Major risks:**
  - Native dev build breakage or version mismatch when installing `expo-secure-store`. Mitigation: strictly use `npx expo install` and verify `npx expo run:ios` immediately before building screens.
  - Self-inflicted refresh replay logout from concurrent requests. Mitigation: single-flight mutex unit-tested with 5 parallel `401` calls before manual testing.
  - `new Date("YYYY-MM-DD")` timezone off-by-one bug and JS float parsing bugs (`19.99 * 100 === 1998.9999999999998`). Mitigation: string-splitting parsers covered by unit tests.
- **Realistic verification effort:** Expect 40%+ of Phase 3 time to go to iOS dev-client rebuild/verification, Jest setup, single-flight/expiry testing, and offline/logout edge-case verification.

### 3.10 Engineering Interview Takeaways

- Why access tokens stay in memory while refresh tokens live in Keychain/Keystore (`expo-secure-store`).
- How single-flight refresh prevents clients from tripping server-side refresh-token replay detection, and what happens if a refresh response is dropped in flight.
- Why decimal currency input must be parsed as integer strings and calendar dates formatted without `Date` UTC coercion.
- How Expo Router protected routes + splash-hold hydration avoid auth UI flicker.

---

## PHASE 4: Component Tests, CI Quality Gate, Security & Dependency Review, Reliability, Android Compatibility, and Docs

### 4.1 Exact Scope and Dependencies

- **In scope:** React Native component tests (`@testing-library/react-native`) for Login, Create Purchase, and Purchases/Installment Pay screens (including error and duplicate-submission flows), top-level mobile Error Boundary + backend HTTP/DB timeout audit, minimal GitHub Actions CI quality gate (`.github/workflows/ci.yml`), structured dependency and OWASP security review (`govulncheck`, `npm audit`, manual code/SQL/log/git audit), Android compatibility verification and Google Play/EAS release-prep checklist, complete root `README.md`, `docs/manual-e2e-test.md`, and finalized `docs/security.md` + `docs/architecture.md` (with explicit production-readiness gaps).
- **Out of scope:** Production hosting deployment, real payment integration, App Store/Google Play live submission, or Swift native module (documented as future extension seam).
- **Dependencies:** Phases 1, 2, and 3 reviewed and committed to Git.

### 4.2 Files and Packages to Create or Modify

- CI: `.github/workflows/ci.yml`.
- Mobile tests & reliability:
  - Modify `mobile/package.json` (add `@testing-library/react-native` if not yet installed)
  - `mobile/src/components/error-boundary.tsx` (wired into `mobile/src/app/_layout.tsx`)
  - `mobile/src/app/__tests__/login.test.tsx`
  - `mobile/src/app/__tests__/create-purchase.test.tsx`
  - `mobile/src/app/__tests__/purchases.test.tsx`
- Backend timeout audit: `backend/internal/httpapi/server.go` (verify `ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, `IdleTimeout`) and DB query context timeouts in `backend/internal/store/postgres/`.
- Docs: `README.md`, `docs/manual-e2e-test.md`, updates to `docs/security.md` and `docs/architecture.md`.

### 4.3 Database Migrations

- None.

### 4.4 API Contract Changes

- None (any security-review hardening change must update `docs/api.md` and tests in lockstep).

### 4.5 Detailed Implementation Tasks

- Write React Native component tests with `@testing-library/react-native` covering Login (validation, generic error display, disabled submit while in-flight), Create Purchase (validation, duplicate-submit guard, idempotency key passed, error handling), and Purchases/Installment Detail (loading, empty, pay action, `409`/network error recovery).
- Add top-level `ErrorBoundary` in `mobile/` and audit backend HTTP server & DB query context timeouts.
- Create `.github/workflows/ci.yml` with:
  - **Backend job** (`postgres:18-alpine` service container): `go vet ./...`, `go test -race ./...`, `govulncheck ./...`.
  - **Mobile job**: `npm ci`, `npx tsc --noEmit`, `npx expo lint`, `npm test`, `npm audit --audit-level=high`.
  - **Repo hygiene job**: fail if any `.env` file is tracked in Git.
- Conduct and document a deliberate security & dependency review in `docs/security.md`:
  - Audit every direct dependency in `backend/go.mod` and `mobile/package.json` + review `govulncheck` and `npm audit` output.
  - Manual checklist: zero secrets in Git history or `EXPO_PUBLIC_*`, zero tokens/passwords in logs/URLs, every BNPL SQL query scoped by context `user_id`, active-session `sid` check on every protected route, trusted-proxy-only HTTPS enforcement, bounded rate limiter, no blind replay grace period.
- Perform Android compatibility verification & release-prep audit:
  - Run `npx expo-doctor`; confirm `android.package`, adaptive icons, `10.0.2.2` dev API host, safe-area/keyboard behavior, `expo-secure-store` Keystore usage, and no cleartext traffic in release builds.
  - Run `npx expo run:android` if Android SDK/emulator is installed locally; otherwise explicitly document Android emulator testing as pending in `README.md` and `docs/architecture.md`.
- Write root `README.md` (clear local `Postgres.app` 18 + optional Docker Postgres 18 instructions, Go API setup, iOS dev build, Android path, test commands) and `docs/manual-e2e-test.md`.

### 4.6 Automated Tests

- Backend: `go vet ./...`, `go test -race -v ./...`, `govulncheck ./...`.
- Mobile: `npm test` (Phase 3 unit tests + Phase 4 component tests), `npx tsc --noEmit`, `npx expo lint`, `npx expo-doctor`, `npm audit --audit-level=high`.
- CI workflow validated against the exact same commands locally (and on push if remote is configured).

### 4.7 Manual Verification Steps

- Execute the complete `docs/manual-e2e-test.md` runbook from a clean `splitpay_dev` database:
  1. Register User A -> create `$100.01` purchase -> verify 4 installments -> pay installment 1 -> verify dashboard drops to `$75.00`.
  2. Force-quit & reopen -> confirm session restoration.
  3. Trigger access token expiry -> confirm seamless single-flight refresh.
  4. Simulate offline mode -> confirm offline/error UI and retry recovery.
  5. Double-tap Create Purchase and Pay Installment -> verify no duplicate purchase and consistent installment state.
  6. Log out -> verify previously issued access JWT is immediately rejected (`401`) -> register User B -> confirm zero cross-user data visibility.
- Inspect `git log --stat` and `git ls-files` to verify zero secrets or `.env` files committed.

### 4.8 Explicit Acceptance Criteria

- All backend and mobile automated tests, linters, typechecks, and vulnerability checks pass.
- Minimal CI workflow (`.github/workflows/ci.yml`) is committed and matches local verification commands.
- Security & dependency review findings and explicit production-readiness gaps are honestly documented in `docs/security.md` and `docs/architecture.md` (no false production-readiness claims).
- `README.md` and `docs/manual-e2e-test.md` are complete and verified end-to-end.
- Android compatibility checklist is verified and documented.
- Manual review completed and Phase 4 committed to Git.

### 4.9 Complexity, Risk Assessment, and Realistic Verification Time

- **Complexity:** Medium. Component testing with Expo Router mocks and honest security auditing take disciplined attention even though feature work is complete.
- **Major risks:**
  - Treating green automated tests as proof of security. Mitigation: manual code/SQL/log/dependency walkthrough recorded in `docs/security.md`.
  - Flaky or overly mocked React Native component tests that hide real regressions. Mitigation: test user-visible behavior and real client/formatter modules rather than mocking away core logic.
  - `npm audit` or `govulncheck` surfacing transitive vulnerabilities late. Mitigation: triage explicitly in `docs/security.md` (fix direct issues, document any unavoidable upstream SDK transitive advisories rather than hiding them).
- **Realistic verification effort:** Expect 50%+ of Phase 4 time to go to writing meaningful component tests, running the full E2E manual script, executing the security/dependency audit, and polishing clear documentation.

### 4.10 Engineering Interview Takeaways

- Why automated tests are necessary but not sufficient for security, and how to run a structured OWASP API + Mobile review.
- How minimal CI gates (`go test -race`, `govulncheck`, `tsc`, `expo lint`, `jest`, `npm audit`) catch regressions early without heavy DevOps bloat.
- How to communicate **production-readiness gaps** transparently and concretely in a senior/mid-level fintech engineering interview.
