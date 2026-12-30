-- +goose Up
-- 運営が、届け先の電話番号で注文を探す
CREATE INDEX orders_phone ON orders ((shipping_address->>'phone'), id DESC);

-- +goose Down
DROP INDEX orders_phone;
