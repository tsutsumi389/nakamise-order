// Package event は、payment のイベントを受けて、返金が済んだ額を注文に記録する。
package event

import (
	"context"

	"github.com/jackc/pgx/v5"
	paymentv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/payment/v1"
	"github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-order/internal/adapter/postgres"
)

// Subscribe は、返金が済んだ知らせを受ける処理を登録する。
func Subscribe(s *event.Subscriber, store *postgres.Store) {
	event.On(s, func(ctx context.Context, tx pgx.Tx, _ event.Meta, e *paymentv1.PaymentRefunded) error {
		return store.WithTx(tx).SetRefunded(ctx, e.GetSellerOrderId(), e.GetAmountYen())
	})
}
