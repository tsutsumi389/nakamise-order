package domain

import (
	"errors"
	"time"
)

// PaymentWindow は、支払いを待つ長さ。在庫の引当の期限もこれに合わせる。
const PaymentWindow = 15 * time.Minute

var (
	ErrOrderNotFound  = errors.New("注文が見つかりません")
	ErrNotCancelable  = errors.New("この注文は取り消せません")
	ErrPreparing      = errors.New("店舗が発送の準備を始めたため、取り消せません。届いた後に、返品をお申し込みください")
	ErrShipped        = errors.New("発送した注文は取り消せません")
	ErrReasonRequired = errors.New("取り消す理由を1から200文字で入力してください")
)

// 1人が続けて試せる支払いの数。
//
// 断られた数は、盗んだカードの番号が使えるかを、注文で試し続けるのを止める。
// 支払い待ちの数は、払わない注文を重ねて、店舗の在庫を押さえ続けるのを止める。
const (
	DeclinedWindow = 24 * time.Hour
	maxDeclined    = 10
	maxAwaiting    = 5
)

var (
	ErrTooManyDeclined = errors.New("支払いが続けて通らなかったため、注文を止めています。1日ほど待ってから、もう一度お試しください")
	ErrTooManyAwaiting = errors.New("支払いの途中の注文がたくさんあります。支払いを終えるか、15分ほど待ってから、もう一度お試しください")
)

// CheckAttempts は、新しい注文を受けてよいかを確かめる。
// declined は DeclinedWindow の間に支払いを断られた注文の数、awaiting は支払い待ちの注文の数。
func CheckAttempts(declined, awaiting int64) error {
	switch {
	case declined >= maxDeclined:
		return ErrTooManyDeclined
	case awaiting >= maxAwaiting:
		return ErrTooManyAwaiting
	}
	return nil
}

// Status は注文の状態。
type Status string

const (
	AwaitingPayment Status = "awaiting_payment"
	Confirmed       Status = "confirmed"
	Failed          Status = "failed"
)

// FailureReason は、注文が成立しなかった理由。
type FailureReason string

const (
	FailedDeclined       FailureReason = "payment_declined"
	FailedAuthentication FailureReason = "authentication_failed"
	FailedExpired        FailureReason = "expired"
	FailedOutOfStock     FailureReason = "out_of_stock"
	FailedDiscount       FailureReason = "discount_unavailable" // クーポンかポイントを使えなくなった
)

// SellerStatus は店舗別注文の状態。
type SellerStatus string

const (
	SellerPending   SellerStatus = "pending"
	SellerConfirmed SellerStatus = "confirmed"
	SellerPreparing SellerStatus = "preparing" // 店舗が発送の準備を始めた
	SellerShipped   SellerStatus = "shipped"
	SellerDelivered SellerStatus = "delivered"
	SellerCanceled  SellerStatus = "canceled"
)

// sellerStep は、発送の進む順番。遅れて届いた古い知らせで、状態を戻さないために使う。
var sellerStep = map[SellerStatus]int{SellerConfirmed: 1, SellerPreparing: 2, SellerShipped: 3, SellerDelivered: 4}

// CanceledBy は、取り消した人。
type CanceledBy string

const (
	ByBuyer CanceledBy = "buyer"
	ByShop  CanceledBy = "shop"
	ByStaff CanceledBy = "staff"
)

// SellerOrder は、注文のうち1店舗の分。
type SellerOrder struct {
	ID, ShopID, ShopName string
	Status               SellerStatus
	Lines                []Line
	ItemsTotal           int64
	ShippingFee          int64
	ShopDiscount
	ShipBy       string // 約束した発送の期限。なければ空
	Total        int64  // 店舗の売上。モールが負担する値引きとポイントは引かない
	Taxes        []Tax
	CanceledBy   CanceledBy
	CancelReason string
	Refunded     int64
	Delivery     Delivery
	Returns      []Return // 新しい順
}

// Charge は、カードで支払う額のうち、この店舗の分。
func (so *SellerOrder) Charge() int64 { return so.Total - so.Mall - so.Points }

// Order は、1回の支払いでまとめて買う注文。
type Order struct {
	ID, Number, Buyer string
	Key, RequestHash  string
	Status            Status
	FailureReason     FailureReason
	SellerOrders      []SellerOrder
	Total             int64 // カードで支払う額
	CouponCode        string
	CouponName        string
	Address           Address
	PlacedAt          time.Time

	// 以下は支払いを進めるために使う。
	Token, ReturnURL string // 支払いが終わったら Token は消す
	ReservationID    string
	ReservationRound int // 引き当て直した回数
	PaymentID        string
	ActionURL        string
	ExpiresAt        time.Time
	Attempts         int
}

// NewOrder は、確認済みのカートから支払い待ちの注文を作る。coupon は使うクーポンのコードで、なければ空。newID は呼ぶたびに新しいIDを返す。
func NewOrder(newID func() string, number, buyer, coupon string, c *Cart, a Address, now time.Time) *Order {
	o := &Order{
		ID: newID(), Number: number, Buyer: buyer, Status: AwaitingPayment, CouponCode: coupon, CouponName: c.Promotion.CouponName,
		Address: a, PlacedAt: now, ExpiresAt: now.Add(PaymentWindow),
	}
	for _, s := range c.Shops {
		so := SellerOrder{
			ID: newID(), ShopID: s.ID, ShopName: s.Name, Status: SellerPending,
			ItemsTotal: s.ItemsTotal, ShippingFee: s.ShippingFee, ShipBy: s.ShipBy, ShopDiscount: s.ShopDiscount, Total: s.Total(),
		}
		for _, l := range s.Lines {
			l.Options = nil
			so.Lines = append(so.Lines, l.Line)
		}
		spread(so.Lines, so.Discount)
		net := map[TaxCategory]int64{TaxStandard: so.ShippingFee}
		for _, l := range so.Lines {
			l.addNet(net, l.Quantity)
		}
		so.Taxes = taxesOf(net)
		o.SellerOrders = append(o.SellerOrders, so)
		o.Total += so.Charge()
	}
	return o
}

// Expired は、支払いを待つ期限を過ぎたかを返す。
func (o *Order) Expired(now time.Time) bool { return !now.Before(o.ExpiresAt) }

// Confirm は、売上を確定した注文を成立させる。
func (o *Order) Confirm() {
	o.Status = Confirmed
	for i := range o.SellerOrders {
		o.SellerOrders[i].Status = SellerConfirmed
	}
	o.endPayment()
}

// Fail は、注文を不成立にする。引当と与信は、先に取り消しておく。
func (o *Order) Fail(r FailureReason) {
	o.Status, o.FailureReason = Failed, r
	o.endPayment()
}

func (o *Order) endPayment() { o.Token, o.ActionURL = "", "" }

// Cancel は、成立した注文のうち1店舗の分を取り消し、その店舗別注文を返す。発送は、先に止めておく。
// 取り消し済みなら changed は false。
func (o *Order) Cancel(sellerOrderID string, by CanceledBy, reason string) (so *SellerOrder, changed bool, err error) {
	if by != ByBuyer && !between(reason, 1, 200) {
		return nil, false, ErrReasonRequired
	}
	for i := range o.SellerOrders {
		if o.SellerOrders[i].ID != sellerOrderID {
			continue
		}
		so = &o.SellerOrders[i]
		switch so.Status {
		case SellerCanceled:
			return so, false, nil
		case SellerShipped, SellerDelivered:
			return nil, false, ErrShipped
		case SellerConfirmed, SellerPreparing:
			so.Status, so.CanceledBy, so.CancelReason = SellerCanceled, by, reason
			return so, true, nil
		}
		return nil, false, ErrNotCancelable
	}
	return nil, false, ErrOrderNotFound
}

// SellerOrder は、IDの店舗別注文を返す。なければ nil。
func (o *Order) SellerOrder(id string) *SellerOrder {
	for i := range o.SellerOrders {
		if o.SellerOrders[i].ID == id {
			return &o.SellerOrders[i]
		}
	}
	return nil
}
