package usecase

import (
	"context"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

// UpdateDelivery は、fulfillment から届いた発送の様子を店舗別注文に写す。
func UpdateDelivery(ctx context.Context, tx Tx, sellerOrderID string, change func(*domain.SellerOrder)) error {
	o, err := tx.LockOrderOf(ctx, sellerOrderID)
	if err != nil {
		return err
	}
	change(o.SellerOrder(sellerOrderID))
	return tx.SaveOrder(ctx, o)
}
