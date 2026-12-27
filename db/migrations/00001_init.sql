-- +goose Up
CREATE TABLE cart_items (
    buyer    text NOT NULL,
    sku_id   uuid NOT NULL,
    quantity bigint NOT NULL CHECK (quantity > 0),
    added_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (buyer, sku_id)
);

CREATE TABLE orders (
    id                   uuid PRIMARY KEY,
    number               text NOT NULL UNIQUE,
    buyer                text NOT NULL,
    idempotency_key      text NOT NULL,
    request_hash         text NOT NULL,
    status               text NOT NULL CHECK (status IN ('awaiting_payment', 'confirmed', 'failed')),
    failure_reason       text NOT NULL DEFAULT '',
    total_yen            bigint NOT NULL CHECK (total_yen > 0),
    -- 個人情報。イベントや記録には入れない
    shipping_address     jsonb NOT NULL,
    placed_at            timestamptz NOT NULL,

    -- 以下は支払いを進めるために使う
    payment_method_token text NOT NULL,
    return_url           text NOT NULL,
    reservation_id       text NOT NULL DEFAULT '',
    reservation_round    integer NOT NULL DEFAULT 0,
    payment_id           text NOT NULL DEFAULT '',
    action_url           text NOT NULL DEFAULT '',
    expires_at           timestamptz NOT NULL,
    claimed_until        timestamptz NOT NULL DEFAULT 'epoch',
    next_check_at        timestamptz NOT NULL,
    attempts             integer NOT NULL DEFAULT 0,
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (buyer, idempotency_key)
);
CREATE INDEX orders_buyer ON orders (buyer, id DESC);
CREATE INDEX orders_due ON orders (next_check_at) WHERE status = 'awaiting_payment';

CREATE TABLE seller_orders (
    id               uuid PRIMARY KEY,
    order_id         uuid NOT NULL REFERENCES orders,
    shop_id          text NOT NULL,
    shop_name        text NOT NULL,
    status           text NOT NULL CHECK (status IN ('pending', 'confirmed', 'canceled')),
    items_total_yen  bigint NOT NULL,
    shipping_fee_yen bigint NOT NULL,
    total_yen        bigint NOT NULL,
    taxes            jsonb NOT NULL,
    canceled_by      text NOT NULL DEFAULT '',
    cancel_reason    text NOT NULL DEFAULT '',
    refunded_yen     bigint NOT NULL DEFAULT 0 CHECK (refunded_yen BETWEEN 0 AND total_yen),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CHECK (total_yen = items_total_yen + shipping_fee_yen)
);
CREATE INDEX seller_orders_order ON seller_orders (order_id);
CREATE INDEX seller_orders_shop ON seller_orders (shop_id, id DESC);

-- 注文したときの内容の写し。後から変えない。
CREATE TABLE order_lines (
    seller_order_id uuid NOT NULL REFERENCES seller_orders,
    position        integer NOT NULL,
    sku_id          uuid NOT NULL,
    product_id      uuid NOT NULL,
    product_name    text NOT NULL,
    sku_name        text NOT NULL,
    image_url       text NOT NULL,
    unit_price_yen  bigint NOT NULL,
    quantity        bigint NOT NULL CHECK (quantity > 0),
    tax_category    text NOT NULL,
    PRIMARY KEY (seller_order_id, position)
);

-- +goose Down
DROP TABLE order_lines, seller_orders, orders, cart_items;
