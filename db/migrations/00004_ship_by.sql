-- +goose Up
-- 注文したときに店舗が約束した、発送の期限。日本時間の YYYY-MM-DD。約束がなければ空
ALTER TABLE seller_orders ADD COLUMN ship_by text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE seller_orders DROP COLUMN ship_by;
