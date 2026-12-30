package usecase

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

// Cart は、呼び出した本人のカートを扱う。
type Cart struct {
	Store    Store
	Services Services
	Log      *slog.Logger
}

// ErrInvalidDiscount は、クーポンのコードかポイントの数の誤り。
var ErrInvalidDiscount = errors.New("クーポンのコードは50文字まで、ポイントは0以上で入力してください")

// discountInput は、お客さまが使いたいクーポンとポイント。
type discountInput struct {
	Coupon string
	Points int64
}

func (d discountInput) validate() error {
	if utf8.RuneCountInString(d.Coupon) > 50 || d.Points < 0 {
		return ErrInvalidDiscount
	}
	return nil
}

// Get は、prefecture へ届けるときのカートをいまの価格、送料、在庫と、使いたいクーポンとポイントで計算して返す。
// ログインの前は、クーポンとポイントを使えない。
func (u Cart) Get(ctx context.Context, coupon string, points int64, prefecture string) (*domain.Cart, error) {
	buyer, err := buyerOf(ctx, authn.KindMember, authn.KindGuest)
	if err != nil {
		return nil, err
	}
	if authn.RequireKind(ctx, authn.KindMember) != nil {
		return u.of(ctx, buyer, prefecture)
	}
	d := discountInput{Coupon: strings.TrimSpace(coupon), Points: points}
	if err := d.validate(); err != nil {
		return nil, err
	}
	return u.priced(ctx, buyer, prefecture, d)
}

// priced は、値引きを反映したカートを返す。
func (u Cart) priced(ctx context.Context, buyer, prefecture string, in discountInput) (*domain.Cart, error) {
	c, err := u.of(ctx, buyer, prefecture)
	if err != nil {
		return nil, err
	}
	r := c.DiscountRequest(buyer, in.Coupon, in.Points)
	if len(r.Shops) == 0 {
		return c, nil
	}
	d, err := u.Services.Quote(ctx, r)
	if err != nil {
		if in != (discountInput{}) {
			return nil, err
		}
		// クーポンもポイントも使わないなら、promotion が止まっていても注文できるようにする。
		u.Log.WarnContext(ctx, "ポイントを確かめられませんでした", "error", err)
		return c, nil
	}
	c.Apply(d)
	return c, nil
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
		if it.Customizations, err = domain.Customize(offers[it.SKUID].Options, it.Quantity, it.Customizations); err != nil {
			return nil, err
		}
	}
	if err := u.Store.SetCart(ctx, buyer, it); err != nil {
		return nil, err
	}
	return u.of(ctx, buyer, "")
}

// of は、prefecture へ届けるときの値引きの前のカートを返す。届け先が決まっていなければ prefecture は空。
func (u Cart) of(ctx context.Context, buyer, prefecture string) (*domain.Cart, error) {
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
	for id, s := range shops {
		shops[id] = s.To(prefecture)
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
