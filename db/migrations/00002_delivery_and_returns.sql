-- +goose Up
ALTER TABLE seller_orders DROP CONSTRAINT seller_orders_status_check,
    ADD CONSTRAINT seller_orders_status_check CHECK (status IN ('pending', 'confirmed', 'preparing', 'shipped', 'delivered', 'canceled')),
    -- 発送の様子の写し。fulfillment のイベントで更新する
    ADD COLUMN carrier_name    text NOT NULL DEFAULT '',
    ADD COLUMN tracking_number text NOT NULL DEFAULT '',
    ADD COLUMN tracking_url    text NOT NULL DEFAULT '',
    -- 送り状が決まった時刻。遅れて届いた古い送り状で上書きしないために使う
    ADD COLUMN tracked_at      timestamptz,
    ADD COLUMN shipped_at      timestamptz,
    ADD COLUMN delivered_at    timestamptz;

CREATE TABLE returns (
    id              uuid PRIMARY KEY,
    seller_order_id uuid NOT NULL REFERENCES seller_orders,
    shop_id         text NOT NULL,
    idempotency_key text NOT NULL,
    status          text NOT NULL CHECK (status IN ('requested', 'approved', 'rejected', 'refunding', 'refunded', 'not_accepted')),
    reason          text NOT NULL,
    detail          text NOT NULL,
    lines           jsonb NOT NULL,
    shop_note       text NOT NULL DEFAULT '',
    refund_yen      bigint NOT NULL DEFAULT 0 CHECK (refund_yen >= 0),
    requested_at    timestamptz NOT NULL,
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (seller_order_id, idempotency_key)
);
CREATE INDEX returns_shop ON returns (shop_id, id DESC);
-- 同時に進められる返品は、1つの店舗別注文で1件
CREATE UNIQUE INDEX returns_open ON returns (seller_order_id) WHERE status IN ('requested', 'approved');

-- +goose Down
DROP TABLE returns;
ALTER TABLE seller_orders DROP COLUMN carrier_name, DROP COLUMN tracking_number, DROP COLUMN tracking_url,
    DROP COLUMN tracked_at, DROP COLUMN shipped_at, DROP COLUMN delivered_at,
    DROP CONSTRAINT seller_orders_status_check,
    ADD CONSTRAINT seller_orders_status_check CHECK (status IN ('pending', 'confirmed', 'canceled'));
