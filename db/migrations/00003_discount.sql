-- +goose Up
ALTER TABLE orders
    ADD COLUMN coupon_code text NOT NULL DEFAULT '',
    ADD COLUMN coupon_name text NOT NULL DEFAULT '';

-- total_yen は店舗の売上。モールが負担する値引きとポイントは引かない。orders の total_yen は、それも引いたカードの支払額
ALTER TABLE seller_orders
    ADD COLUMN discount_yen      bigint NOT NULL DEFAULT 0 CHECK (discount_yen BETWEEN 0 AND items_total_yen),
    ADD COLUMN mall_discount_yen bigint NOT NULL DEFAULT 0 CHECK (mall_discount_yen >= 0),
    ADD COLUMN points            bigint NOT NULL DEFAULT 0 CHECK (points >= 0),
    DROP CONSTRAINT seller_orders_check1,
    ADD CONSTRAINT seller_orders_total CHECK (total_yen = items_total_yen + shipping_fee_yen - discount_yen),
    ADD CONSTRAINT seller_orders_charge CHECK (mall_discount_yen + points <= total_yen);

ALTER TABLE order_lines ADD COLUMN discount_yen bigint NOT NULL DEFAULT 0;

ALTER TABLE returns
    ADD COLUMN refund_points     bigint NOT NULL DEFAULT 0 CHECK (refund_points >= 0),
    ADD COLUMN mall_discount_yen bigint NOT NULL DEFAULT 0 CHECK (mall_discount_yen >= 0);

-- +goose Down
ALTER TABLE returns DROP COLUMN refund_points, DROP COLUMN mall_discount_yen;
ALTER TABLE order_lines DROP COLUMN discount_yen;
ALTER TABLE seller_orders DROP CONSTRAINT seller_orders_total, DROP CONSTRAINT seller_orders_charge,
    DROP COLUMN discount_yen, DROP COLUMN mall_discount_yen, DROP COLUMN points,
    ADD CONSTRAINT seller_orders_check1 CHECK (total_yen = items_total_yen + shipping_fee_yen);
ALTER TABLE orders DROP COLUMN coupon_code, DROP COLUMN coupon_name;
