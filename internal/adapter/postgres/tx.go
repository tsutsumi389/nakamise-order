package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-service-kit/audit"
	"github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-order/internal/adapter/convert"
	"github.com/tsutsumi389/nakamise-order/internal/adapter/postgres/sqlcgen"
	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

type txStore struct {
	tx     pgx.Tx
	q      *sqlcgen.Queries
	outbox *event.Outbox
}

func (t *txStore) LockOrder(ctx context.Context, id string) (*domain.Order, error) {
	row, err := t.q.LockOrder(ctx, id)
	return found(ctx, t.q, row, err)
}

func (t *txStore) LockOrderOf(ctx context.Context, sellerOrderID string) (*domain.Order, error) {
	row, err := t.q.LockOrderOf(ctx, sellerOrderID)
	return found(ctx, t.q, row, err)
}

func (t *txStore) SaveOrder(ctx context.Context, o *domain.Order) error {
	if err := t.q.SaveOrder(ctx, sqlcgen.SaveOrderParams{
		ID: o.ID, Status: string(o.Status), FailureReason: string(o.FailureReason), PaymentMethodToken: o.Token, ActionUrl: o.ActionURL,
	}); err != nil {
		return err
	}
	for _, so := range o.SellerOrders {
		if err := t.q.SaveSellerOrder(ctx, sqlcgen.SaveSellerOrderParams{
			ID: so.ID, Status: string(so.Status), CanceledBy: string(so.CanceledBy), CancelReason: so.CancelReason,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (t *txStore) RemoveFromCart(ctx context.Context, o *domain.Order) error {
	var ids []string
	for _, so := range o.SellerOrders {
		for _, l := range so.Lines {
			ids = append(ids, l.SKUID)
		}
	}
	return t.q.DeleteCartItems(ctx, sqlcgen.DeleteCartItemsParams{Buyer: o.Buyer, SkuIds: ids})
}

func (t *txStore) PublishConfirmed(ctx context.Context, o *domain.Order) error {
	e := &orderv1.OrderConfirmed{
		OrderId: o.ID, OrderNumber: o.Number, BuyerSubject: o.Buyer, PaymentId: o.PaymentID, ReservationId: o.ReservationID, TotalYen: o.Total,
	}
	for _, so := range o.SellerOrders {
		e.SellerOrders = append(e.SellerOrders, convert.SellerOrder(so))
	}
	return t.outbox.Add(ctx, t.tx, "", time.Now(), e)
}

func (t *txStore) PublishCanceled(ctx context.Context, o *domain.Order, so *domain.SellerOrder) error {
	return t.outbox.Add(ctx, t.tx, so.ShopID, time.Now(), &orderv1.SellerOrderCanceled{
		OrderId: o.ID, SellerOrderId: so.ID, PaymentId: o.PaymentID, ReservationId: o.ReservationID, RefundYen: so.Total,
		CanceledBy: convert.CanceledBy[so.CanceledBy],
	})
}

func (t *txStore) AuditCancel(ctx context.Context, so *domain.SellerOrder) error {
	return audit.Record(ctx, t.tx, audit.Entry{ShopID: so.ShopID, Action: "seller_order.cancel", Target: so.ID, Detail: map[string]any{
		"refund_yen": so.Total, "reason": so.CancelReason,
	}})
}

func (t *txStore) SetRefunded(ctx context.Context, sellerOrderID string, amount int64) error {
	n, err := t.q.SetRefunded(ctx, sqlcgen.SetRefundedParams{ID: sellerOrderID, RefundedYen: amount})
	if err == nil && n == 0 {
		return domain.ErrOrderNotFound
	}
	return err
}
