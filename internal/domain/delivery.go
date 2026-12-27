package domain

import "time"

// Tracking は、荷物を追うための情報。
type Tracking struct {
	CarrierName, Number, URL string
}

// Delivery は、fulfillment から知らされた発送の様子。
type Delivery struct {
	Tracking
	TrackedAt   time.Time // いまの Tracking が決まった時刻
	ShippedAt   time.Time
	DeliveredAt time.Time
}

// 以下の知らせは、前後して届くことがある。どの順番で届いても、最後は同じ状態になる。

// Prepare は、店舗が発送の準備を始めたことにする。
func (so *SellerOrder) Prepare() { so.advance(SellerPreparing) }

// Ship は、発送したことにする。
func (so *SellerOrder) Ship(t Tracking, at time.Time) {
	so.advance(SellerShipped)
	so.Delivery.ShippedAt = at
	so.Track(t, at)
}

// Track は送り状を決める。もっと新しいものが届いていれば変えない。
func (so *SellerOrder) Track(t Tracking, at time.Time) {
	if at.After(so.Delivery.TrackedAt) {
		so.Delivery.Tracking, so.Delivery.TrackedAt = t, at
	}
}

// Deliver は、配達が済んだことにする。
func (so *SellerOrder) Deliver(at time.Time) {
	so.advance(SellerDelivered)
	so.Delivery.DeliveredAt = at
}

func (so *SellerOrder) advance(to SellerStatus) {
	if now, ok := sellerStep[so.Status]; ok && now < sellerStep[to] {
		so.Status = to
	}
}
