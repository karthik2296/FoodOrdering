-- Tax is in basis points: 825 is 8.25%.
ALTER TABLE restaurants ADD COLUMN tax_rate_bps int NOT NULL DEFAULT 0
    CHECK (tax_rate_bps BETWEEN 0 AND 10000);

ALTER TABLE orders
    ADD COLUMN tax_cents bigint NOT NULL DEFAULT 0,
    ADD COLUMN idempotency_key text,
    ADD COLUMN request_hash bytea,
    ADD CONSTRAINT orders_totals_check CHECK (
        subtotal_cents >= 0 AND delivery_fee_cents >= 0 AND tax_cents >= 0
        AND total_cents = subtotal_cents + delivery_fee_cents + tax_cents),
    ADD CONSTRAINT orders_idempotency_key UNIQUE (customer_id, idempotency_key);

ALTER TABLE order_items ADD CONSTRAINT order_items_amounts_check CHECK (price_cents >= 0 AND quantity > 0);

DROP INDEX orders_customer_id_idx;
CREATE INDEX orders_customer_newest_idx ON orders (customer_id, id DESC);
CREATE INDEX orders_restaurant_newest_idx ON orders (restaurant_id, id DESC);

-- Only a hash of each login token is stored, so a leaked table grants no access.
CREATE TABLE sessions (
    token_hash bytea PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);
CREATE INDEX ON sessions (user_id);
