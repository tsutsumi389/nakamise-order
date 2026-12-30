package usecase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

var (
	ErrInvalidKey       = errors.New("idempotency_key は1から100文字です")
	ErrKeyReused        = errors.New("同じ idempotency_key が別の内容で使われています")
	ErrInvalidToken     = errors.New("payment_method_token が必要です")
	ErrInvalidReturnURL = errors.New("return_url は、許可した画面のURLにしてください")
)

// Place は、カートの中身を注文する。
type Place struct {
	Store    Store
	Cart     Cart
	Progress Progress
	// ReturnOrigins は、本人認証の後に戻してよい画面。例: https://shop.example.com
	ReturnOrigins []string
}

type PlaceInput struct {
	Items     []domain.Item // お客さまが確認した中身
	Total     int64         // お客さまが確認した支払額
	Coupon    string        `json:",omitempty"`
	Points    int64         `json:",omitempty"`
	Address   domain.Address
	Token     string
	ReturnURL string
	Key       string
}

// Do は注文を作り、支払いを進められるところまで進める。
// 価格や在庫が変わっていたら注文せず、計算し直したカートを返す。
func (u Place) Do(ctx context.Context, in PlaceInput) (*domain.Order, *domain.Cart, error) {
	buyer, err := buyerOf(ctx, authn.KindMember)
	if err != nil {
		return nil, nil, err
	}
	if n := utf8.RuneCountInString(in.Key); n < 1 || n > 100 {
		return nil, nil, ErrInvalidKey
	}
	if in.Token == "" || len(in.Token) > 500 {
		return nil, nil, ErrInvalidToken
	}
	if in.Address, err = in.Address.Validate(); err != nil {
		return nil, nil, err
	}
	back, err := u.returnURL(in.ReturnURL)
	if err != nil {
		return nil, nil, err
	}
	in.Coupon = strings.TrimSpace(in.Coupon)
	hash := hashOf(in)
	d := discountInput{Coupon: in.Coupon, Points: in.Points}
	if err := d.validate(); err != nil {
		return nil, nil, err
	}

	o, found, err := u.Store.FindOrder(ctx, buyer, in.Key)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		cart, err := u.Cart.priced(ctx, buyer, in.Address.Prefecture, d)
		if err != nil {
			return nil, nil, err
		}
		if !cart.Orderable() || !cart.Matches(in.Items, in.Total) || cart.Promotion.Issue != domain.CouponOK || cart.Points() != in.Points {
			return nil, cart, nil
		}
		now := time.Now()
		o = domain.NewOrder(func() string { return uuid.NewV7().String() }, newNumber(), buyer, in.Coupon, cart, in.Address, now)
		q := back.Query()
		q.Set("order", o.ID)
		back.RawQuery = q.Encode()
		o.Key, o.RequestHash, o.Token, o.ReturnURL = in.Key, hash, in.Token, back.String()
		existing, err := u.Store.InsertOrder(ctx, o, now.Add(lease))
		if err != nil {
			return nil, nil, err
		}
		if existing != nil { // 同時に送り直された
			o = existing
		}
	}
	if o.RequestHash != hash {
		return nil, nil, ErrKeyReused
	}
	if o, err = u.Progress.Do(ctx, o.ID); err != nil {
		return nil, nil, err
	}
	if (o.FailureReason == domain.FailedOutOfStock || o.FailureReason == domain.FailedDiscount) && o.PaymentID == "" {
		// 支払いを始める前に、売り切れたか、クーポンやポイントを使えなくなった。注文は受け付けず、カートを直してもらう。
		cart, err := u.Cart.priced(ctx, buyer, in.Address.Prefecture, d)
		return nil, cart, err
	}
	return o, nil, nil
}

func (u Place) returnURL(s string) (*url.URL, error) {
	p, err := url.Parse(s)
	if err != nil || p.User != nil || !slices.Contains(u.ReturnOrigins, p.Scheme+"://"+p.Host) {
		return nil, ErrInvalidReturnURL
	}
	return p, nil
}

// newNumber は、注文の数を推測できない注文番号を作る。
func newNumber() string {
	s := rand.Text()
	return s[:5] + "-" + s[5:10]
}

// hashOf は、同じ鍵で別の内容が送られたことに気づくための値を作る。
func hashOf(in PlaceInput) string {
	in.Token, in.Key, in.ReturnURL = "", "", ""
	b, err := json.Marshal(in)
	if err != nil {
		panic(err) // 文字列と数だけの構造体なので起きない
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
