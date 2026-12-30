package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-service-kit/audit"
	"github.com/tsutsumi389/nakamise-service-kit/event"
	"google.golang.org/protobuf/proto"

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
			CarrierName: so.Delivery.CarrierName, TrackingNumber: so.Delivery.Number, TrackingUrl: so.Delivery.URL,
			TrackedAt: nullable(so.Delivery.TrackedAt), ShippedAt: nullable(so.Delivery.ShippedAt), DeliveredAt: nullable(so.Delivery.DeliveredAt),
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
		m := convert.SellerOrder(so)
		for _, l := range m.GetLines() {
			l.Customizations = nil // 名入れやメッセージには、人の名前が入ることがある
		}
		e.SellerOrders = append(e.SellerOrders, m)
	}
	return t.outbox.Add(ctx, t.tx, "", time.Now(), e)
}

func (t *txStore) PublishCanceled(ctx context.Context, o *domain.Order, so *domain.SellerOrder) error {
	return t.outbox.Add(ctx, t.tx, so.ShopID, time.Now(), &orderv1.SellerOrderCanceled{
		OrderId: o.ID, SellerOrderId: so.ID, PaymentId: o.PaymentID, ReservationId: o.ReservationID, RefundYen: so.Charge(),
		CanceledBy: convert.CanceledBy[so.CanceledBy], Points: so.Points, MallDiscountYen: so.Mall,
	})
}

func (t *txStore) AuditCancel(ctx context.Context, so *domain.SellerOrder, requestedBy string) error {
	return audit.Record(ctx, t.tx, audit.Entry{ShopID: so.ShopID, Action: "seller_order.cancel", Target: so.ID, Detail: map[string]any{
		"refund_yen": so.Charge(), "points": so.Points, "reason": so.CancelReason, "requested_by": requestedBy,
	}})
}

func (t *txStore) AuditInspect(ctx context.Context, o *domain.Order) error {
	return audit.Record(ctx, t.tx, audit.Entry{Action: "order.inspect", Target: o.ID})
}

func (t *txStore) AddRefunded(ctx context.Context, sellerOrderID string, amount int64) error {
	n, err := t.q.AddRefunded(ctx, sqlcgen.AddRefundedParams{ID: sellerOrderID, Amount: amount})
	if err == nil && n == 0 {
		return domain.ErrOrderNotFound
	}
	return err
}

func (t *txStore) FindReturn(ctx context.Context, id string) (string, error) {
	sellerOrderID, err := t.q.FindReturn(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.ErrReturnNotFound
	}
	return sellerOrderID, err
}

func (t *txStore) InsertReturn(ctx context.Context, so *domain.SellerOrder, r *domain.Return) error {
	lines, err := json.Marshal(r.Lines)
	if err != nil {
		return err
	}
	return t.q.InsertReturn(ctx, sqlcgen.InsertReturnParams{
		ID: r.ID, SellerOrderID: so.ID, ShopID: so.ShopID, IdempotencyKey: r.Key, Status: string(r.Status), Reason: string(r.Reason),
		Detail: r.Detail, Lines: lines, RequestedAt: r.RequestedAt,
	})
}

func (t *txStore) SaveReturn(ctx context.Context, r *domain.Return) error {
	lines, err := json.Marshal(r.Lines)
	if err != nil {
		return err
	}
	return t.q.SaveReturn(ctx, sqlcgen.SaveReturnParams{ID: r.ID, Status: string(r.Status), Lines: lines, ShopNote: r.ShopNote, RefundYen: r.Refund, RefundPoints: r.Points, MallDiscountYen: r.Mall})
}

func (t *txStore) PublishReturn(ctx context.Context, o *domain.Order, so *domain.SellerOrder, r *domain.Return) error {
	var e proto.Message
	switch r.Status {
	case domain.ReturnRequested:
		e = &orderv1.ReturnRequested{ReturnId: r.ID, OrderId: o.ID, SellerOrderId: so.ID}
	case domain.ReturnApproved:
		e = &orderv1.ReturnApproved{ReturnId: r.ID, OrderId: o.ID, SellerOrderId: so.ID, Lines: convert.ReturnLines(r.Lines)}
	case domain.ReturnRejected:
		e = &orderv1.ReturnRejected{ReturnId: r.ID, OrderId: o.ID, SellerOrderId: so.ID}
	case domain.ReturnRefunding, domain.ReturnRefunded, domain.ReturnNotAccepted:
		e = &orderv1.ReturnCompleted{
			ReturnId: r.ID, OrderId: o.ID, SellerOrderId: so.ID, PaymentId: o.PaymentID,
			RefundYen: r.Refund, Points: r.Points, MallDiscountYen: r.Mall, Taxes: convert.Taxes(so.RefundTaxes(r)),
		}
	default:
		return fmt.Errorf("返品の状態 %s には、知らせるイベントがありません", r.Status)
	}
	return t.outbox.Add(ctx, t.tx, so.ShopID, time.Now(), e)
}

func (t *txStore) AuditReturn(ctx context.Context, so *domain.SellerOrder, r *domain.Return) error {
	return audit.Record(ctx, t.tx, audit.Entry{ShopID: so.ShopID, Action: "return." + string(r.Status), Target: r.ID, Detail: map[string]any{
		"seller_order_id": so.ID, "note": r.ShopNote,
	}})
}

func nullable(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: !t.IsZero()} }
