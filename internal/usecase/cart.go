package usecase

import (
	"context"

	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

// Cart は、呼び出した本人のカートを扱う。
type Cart struct {
	Store    Store
	Services Services
}

// Get は、カートをいまの価格、送料、在庫で計算して返す。
func (u Cart) Get(ctx context.Context) (*domain.Cart, error) {
	buyer, err := buyerOf(ctx, authn.KindMember, authn.KindGuest)
	if err != nil {
		return nil, err
	}
	return u.of(ctx, buyer)
}

// Set はSKUの数量を決める。
func (u Cart) Set(ctx context.Context, it domain.Item) (*domain.Cart, error) {
	buyer, err := buyerOf(ctx, authn.KindMember, authn.KindGuest)
	if err != nil {
		return nil, err
	}
	if it.Quantity < 0 || it.Quantity > domain.MaxQuantity {
		return nil, domain.ErrInvalidQuantity
	}
	if it.Quantity > 0 {
		offers, err := u.Services.Offers(ctx, []string{it.SKUID})
		if err != nil {
			return nil, err
		}
		if !offers[it.SKUID].Purchasable {
			return nil, domain.ErrNotPurchasable
		}
	}
	if err := u.Store.SetCart(ctx, buyer, it); err != nil {
		return nil, err
	}
	return u.of(ctx, buyer)
}

func (u Cart) of(ctx context.Context, buyer string) (*domain.Cart, error) {
	items, err := u.Store.ListCart(ctx, buyer)
	if err != nil || len(items) == 0 {
		return &domain.Cart{}, err
	}
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.SKUID
	}
	offers, err := u.Services.Offers(ctx, ids)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var shopIDs []string
	for _, o := range offers {
		if !seen[o.ShopID] {
			seen[o.ShopID] = true
			shopIDs = append(shopIDs, o.ShopID)
		}
	}
	shops, err := u.Services.Shops(ctx, shopIDs)
	if err != nil {
		return nil, err
	}
	stock, err := u.Services.Availability(ctx, ids)
	if err != nil {
		return nil, err
	}
	return domain.NewCart(items, offers, shops, stock), nil
}

// buyerOf は、kinds のどれかである呼び出し元の番号を返す。カートはログインの前でも使え、注文は会員だけができる。
func buyerOf(ctx context.Context, kinds ...authn.Kind) (string, error) {
	if err := authn.RequireKind(ctx, kinds...); err != nil {
		return "", err
	}
	p, _ := authn.FromContext(ctx)
	return p.Subject, nil
}
