package usecase

import (
	"context"
	"strings"

	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

// Cancel は、成立した注文のうち1店舗の分を取り消す。
// 引当の戻しと返金は、取消の知らせを受けた inventory と payment が行う。
//
// 先に fulfillment に発送を止めてもらい、止まった分だけを取り消す。発送を止めた後にこのサービスが止まっても、
// fulfillment の ShipmentStopped を受けて続きを行う。
type Cancel struct {
	Store    Store
	Services Services
}

// CancelInput は、取り消す店舗別注文と、取り消した人。
type CancelInput struct {
	SellerOrderID string
	By            domain.CanceledBy
	RequestedBy   string // 取り消した人のID
	Reason        string // お客さまでは空
}

// ByBuyer は、お客さま本人が取り消す。
func (u Cancel) ByBuyer(ctx context.Context, sellerOrderID string) (*domain.Order, error) {
	buyer, err := buyerOf(ctx, authn.KindMember)
	if err != nil {
		return nil, err
	}
	return u.do(ctx, CancelInput{SellerOrderID: sellerOrderID, By: domain.ByBuyer, RequestedBy: buyer}, func(o *domain.Order, _ *domain.SellerOrder) bool { return o.Buyer == buyer })
}

// ByShop は、店舗か運営の管理者が取り消す。
func (u Cancel) ByShop(ctx context.Context, shopID, sellerOrderID, reason string) (*domain.Order, error) {
	by := domain.ByShop
	p, _ := authn.FromContext(ctx)
	if p.Kind == authn.KindStaff {
		by = domain.ByStaff
		if err := authn.RequireStaffRole(ctx, "admin"); err != nil {
			return nil, err
		}
	} else if err := authn.RequireSeller(ctx, shopID); err != nil {
		return nil, err
	}
	return u.do(ctx, CancelInput{SellerOrderID: sellerOrderID, By: by, RequestedBy: p.Subject, Reason: strings.TrimSpace(reason)}, func(_ *domain.Order, so *domain.SellerOrder) bool {
		return so.ShopID == shopID && so.Status != domain.SellerPending
	})
}

func (u Cancel) do(ctx context.Context, in CancelInput, visible func(*domain.Order, *domain.SellerOrder) bool) (*domain.Order, error) {
	o, err := u.Store.GetOrderOf(ctx, in.SellerOrderID)
	if err != nil {
		return nil, err
	}
	if so := o.SellerOrder(in.SellerOrderID); !visible(o, so) {
		return nil, domain.ErrOrderNotFound
	}
	// 理由の抜けなどの誤りは、発送を止める前に見つける。ここでの変更は保存しない。
	so, changed, err := o.Cancel(in.SellerOrderID, in.By, in.Reason)
	if err != nil {
		return nil, err
	}
	if !changed {
		return o, nil
	}
	if err := u.Services.StopShipment(ctx, o.ID, so.ShopID, in); err != nil {
		return nil, err
	}
	err = u.Store.InTx(ctx, func(tx Tx) error {
		o, err = FinishCancel(ctx, tx, in)
		return err
	})
	if err != nil {
		return nil, err
	}
	return o, nil
}

// FinishCancel は、発送が止まった店舗別注文を取り消す。取り消し済みなら何もしない。
func FinishCancel(ctx context.Context, tx Tx, in CancelInput) (*domain.Order, error) {
	o, err := tx.LockOrderOf(ctx, in.SellerOrderID)
	if err != nil {
		return nil, err
	}
	so, changed, err := o.Cancel(in.SellerOrderID, in.By, in.Reason)
	if err != nil || !changed {
		return o, err
	}
	if err := tx.SaveOrder(ctx, o); err != nil {
		return nil, err
	}
	if in.By != domain.ByBuyer {
		if err := tx.AuditCancel(ctx, so, in.RequestedBy); err != nil {
			return nil, err
		}
	}
	return o, tx.PublishCanceled(ctx, o, so)
}
