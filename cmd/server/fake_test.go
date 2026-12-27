package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"uuid"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
	"github.com/tsutsumi389/nakamise-order/internal/usecase"
)

var errDown = errors.New("つながりません")

// fake は、他のサービスの代わり。本物と同じく、同じ鍵の依頼は1回だけ行う。
type fake struct {
	mu           sync.Mutex
	offers       map[string]domain.Offer
	shops        map[string]domain.Shop
	stock        map[string]int64
	reservations map[string]*reservation
	payments     map[string]*usecase.Payment // 注文のIDで引く

	// onAuthorize は与信の結果を決める。空なら通る。
	onAuthorize usecase.Payment
	// down に入れた操作は失敗する。lost に入れた操作は、行われるが返答が届かない。
	down, lost map[string]bool
	calls      map[string]int
	// packed は、店舗が発送の準備を始めた店舗別注文。shipped は発送したもの。
	packed, shipped map[string]bool
}

type reservation struct {
	id     string
	lines  map[string]int64
	status string // held、confirmed、ended
}

func newFake() *fake {
	return &fake{
		offers: map[string]domain.Offer{}, stock: map[string]int64{},
		shops: map[string]domain.Shop{
			"a": {Name: "店A", AcceptingOrders: true, ShippingFee: 600},
			"b": {Name: "店B", AcceptingOrders: true, ShippingFee: 800, FreeThreshold: 3000},
		},
		reservations: map[string]*reservation{}, payments: map[string]*usecase.Payment{},
		down: map[string]bool{}, lost: map[string]bool{}, calls: map[string]int{},
		packed: map[string]bool{}, shipped: map[string]bool{},
	}
}

func (f *fake) sku(shop string, price, stock int64) string {
	id := uuid.NewV7().String()
	f.with(func() {
		f.offers[id] = domain.Offer{
			SKUID: id, ProductID: uuid.NewV7().String(), ShopID: shop, ProductName: "品", SKUName: "並", ImageURL: "https://img.example.com/1.png",
			UnitPrice: price, Tax: domain.TaxStandard, Purchasable: true,
		}
		f.stock[id] = stock
	})
	return id
}

func (f *fake) with(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fake) available(sku string) (n int64) {
	f.with(func() { n = f.stock[sku] })
	return n
}

func (f *fake) do(name string, fn func() error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[name]++
	if f.down[name] {
		return errDown
	}
	if err := fn(); err != nil {
		return err
	}
	if f.lost[name] {
		return errDown
	}
	return nil
}

func (f *fake) Offers(context.Context, []string) (res map[string]domain.Offer, err error) {
	return res, f.do("offers", func() error { res = maps.Clone(f.offers); return nil })
}

func (f *fake) Shops(context.Context, []string) (res map[string]domain.Shop, err error) {
	return res, f.do("shops", func() error { res = maps.Clone(f.shops); return nil })
}

func (f *fake) Availability(context.Context, []string) (res map[string]int64, err error) {
	return res, f.do("availability", func() error { res = maps.Clone(f.stock); return nil })
}

func (f *fake) Reserve(_ context.Context, o *domain.Order, key string) (id string, ok bool, err error) {
	err = f.do("reserve", func() error {
		if r := f.reservations[key]; r != nil {
			id, ok = r.id, true
			return nil
		}
		r := &reservation{id: key, lines: map[string]int64{}, status: "held"}
		for _, so := range o.SellerOrders {
			for _, l := range so.Lines {
				r.lines[l.SKUID] = l.Quantity
			}
		}
		for sku, n := range r.lines {
			if f.stock[sku] < n {
				return nil
			}
		}
		for sku, n := range r.lines {
			f.stock[sku] -= n
		}
		f.reservations[key], id, ok = r, r.id, true
		return nil
	})
	return id, ok && err == nil, err
}

func (f *fake) ConfirmReservation(_ context.Context, id string) error {
	return f.do("confirm", func() error {
		if f.reservations[id].status == "ended" {
			return usecase.ErrReservationEnded
		}
		f.reservations[id].status = "confirmed"
		return nil
	})
}

func (f *fake) ReleaseReservation(_ context.Context, id string) error {
	return f.do("release", func() error { f.end(id); return nil })
}

func (f *fake) end(id string) {
	if r := f.reservations[id]; r.status != "ended" {
		r.status = "ended"
		for sku, n := range r.lines {
			f.stock[sku] += n
		}
	}
}

// expireReservations は、引当の期限が切れたことにする。
func (f *fake) expireReservations() {
	f.with(func() {
		for _, k := range slices.Collect(maps.Keys(f.reservations)) {
			f.end(k)
		}
	})
}

func (f *fake) Authorize(_ context.Context, o *domain.Order) (p usecase.Payment, err error) {
	err = f.do("authorize", func() error {
		if f.payments[o.ID] == nil {
			n := f.onAuthorize
			if n.Status == usecase.PaymentUnknown && !f.down["result"] {
				n.Status = usecase.PaymentAuthorized
			}
			n.ID = o.ID
			f.payments[o.ID] = &n
		}
		p = *f.payments[o.ID]
		return nil
	})
	return p, err
}

func (f *fake) pay(name, id string, fn func(*usecase.Payment)) (p usecase.Payment, err error) {
	err = f.do(name, func() error { fn(f.payments[id]); p = *f.payments[id]; return nil })
	return p, err
}

func (f *fake) SyncPayment(_ context.Context, id string) (usecase.Payment, error) {
	return f.pay("sync", id, func(*usecase.Payment) {})
}

func (f *fake) CapturePayment(_ context.Context, id string) (usecase.Payment, error) {
	return f.pay("capture", id, func(p *usecase.Payment) {
		if p.Status == usecase.PaymentAuthorized {
			p.Status = usecase.PaymentCaptured
		}
	})
}

func (f *fake) CancelPayment(_ context.Context, id string) (usecase.Payment, error) {
	return f.pay("cancel", id, func(p *usecase.Payment) {
		if p.Status < usecase.PaymentCaptured {
			p.Status, p.ActionURL = usecase.PaymentCanceled, ""
		}
	})
}

func (f *fake) StopShipment(_ context.Context, _, _ string, c usecase.CancelInput) error {
	return f.do("stop", func() error {
		switch {
		case f.shipped[c.SellerOrderID]:
			return domain.ErrShipped
		case f.packed[c.SellerOrderID] && c.By == domain.ByBuyer:
			return domain.ErrPreparing
		}
		return nil
	})
}

func (f *fake) setPayment(id string, s usecase.PaymentStatus, r domain.FailureReason) {
	f.with(func() { p := f.payments[id]; p.Status, p.ActionURL, p.Reason = s, "", r })
}
