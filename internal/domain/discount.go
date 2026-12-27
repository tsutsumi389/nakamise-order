package domain

import "time"

// DiscountHold は、クーポンとポイントを注文のために押さえておく長さ。支払いを待ち終わるまで切れないようにする。
const DiscountHold = PaymentWindow + 2*time.Hour

// CouponIssue は、指定したクーポンを使えない理由。
type CouponIssue string

const (
	CouponOK          CouponIssue = ""
	CouponNotFound    CouponIssue = "not_found"
	CouponMinPurchase CouponIssue = "min_purchase"
	CouponUsedUp      CouponIssue = "used_up"
)

// ShopDiscount は、1店舗の分の値引き。
type ShopDiscount struct {
	Discount int64 // 店舗が負担するクーポン。店舗の売上から引く
	Mall     int64 // モールが負担するクーポン
	Points   int64 // 使うポイント。1ポイントは1円
}

// Promotion は、カートのクーポンとポイント。
type Promotion struct {
	CouponName string // 使えるクーポンの名前
	Issue      CouponIssue
	Balance    int64
	MaxPoints  int64
	Earn       int64
}

// Discount は、promotion が計算した値引き。
type Discount struct {
	Promotion
	Shops map[string]ShopDiscount // 値引きのない店舗は入らない
}

// DiscountRequest は、値引きの計算に使う値。
type DiscountRequest struct {
	Buyer, Coupon string
	Points        int64
	Shops         []DiscountShop
}

// DiscountShop は、1店舗の分の、値引きの前の額。
type DiscountShop struct {
	ID                      string
	ItemsTotal, ShippingFee int64
}

// DiscountRequest は、注文できる明細の値引きを計算するための値を返す。
func (c *Cart) DiscountRequest(buyer, coupon string, points int64) DiscountRequest {
	r := DiscountRequest{Buyer: buyer, Coupon: coupon, Points: points}
	for _, s := range c.Shops {
		if s.ItemsTotal > 0 {
			r.Shops = append(r.Shops, DiscountShop{ID: s.ID, ItemsTotal: s.ItemsTotal, ShippingFee: s.ShippingFee})
		}
	}
	return r
}

// Apply は、カートに値引きを反映する。
func (c *Cart) Apply(d Discount) {
	c.Promotion = d.Promotion
	for i := range c.Shops {
		c.Shops[i].ShopDiscount = d.Shops[c.Shops[i].ID]
	}
}

// Points は、使うポイントの合計。
func (c *Cart) Points() (n int64) {
	for _, s := range c.Shops {
		n += s.Points
	}
	return n
}

// MallDiscount は、モールが負担する値引きの合計。
func (c *Cart) MallDiscount() (n int64) {
	for _, s := range c.Shops {
		n += s.Mall
	}
	return n
}

// DiscountRequest は、注文に使うクーポンとポイントを押さえるための値を返す。使わなければ ok は false。
func (o *Order) DiscountRequest() (r DiscountRequest, ok bool) {
	r = DiscountRequest{Buyer: o.Buyer, Coupon: o.CouponCode}
	for _, so := range o.SellerOrders {
		r.Points += so.Points
		r.Shops = append(r.Shops, DiscountShop{ID: so.ShopID, ItemsTotal: so.ItemsTotal, ShippingFee: so.ShippingFee})
	}
	return r, r.Coupon != "" || r.Points > 0
}

// SameDiscount は、押さえた値引きが、注文の値引きと同じかを返す。
func (o *Order) SameDiscount(d Discount) bool {
	for _, so := range o.SellerOrders {
		if so.ShopDiscount != d.Shops[so.ShopID] {
			return false
		}
	}
	return true
}

// spread は、店舗の値引きを明細に金額の割合で分ける。端数を切り捨てても、合計は値引きと同じになる。
func spread(lines []Line, discount int64) {
	var total, cum, given int64
	for _, l := range lines {
		total += l.Amount()
	}
	if total == 0 {
		return
	}
	for i := range lines {
		cum += lines[i].Amount()
		upTo := discount * cum / total
		lines[i].Discount = upTo - given
		given = upTo
	}
}
