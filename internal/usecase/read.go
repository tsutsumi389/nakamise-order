package usecase

import (
	"context"

	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

// Read は、お客さま本人の注文と、店舗の店舗別注文を返す。
type Read struct {
	Store    Store
	Progress Progress
}

// Order は本人の注文を返す。知らせを送る notification と、問い合わせを受ける support には、どの注文も返す。
func (u Read) Order(ctx context.Context, id string) (*domain.Order, error) {
	if authn.RequireKind(ctx, authn.KindService) == nil {
		if err := authn.RequireService(ctx, "notification", "support"); err != nil {
			return nil, err
		}
		return u.Store.GetOrder(ctx, id)
	}
	return u.own(ctx, id)
}

// own は本人の注文を返す。他の人の注文は、あることも知らせない。
func (u Read) own(ctx context.Context, id string) (*domain.Order, error) {
	buyer, err := buyerOf(ctx, authn.KindMember)
	if err != nil {
		return nil, err
	}
	o, err := u.Store.GetOrder(ctx, id)
	if err != nil {
		return nil, err
	}
	if o.Buyer != buyer {
		return nil, domain.ErrOrderNotFound
	}
	return o, nil
}

// Resume は、本人の注文の支払いを進めてから返す。
func (u Read) Resume(ctx context.Context, id string) (*domain.Order, error) {
	o, err := u.own(ctx, id)
	if err != nil || o.Status != domain.AwaitingPayment {
		return o, err
	}
	return u.Progress.Do(ctx, id)
}

func (u Read) Orders(ctx context.Context, before string, limit int32) ([]*domain.Order, error) {
	buyer, err := buyerOf(ctx, authn.KindMember)
	if err != nil {
		return nil, err
	}
	return u.Store.ListOrders(ctx, buyer, before, limit)
}

// ShopOrder は、店舗の店舗別注文を返す。届け先を含むので、店舗の人だけに見せる。
// 運営は、役割を確かめて誰が見たかを残す Inspect を使う。
func (u Read) ShopOrder(ctx context.Context, shopID, sellerOrderID string) (*domain.Order, error) {
	if err := authn.RequireSeller(ctx, shopID); err != nil {
		return nil, err
	}
	return u.Store.GetShopOrder(ctx, shopID, sellerOrderID)
}

func (u Read) ShopOrders(ctx context.Context, shopID string, status domain.SellerStatus, before string, limit int32) ([]*domain.Order, error) {
	if err := authn.RequireSeller(ctx, shopID); err != nil {
		return nil, err
	}
	return u.Store.ListShopOrders(ctx, shopID, status, before, limit)
}
