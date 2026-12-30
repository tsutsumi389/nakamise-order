-- +goose Up
-- 選択肢への答えと、その数。[{"quantity", "answers": [{"option", "value", "extra_yen", "text"}]}]
ALTER TABLE cart_items ADD COLUMN customizations jsonb NOT NULL DEFAULT '[]';
ALTER TABLE order_lines ADD COLUMN customizations jsonb NOT NULL DEFAULT '[]';
-- 選んだことで加わった額の合計
ALTER TABLE order_lines ADD COLUMN options_yen bigint NOT NULL DEFAULT 0 CHECK (options_yen >= 0);

-- +goose Down
ALTER TABLE order_lines DROP COLUMN options_yen, DROP COLUMN customizations;
ALTER TABLE cart_items DROP COLUMN customizations;
