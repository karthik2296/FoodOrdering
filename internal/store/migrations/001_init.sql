-- All money is stored as integer minor units (cents, paise) to avoid rounding errors.

CREATE TABLE users (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email         text NOT NULL UNIQUE,
    name          text NOT NULL,
    password_hash text NOT NULL,
    role          text NOT NULL CHECK (role IN ('customer', 'owner', 'driver', 'admin')),
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE restaurants (
    id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id           bigint NOT NULL REFERENCES users (id),
    name               text NOT NULL,
    cuisine            text NOT NULL,
    address            text NOT NULL,
    delivery_fee_cents bigint NOT NULL DEFAULT 0 CHECK (delivery_fee_cents >= 0),
    min_order_cents    bigint NOT NULL DEFAULT 0 CHECK (min_order_cents >= 0),
    is_open            boolean NOT NULL DEFAULT false,
    created_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON restaurants (owner_id);

CREATE TABLE menu_items (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    restaurant_id bigint NOT NULL REFERENCES restaurants (id) ON DELETE CASCADE,
    name          text NOT NULL,
    description   text NOT NULL DEFAULT '',
    category      text NOT NULL DEFAULT '',
    price_cents   bigint NOT NULL CHECK (price_cents >= 0),
    is_available  boolean NOT NULL DEFAULT true
);
CREATE INDEX ON menu_items (restaurant_id);

-- A cart is simply a user's cart_items. The store keeps them to one restaurant.
CREATE TABLE cart_items (
    user_id      bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    menu_item_id bigint NOT NULL REFERENCES menu_items (id) ON DELETE CASCADE,
    quantity     int NOT NULL CHECK (quantity BETWEEN 1 AND 99),
    PRIMARY KEY (user_id, menu_item_id)
);
CREATE INDEX ON cart_items (menu_item_id);

CREATE TABLE orders (
    id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    customer_id        bigint NOT NULL REFERENCES users (id),
    restaurant_id      bigint NOT NULL REFERENCES restaurants (id),
    driver_id          bigint REFERENCES users (id),
    status             text NOT NULL DEFAULT 'placed' CHECK (status IN
        ('placed', 'accepted', 'preparing', 'ready', 'out_for_delivery', 'delivered', 'rejected', 'cancelled')),
    delivery_address   text NOT NULL,
    phone              text NOT NULL,
    notes              text NOT NULL DEFAULT '',
    subtotal_cents     bigint NOT NULL,
    delivery_fee_cents bigint NOT NULL,
    total_cents        bigint NOT NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON orders (customer_id);
CREATE INDEX ON orders (restaurant_id, status);
CREATE INDEX ON orders (driver_id);

-- Name and price are copied so later menu edits never change a past order.
CREATE TABLE order_items (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id     bigint NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    menu_item_id bigint REFERENCES menu_items (id) ON DELETE SET NULL,
    name         text NOT NULL,
    price_cents  bigint NOT NULL,
    quantity     int NOT NULL
);
CREATE INDEX ON order_items (order_id);
CREATE INDEX ON order_items (menu_item_id);

CREATE TABLE order_events (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id   bigint NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    status     text NOT NULL,
    actor_id   bigint NOT NULL REFERENCES users (id),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON order_events (order_id);
