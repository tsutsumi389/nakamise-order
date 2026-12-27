// Package event は、payment と fulfillment のイベントを受けて、返金と発送の様子を注文に記録する。
package event

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	fulfillmentv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/fulfillment/v1"
	paymentv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/payment/v1"
	"github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-order/internal/adapter/postgres"
	"github.com/tsutsumi389/nakamise-order/internal/domain"
	"github.com/tsutsumi389/nakamise-order/internal/usecase"
)

var carrierNames = map[fulfillmentv1.Carrier]string{
	fulfillmentv1.Carrier_CARRIER_YAMATO:     "ヤマト運輸",
	fulfillmentv1.Carrier_CARRIER_SAGAWA:     "佐川急便",
	fulfillmentv1.Carrier_CARRIER_JAPAN_POST: "日本郵便",
	fulfillmentv1.Carrier_CARRIER_OTHER:      "その他の運送会社",
}

var stoppedBy = map[fulfillmentv1.StoppedBy]domain.CanceledBy{
	fulfillmentv1.StoppedBy_STOPPED_BY_BUYER: domain.ByBuyer,
	fulfillmentv1.StoppedBy_STOPPED_BY_SHOP:  domain.ByShop,
	fulfillmentv1.StoppedBy_STOPPED_BY_STAFF: domain.ByStaff,
}

// Subscribe は、返金、発送、検品の知らせを受ける処理を登録する。
func Subscribe(s *event.Subscriber, store *postgres.Store) {
	event.On(s, func(ctx context.Context, tx pgx.Tx, _ event.Meta, e *paymentv1.PaymentRefunded) error {
		return usecase.Refunded(ctx, store.WithTx(tx), e.GetSellerOrderId(), e.GetReturnId(), e.GetAmountYen())
	})

	event.On(s, func(ctx context.Context, tx pgx.Tx, _ event.Meta, e *fulfillmentv1.ShipmentPackingStarted) error {
		return usecase.UpdateDelivery(ctx, store.WithTx(tx), e.GetSellerOrderId(), (*domain.SellerOrder).Prepare)
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *fulfillmentv1.ShipmentShipped) error {
		return usecase.UpdateDelivery(ctx, store.WithTx(tx), e.GetSellerOrderId(), func(so *domain.SellerOrder) {
			so.Ship(tracking(e.GetTracking()), m.OccurredAt)
		})
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *fulfillmentv1.ShipmentTrackingCorrected) error {
		return usecase.UpdateDelivery(ctx, store.WithTx(tx), e.GetSellerOrderId(), func(so *domain.SellerOrder) {
			so.Track(tracking(e.GetTracking()), m.OccurredAt)
		})
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *fulfillmentv1.ShipmentDelivered) error {
		return usecase.UpdateDelivery(ctx, store.WithTx(tx), e.GetSellerOrderId(), func(so *domain.SellerOrder) { so.Deliver(m.OccurredAt) })
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, _ event.Meta, e *fulfillmentv1.ShipmentStopped) error {
		by, ok := stoppedBy[e.GetStoppedBy()]
		if !ok {
			return fmt.Errorf("発送を止めた人が分かりません: %v", e.GetStoppedBy())
		}
		_, err := usecase.FinishCancel(ctx, store.WithTx(tx), usecase.CancelInput{
			SellerOrderID: e.GetSellerOrderId(), By: by, RequestedBy: e.GetRequestedBy(), Reason: e.GetReason(),
		})
		return err
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, _ event.Meta, e *fulfillmentv1.ReturnInspected) error {
		accepted := map[string]int64{}
		for _, l := range e.GetLines() {
			accepted[l.GetSkuId()] = l.GetAcceptedQuantity()
		}
		return usecase.CompleteReturn(ctx, store.WithTx(tx), e.GetReturnId(), accepted, e.GetNote())
	})
}

func tracking(t *fulfillmentv1.Tracking) domain.Tracking {
	return domain.Tracking{CarrierName: carrierNames[t.GetCarrier()], Number: t.GetNumber(), URL: t.GetUrl()}
}
