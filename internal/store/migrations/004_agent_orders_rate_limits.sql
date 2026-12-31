-- Who the food is for. Orders from an agent all belong to one account, so the
-- account's name does not say.
ALTER TABLE orders ADD COLUMN customer_name text NOT NULL DEFAULT '';

-- The account that owns orders placed by an agent. Its password hash matches no
-- password, so nobody can sign in as it.
INSERT INTO users (email, name, password_hash, role)
VALUES ('agent@agent.invalid', 'Ordering agent', '', 'customer');

-- A priced list of dishes an agent read out to a customer. It becomes at most one order.
CREATE TABLE quotes (
    id            text PRIMARY KEY,
    restaurant_id bigint NOT NULL REFERENCES restaurants (id) ON DELETE CASCADE,
    menu_item_ids bigint[] NOT NULL,
    quantities    int[] NOT NULL,
    total_cents   bigint NOT NULL,
    expires_at    timestamptz NOT NULL
);
CREATE INDEX ON quotes (expires_at);

CREATE TABLE rate_limits (
    key      text PRIMARY KEY,
    attempts int NOT NULL,
    reset_at timestamptz NOT NULL
);
CREATE INDEX ON rate_limits (reset_at);
