package usecase

import (
	"context"
	"strings"

	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

// Cancel は、成立した注文のうち1店舗の分を取り消す。
// 引当の戻しと返金は、取消の知らせを受けた inventory と payment が行う。
type Cancel struct{ Store Store }

// ByBuyer は、お客さま本人が取り消す。
func (u Cancel) ByBuyer(ctx context.Context, sellerOrderID string) (*domain.Order, error) {
	buyer, err := buyerOf(ctx, authn.KindMember)
	if err != nil {
		return nil, err
	}
	return u.do(ctx, sellerOrderID, domain.ByBuyer, "", func(o *domain.Order, _ *domain.SellerOrder) bool { return o.Buyer == buyer })
}

// ByShop は、店舗か運営の管理者が取り消す。
func (u Cancel) ByShop(ctx context.Context, shopID, sellerOrderID, reason string) (*domain.Order, error) {
	by := domain.ByShop
	if p, _ := authn.FromContext(ctx); p.Kind == authn.KindStaff {
		by = domain.ByStaff
		if err := authn.RequireStaffRole(ctx, "admin"); err != nil {
			return nil, err
		}
	} else if err := authn.RequireSeller(ctx, shopID); err != nil {
		return nil, err
	}
	return u.do(ctx, sellerOrderID, by, strings.TrimSpace(reason), func(_ *domain.Order, so *domain.SellerOrder) bool {
		return so.ShopID == shopID && so.Status != domain.SellerPending
	})
}

func (u Cancel) do(ctx context.Context, id string, by domain.CanceledBy, reason string, visible func(*domain.Order, *domain.SellerOrder) bool) (o *domain.Order, err error) {
	err = u.Store.InTx(ctx, func(tx Tx) error {
		if o, err = tx.LockOrderOf(ctx, id); err != nil {
			return err
		}
		for i := range o.SellerOrders {
			if so := &o.SellerOrders[i]; so.ID == id && !visible(o, so) {
				return domain.ErrOrderNotFound
			}
		}
		so, changed, err := o.Cancel(id, by, reason)
		if err != nil || !changed {
			return err
		}
		if err := tx.SaveOrder(ctx, o); err != nil {
			return err
		}
		if by != domain.ByBuyer {
			if err := tx.AuditCancel(ctx, so); err != nil {
				return err
			}
		}
		return tx.PublishCanceled(ctx, o, so)
	})
	if err != nil {
		return nil, err
	}
	return o, nil
}
