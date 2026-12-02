# SplitPay BNPL Domain Rules

> Phase 2 domain documentation for the educational BNPL simulator.  
> Companion: [`architecture.md`](./architecture.md), [`api.md`](./api.md).

## Simulated payment boundary

An installment `status = paid` is a **simulated database state transition only**. It is **not** evidence of real payment settlement, card authorization/capture, ACH debit, funds availability, bank clearing, chargebacks, or double-entry ledger posting. No card numbers, bank accounts, or real money enter the system.

## Monetary representation

- Currency is fixed to `USD`.
- Amounts are integer cents (`int64` / PostgreSQL `BIGINT`). Never use floating-point monetary arithmetic.
- Purchase bounds: `100` … `10_000_000` cents (`$1.00` … `$100,000.00`).

## Installment schedule

Each purchase creates **exactly four** installments:

| Sequence | Calendar-day offset (APP_TIMEZONE) |
|----------|-------------------------------------|
| 1 | +0 |
| 2 | +14 |
| 3 | +28 |
| 4 | +42 |

### Timezone and DST

- Due dates use `APP_TIMEZONE` (default `America/Chicago`).
- Compute from `now.In(loc)`, take the local calendar day via `time.Date(y, m, d, 0, 0, 0, 0, loc)`, then `AddDate(0, 0, offsetDays)`.
- **Never** use `14 * 24 * time.Hour` (DST drift).
- Persist as PostgreSQL `DATE`; serialize as `YYYY-MM-DD`. Timestamps (`created_at`, `paid_at`) are UTC `TIMESTAMPTZ` / RFC3339.

### Cent remainder distribution

```text
base = amountCents / 4
rem  = amountCents % 4
```

Installments `1..rem` receive `base + 1`; the rest receive `base`.

Examples:

- `10001` → `2501, 2500, 2500, 2500`
- `10003` → `2501, 2501, 2501, 2500`

**Invariant:** the four amounts always sum exactly to `amountCents`.

## Ownership and IDOR

- Every purchase belongs to `user_id` from the verified JWT + active session (`RequireAuth`).
- Every SQL read/mutation filters by that `user_id` (installments join through `purchases`).
- Cross-user access returns `404 not_found` (not `403`) to avoid UUID existence leaks.
- Request JSON uses `DisallowUnknownFields()`; clients cannot inject `user_id`.

## Purchase idempotency

### Header and hash

- Optional `Idempotency-Key` header: `1..128` printable ASCII characters without whitespace.
- Canonical request hash:

```text
SHA-256(hex) of: trimmed_merchant_name + "\x00" + decimal_amount_cents + "\x00USD"
```

Stored as `idempotency_request_hash` with the key under partial unique index `(user_id, idempotency_key) WHERE idempotency_key IS NOT NULL`.

### Isolation and concurrency

- PostgreSQL default **READ COMMITTED** (no raised isolation level).
- Create path inserts the purchase **and** all four installments in **one transaction**. A committed purchase never exists without a complete schedule.
- Keyed create uses:

```sql
INSERT ... ON CONFLICT (user_id, idempotency_key) WHERE idempotency_key IS NOT NULL
DO NOTHING RETURNING ...
```

Behavior:

| Outcome | HTTP |
|---------|------|
| Insert winner commits purchase + 4 installments | `201 Created` |
| Same key + matching hash (replay / concurrent loser) | `200 OK` with original purchase + installments |
| Same key + different merchant/amount hash | `409 idempotency_conflict` |
| Concurrent winner rolls back before commit; follower finds no row | Bounded retry (max **3** attempts total) |

**Why bounded retry is correct:** under READ COMMITTED, `ON CONFLICT DO NOTHING` can observe an uncommitted conflicting insert. If that winner rolls back, the follower’s first attempt already took the conflict path and a SELECT finds nothing. Up to two additional insert attempts cover that transient window. After a winner commits, later attempts always hit the committed lookup (`200`/`409`) and cannot multiply rows.

**Exhausted retries:** if three attempts neither insert nor find a committed purchase, return an internal error (`500`). No partial rows remain. This path is expected only under extreme abort/contention.

### Phase 3 client contract

When the mobile client retries the **same logical** create-purchase attempt after a transient network/timeout failure, it **must reuse the same `Idempotency-Key`** so the API returns the original purchase (`200`) instead of creating a duplicate. (Mobile implementation is Phase 3.)

## Installment payment concurrency

```sql
SELECT ... FROM installments i
JOIN purchases p ON p.id = i.purchase_id
WHERE i.id = $1 AND p.user_id = $2
FOR UPDATE OF i
```

- Ownership filter stays in SQL.
- Only the installment row is locked (`FOR UPDATE OF i`); commit immediately after the status update.
- Concurrent pays: exactly one `pending` → `paid` (`200`); others observe `paid` and get `409 already_paid`.

## Dashboard semantics (MVP)

- `outstanding_balance_cents`: sum of **all** pending installment amounts for the user (past-due and future-due).
- `upcoming_installments`: next 10 rows with `status = pending`, ordered by `due_date ASC, sequence ASC`, **including past-due pending** installments.
- “Upcoming” means next pending obligations by due date, **not** “strictly future-dated.”
- No late fees, overdue statuses, or collections workflows in Phase 2.
