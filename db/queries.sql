-- お客さまが使う問い合わせは buyer で、店舗が使う問い合わせは shop_id で必ず絞る。

-- name: ListCart :many
SELECT sku_id, quantity, customizations FROM cart_items WHERE buyer = $1 ORDER BY added_at, sku_id;

-- name: UpsertCartItem :exec
INSERT INTO cart_items (buyer, sku_id, quantity, customizations) VALUES ($1, $2, $3, $4)
ON CONFLICT (buyer, sku_id) DO UPDATE SET quantity = EXCLUDED.quantity, customizations = EXCLUDED.customizations;

-- name: DeleteCartItems :exec
DELETE FROM cart_items WHERE buyer = sqlc.arg(buyer) AND sku_id = ANY(sqlc.arg(sku_ids)::uuid[]);

-- name: CountCart :one
SELECT count(*) FROM cart_items WHERE buyer = $1;

-- 同じ会員の注文を1つずつ受け、数の上限を同時の注文で超えられないようにする。
-- name: LockBuyer :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(buyer)::text, 0));

-- name: CountAttempts :one
SELECT count(*) FILTER (WHERE status = 'failed' AND failure_reason IN ('payment_declined', 'authentication_failed') AND placed_at > sqlc.arg(since)) AS declined,
       count(*) FILTER (WHERE status = 'awaiting_payment') AS awaiting
FROM orders WHERE buyer = sqlc.arg(buyer) AND id <> sqlc.arg(except_id);

-- name: InsertOrder :execrows
INSERT INTO orders (id, number, buyer, idempotency_key, request_hash, status, total_yen, shipping_address, placed_at,
                    payment_method_token, return_url, expires_at, next_check_at, coupon_code, coupon_name)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
ON CONFLICT (buyer, idempotency_key) DO NOTHING;

-- name: InsertSellerOrder :exec
INSERT INTO seller_orders (id, order_id, shop_id, shop_name, status, items_total_yen, shipping_fee_yen, total_yen, taxes,
                           discount_yen, mall_discount_yen, points, ship_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- name: InsertOrderLine :exec
INSERT INTO order_lines (seller_order_id, position, sku_id, product_id, product_name, sku_name, image_url, unit_price_yen, quantity, tax_category, discount_yen,
                         customizations, options_yen)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- name: FindOrder :one
SELECT * FROM orders WHERE buyer = $1 AND idempotency_key = $2;

-- name: GetOrder :one
SELECT * FROM orders WHERE id = $1;

-- name: LockOrder :one
SELECT * FROM orders WHERE id = $1 FOR UPDATE;

-- name: LockOrderOf :one
SELECT * FROM orders WHERE id = (SELECT s.order_id FROM seller_orders s WHERE s.id = $1) FOR UPDATE;

-- name: GetOrderOf :one
SELECT * FROM orders WHERE id = (SELECT s.order_id FROM seller_orders s WHERE s.id = $1);

-- name: ListOrders :many
SELECT * FROM orders WHERE buyer = sqlc.arg(buyer) AND status <> 'failed' AND id < sqlc.arg(before)
ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: ListOrdersByID :many
SELECT * FROM orders WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: ListSellerOrders :many
SELECT * FROM seller_orders WHERE order_id = ANY(sqlc.arg(order_ids)::uuid[]) ORDER BY id;

-- name: ListShopOrders :many
SELECT * FROM seller_orders
WHERE shop_id = sqlc.arg(shop_id) AND status <> 'pending' AND id < sqlc.arg(before)
  AND (sqlc.arg(status)::text = '' OR status = sqlc.arg(status)::text)
ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: GetShopOrder :one
SELECT * FROM seller_orders WHERE shop_id = $1 AND id = $2 AND status <> 'pending';

-- name: ListLines :many
SELECT * FROM order_lines WHERE seller_order_id = ANY(sqlc.arg(seller_order_ids)::uuid[]) ORDER BY seller_order_id, position;

-- name: ClaimOrder :one
UPDATE orders SET claimed_until = sqlc.arg(until)
WHERE id = sqlc.arg(id) AND status = 'awaiting_payment' AND claimed_until <= sqlc.arg(now) RETURNING *;

-- name: UnclaimOrder :exec
UPDATE orders SET claimed_until = 'epoch', attempts = $2, next_check_at = $3 WHERE id = $1;

-- name: NextDueOrder :one
SELECT id FROM orders WHERE status = 'awaiting_payment' AND next_check_at <= sqlc.arg(now) AND claimed_until <= sqlc.arg(now)
ORDER BY next_check_at LIMIT 1;

-- name: SaveProgress :exec
UPDATE orders SET reservation_id = $2, reservation_round = $3, payment_id = $4, action_url = $5, updated_at = now()
WHERE id = $1 AND status = 'awaiting_payment';

-- name: SaveOrder :exec
UPDATE orders SET status = $2, failure_reason = $3, payment_method_token = $4, action_url = $5, updated_at = now() WHERE id = $1;

-- name: SaveSellerOrder :exec
UPDATE seller_orders SET status = $2, canceled_by = $3, cancel_reason = $4, carrier_name = $5, tracking_number = $6, tracking_url = $7,
    tracked_at = $8, shipped_at = $9, delivered_at = $10, updated_at = now() WHERE id = $1;

-- name: AddRefunded :execrows
UPDATE seller_orders SET refunded_yen = refunded_yen + sqlc.arg(amount), updated_at = now() WHERE id = sqlc.arg(id);

-- name: ListSellerOrdersByID :many
SELECT * FROM seller_orders WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: ListReturns :many
SELECT * FROM returns WHERE seller_order_id = ANY(sqlc.arg(seller_order_ids)::uuid[]) ORDER BY id DESC;

-- name: ListShopReturns :many
SELECT id, seller_order_id FROM returns
WHERE shop_id = sqlc.arg(shop_id) AND id < sqlc.arg(before) AND (sqlc.arg(status)::text = '' OR status = sqlc.arg(status)::text)
ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: FindReturn :one
SELECT seller_order_id FROM returns WHERE id = $1;

-- name: InsertReturn :exec
INSERT INTO returns (id, seller_order_id, shop_id, idempotency_key, status, reason, detail, lines, requested_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: SaveReturn :exec
UPDATE returns SET status = $2, lines = $3, shop_note = $4, refund_yen = $5, refund_points = $6, mall_discount_yen = $7, updated_at = now() WHERE id = $1;

-- name: SearchOrders :many
SELECT o.* FROM orders o
WHERE o.id < sqlc.arg(before)
  AND (sqlc.arg(number)::text = '' OR o.number = sqlc.arg(number)::text)
  AND (sqlc.arg(phone)::text = '' OR o.shipping_address->>'phone' = sqlc.arg(phone)::text)
  AND (sqlc.arg(buyer)::text = '' OR o.buyer = sqlc.arg(buyer)::text)
  AND (sqlc.arg(status)::text = '' OR o.status = sqlc.arg(status)::text)
  AND (sqlc.arg(placed_from)::text = '' OR o.placed_at >= (nullif(sqlc.arg(placed_from)::text, '')::date::timestamp AT TIME ZONE 'Asia/Tokyo'))
  AND (sqlc.arg(placed_to)::text = '' OR o.placed_at < ((nullif(sqlc.arg(placed_to)::text, '')::date + 1)::timestamp AT TIME ZONE 'Asia/Tokyo'))
  AND ((sqlc.arg(shop_id)::text = '' AND sqlc.arg(seller_status)::text = '') OR EXISTS (
    SELECT 1 FROM seller_orders s WHERE s.order_id = o.id
      AND (sqlc.arg(shop_id)::text = '' OR s.shop_id = sqlc.arg(shop_id)::text)
      AND (sqlc.arg(seller_status)::text = '' OR s.status = sqlc.arg(seller_status)::text)))
ORDER BY o.id DESC LIMIT sqlc.arg(max_rows);
