-- +goose Up
-- +goose StatementBegin
CREATE TABLE purchases (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    merchant_name TEXT NOT NULL,
    amount_cents BIGINT NOT NULL,
    currency CHAR(3) NOT NULL DEFAULT 'USD',
    idempotency_key TEXT NULL,
    idempotency_request_hash CHAR(64) NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT purchases_merchant_name_chk CHECK (char_length(btrim(merchant_name)) BETWEEN 1 AND 100),
    CONSTRAINT purchases_amount_cents_chk CHECK (amount_cents BETWEEN 100 AND 10000000),
    CONSTRAINT purchases_currency_chk CHECK (currency = 'USD'),
    CONSTRAINT purchases_idempotency_key_chk CHECK (
        idempotency_key IS NULL OR char_length(idempotency_key) BETWEEN 1 AND 128
    ),
    CONSTRAINT purchases_idempotency_pair_chk CHECK (
        (idempotency_key IS NULL AND idempotency_request_hash IS NULL)
        OR (idempotency_key IS NOT NULL AND idempotency_request_hash IS NOT NULL)
    )
);

CREATE INDEX purchases_user_created_idx
    ON purchases (user_id, created_at DESC);

CREATE UNIQUE INDEX purchases_user_idempotency_uidx
    ON purchases (user_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;

CREATE TYPE installment_status AS ENUM ('pending', 'paid');

CREATE TABLE installments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    purchase_id UUID NOT NULL REFERENCES purchases(id) ON DELETE CASCADE,
    sequence SMALLINT NOT NULL,
    amount_cents BIGINT NOT NULL,
    due_date DATE NOT NULL,
    status installment_status NOT NULL DEFAULT 'pending',
    paid_at TIMESTAMPTZ NULL,
    CONSTRAINT installments_sequence_chk CHECK (sequence BETWEEN 1 AND 4),
    CONSTRAINT installments_amount_cents_chk CHECK (amount_cents > 0),
    CONSTRAINT installments_purchase_sequence_uidx UNIQUE (purchase_id, sequence),
    CONSTRAINT installments_status_paid_at_chk CHECK (
        (status = 'paid' AND paid_at IS NOT NULL)
        OR (status = 'pending' AND paid_at IS NULL)
    )
);

CREATE INDEX installments_purchase_seq_idx
    ON installments (purchase_id, sequence);

CREATE INDEX installments_due_pending_idx
    ON installments (due_date, sequence)
    WHERE status = 'pending';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS installments;
DROP TABLE IF EXISTS purchases;
DROP TYPE IF EXISTS installment_status;
-- +goose StatementEnd
