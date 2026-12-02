# SplitPay REST API

Base URL (local): `http://localhost:8080`

Standard error envelope:

```json
{
  "error": {
    "code": "validation_error",
    "message": "Human-readable message",
    "request_id": "uuid"
  }
}
```

Protected routes require `Authorization: Bearer <access_token>` and an active `auth_sessions` row for the JWT `sid`.

---

## Health

### `GET /health`

- `200` `{ "status": "ok" }` when the database pings successfully.
- `503` `service_unavailable` when the database is unreachable (no internal details).

---

## Auth (Phase 1)

### `POST /api/v1/auth/register`

Request:

```json
{ "email": "user@example.com", "password": "at-least-12-chars" }
```

- `201` `{ "user": { "id", "email", "created_at" }, "tokens": { "access_token", "token_type": "Bearer", "expires_in", "refresh_token" } }`
- `409` `registration_failed` (generic; duplicate email)
- `400` `validation_error` / `invalid_request`

### `POST /api/v1/auth/login`

- `200` same `{ "user", "tokens" }` shape as register
- `401` `invalid_credentials` (`"Invalid email or password"`)

### `POST /api/v1/auth/refresh`

Request: `{ "refresh_token": "..." }`

- `200` `{ "tokens": { ... } }` with rotated refresh token
- `401` `invalid_refresh_token` (including replay → session family revoked)

### `POST /api/v1/auth/logout`

Request: `{ "refresh_token": "..." }`

- `204` No Content (idempotent); immediately invalidates `sid`-bound access JWTs

### `GET /api/v1/auth/me` (protected)

- `200` `{ "id", "email", "created_at" }`
- `401` `unauthorized`

---

## BNPL (Phase 2, all protected)

### `GET /api/v1/dashboard`

Returns outstanding pending balance and the next pending installments.

```json
{
  "outstanding_balance_cents": 7500,
  "currency": "USD",
  "upcoming_installments": [
    {
      "id": "uuid",
      "purchase_id": "uuid",
      "merchant_name": "Acme Store",
      "sequence": 2,
      "amount_cents": 2500,
      "due_date": "2026-12-15",
      "status": "pending"
    }
  ]
}
```

**Semantics:**

- `outstanding_balance_cents` sums **all** pending installments for the authenticated user (includes past-due and future-due).
- `upcoming_installments` is the next 10 pending rows ordered by `due_date ASC, sequence ASC`, **including past-due pending** installments. There is no separate overdue status in this MVP.

### `POST /api/v1/purchases`

Optional header: `Idempotency-Key: <1..128 printable ASCII without whitespace>`

Request:

```json
{ "merchant_name": "Acme Store", "amount_cents": 10001 }
```

Unknown fields (including `user_id`) are rejected with `400 invalid_request`.

Responses:

- `201 Created` — new purchase detail with exactly four installments
- `200 OK` — idempotent replay with the same key and matching canonical payload hash; returns the original purchase + installments
- `409 idempotency_conflict` — same key with a different merchant/amount payload
- `400 validation_error` — invalid merchant, amount, or key

Purchase detail shape:

```json
{
  "id": "uuid",
  "merchant_name": "Acme Store",
  "amount_cents": 10001,
  "currency": "USD",
  "created_at": "2026-12-01T15:00:00Z",
  "installments": [
    {
      "id": "uuid",
      "purchase_id": "uuid",
      "sequence": 1,
      "amount_cents": 2501,
      "due_date": "2026-12-01",
      "status": "pending",
      "paid_at": null
    }
  ]
}
```

Installment amounts always sum to `amount_cents`. Due dates are America/Chicago calendar dates at offsets +0/+14/+28/+42.

**Phase 3 client note:** when retrying the same logical create after a transient failure, reuse the same `Idempotency-Key`.

### `GET /api/v1/purchases`

```json
{
  "purchases": [
    {
      "id": "uuid",
      "merchant_name": "Acme Store",
      "amount_cents": 10001,
      "currency": "USD",
      "created_at": "2026-12-01T15:00:00Z",
      "paid_installments_count": 1,
      "total_installments_count": 4,
      "remaining_cents": 7500
    }
  ]
}
```

Ordered newest first. Scoped to the authenticated user.

### `GET /api/v1/purchases/{id}`

- `200` purchase detail (as above)
- `400` invalid UUID
- `404` `not_found` if missing or owned by another user

### `POST /api/v1/installments/{id}/pay`

Simulated status transition only (not real settlement).

- `200` updated installment (`status: "paid"`, `paid_at` RFC3339)
- `404` `not_found` if missing or not owned by the caller
- `409` `already_paid` if already paid
- `400` invalid UUID

Concurrent pay requests yield exactly one successful `200` and `409 already_paid` for the rest.

---

## Common error codes

| Code | Typical status | Meaning |
|------|----------------|---------|
| `validation_error` | 400 | Domain validation failure |
| `invalid_request` | 400 | Malformed JSON / unknown fields |
| `unauthorized` | 401 | Missing/invalid/revoked access |
| `invalid_credentials` | 401 | Login failure |
| `invalid_refresh_token` | 401 | Refresh failure / replay |
| `not_found` | 404 | Missing or cross-user resource |
| `idempotency_conflict` | 409 | Idempotency-Key payload mismatch |
| `already_paid` | 409 | Installment already paid |
| `registration_failed` | 409 | Generic registration failure |
| `rate_limited` | 429 | Auth endpoint rate limit |
| `https_required` | 403 | Non-local HTTPS policy |
| `internal_error` | 500 | Unexpected server error |
| `service_unavailable` | 503 | Health DB failure |
