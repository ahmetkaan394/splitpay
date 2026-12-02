# SplitPay

SplitPay is a production-oriented **educational Buy Now Pay Later (BNPL) simulator** built with a Go monolith, PostgreSQL 18, and an Expo SDK 58 React Native client (`mobile/`).

> **Current status:** Phase 1 complete (Go/PostgreSQL 18 foundation and secure authentication). `mobile/` has not been modified yet and BNPL endpoints arrive in Phase 2. See [docs/architecture.md](./docs/architecture.md), [docs/implementation-plan.md](./docs/implementation-plan.md), and [docs/security.md](./docs/security.md).

---

## Prerequisites

- Go `1.27+`
- PostgreSQL `18` (`Postgres.app` 18 locally on port `5432`, or Docker for the optional isolated test container on port `5433`)
- `psql` and `curl`

---

## Phase 1 Quickstart (Backend + PostgreSQL 18)

### 1. Create Local PostgreSQL 18 Databases

Using local `Postgres.app` 18:

```bash
createdb splitpay_dev
createdb splitpay_test
```

Optional: run an isolated PostgreSQL 18 test database via Docker (listens on host port `5433` so it never collides with `Postgres.app` on `5432`):

```bash
docker compose up -d postgres-test
```

### 2. Configure `backend/.env`

Copy the example environment file and generate a random 32-byte base64 JWT signing key:

```bash
cp backend/.env.example backend/.env
openssl rand -base64 32
```

Edit `backend/.env` and replace `REPLACE_WITH_BASE64_32_BYTE_RANDOM_SECRET` in `JWT_SIGNING_KEYS` with the generated value:

```dotenv
JWT_SIGNING_KEYS=k1:<generated-base64-secret>
JWT_ACTIVE_KID=k1
DATABASE_URL=postgres://localhost:5432/splitpay_dev?sslmode=disable
TEST_DATABASE_URL=postgres://localhost:5432/splitpay_test?sslmode=disable
```

Never commit `backend/.env` or real signing keys to Git.

### 3. Run SQL Migrations

Migrations are embedded in the Go binary using `goose/v3` (no separate CLI installation required):

```bash
cd backend
make migrate-up
make migrate-status
```

### 4. Start the API Server

```bash
cd backend
make run
```

The server listens on `http://localhost:8080` by default and handles `SIGINT`/`SIGTERM` with a graceful 10-second shutdown.

---

## Running Tests

Integration tests enforce strict safety guardrails: they read **only** `TEST_DATABASE_URL`, refuse to run if `TEST_DATABASE_URL` matches `DATABASE_URL`, and require the target database name to end with `_test`.

```bash
cd backend

# Static analysis
make vet

# Unit tests only (no DB required)
make test-unit

# Full unit + PostgreSQL 18 integration suite with race detector
make test
```

Or directly with `go test`:

```bash
cd backend
TEST_DATABASE_URL="postgres://localhost:5432/splitpay_test?sslmode=disable" go test -race -v ./...
```

---

## Phase 1 `curl` Verification Walkthrough

With `make run` running on `http://localhost:8080`:

```bash
# 1. Health check
curl -i http://localhost:8080/health

# 2. Register a new account (save access_token and refresh_token from output)
curl -i -X POST http://localhost:8080/api/v1/auth/register \
  -H "Content-Type: application/json" \
  -d '{"email":"demo@example.com","password":"Strong-Password-2026!"}'

# 3. Fetch authenticated profile
curl -i http://localhost:8080/api/v1/auth/me \
  -H "Authorization: Bearer <ACCESS_TOKEN>"

# 4. Rotate refresh token (T1 -> T2)
curl -i -X POST http://localhost:8080/api/v1/auth/refresh \
  -H "Content-Type: application/json" \
  -d '{"refresh_token":"<T1_REFRESH_TOKEN>"}'

# 5. Replay old T1 -> 401 and revokes entire session family (both T2 and existing access JWT now return 401)
curl -i -X POST http://localhost:8080/api/v1/auth/refresh \
  -H "Content-Type: application/json" \
  -d '{"refresh_token":"<T1_REFRESH_TOKEN>"}'

# 6. Login again
curl -i -X POST http://localhost:8080/api/v1/auth/login \
  -H "Content-Type: application/json" \
  -d '{"email":"demo@example.com","password":"Strong-Password-2026!"}'

# 7. Logout (204 No Content) -> immediately revokes already-issued access JWT on /api/v1/auth/me
curl -i -X POST http://localhost:8080/api/v1/auth/logout \
  -H "Content-Type: application/json" \
  -d '{"refresh_token":"<NEW_REFRESH_TOKEN>"}'
```
