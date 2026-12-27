package domain

import (
	"errors"
	"testing"
	"time"
)

func sold() *SellerOrder {
	line := func(sku string, price, n int64) Line {
		return Line{Offer: Offer{SKUID: sku, UnitPrice: price, Tax: TaxStandard}, Quantity: n}
	}
	return &SellerOrder{ID: "so", Status: SellerShipped, ShippingFee: 600, Total: 3100, Lines: []Line{line("x", 1000, 2), line("y", 500, 1)}}
}

func asked(reason ReturnReason, lines ...ReturnLine) Return {
	return Return{ID: "r", Reason: reason, Detail: "欠けていました", Lines: lines}
}

func TestReturnRefund(t *testing.T) {
	x2, y1 := ReturnLine{SKUID: "x", Quantity: 2}, ReturnLine{SKUID: "y", Quantity: 1}
	for name, c := range map[string]struct {
		reason   ReturnReason
		lines    []ReturnLine
		accepted map[string]int64
		want     int64
		status   ReturnStatus
	}{
		"店舗の責任で全部":   {ReasonDefective, []ReturnLine{x2, y1}, map[string]int64{"x": 2, "y": 1}, 3100, ReturnRefunding},
		"お客さまの都合で全部": {ReasonChangedMind, []ReturnLine{x2, y1}, map[string]int64{"x": 2, "y": 1}, 2500, ReturnRefunding},
		"店舗の責任で一部":   {ReasonWrongItem, []ReturnLine{x2}, map[string]int64{"x": 2}, 2000, ReturnRefunding},
		"一部だけ受け入れる":  {ReasonDefective, []ReturnLine{x2, y1}, map[string]int64{"x": 1}, 1000, ReturnRefunding},
		"多すぎる検品の数":   {ReasonDefective, []ReturnLine{y1}, map[string]int64{"y": 9}, 500, ReturnRefunding},
		"受け入れない":     {ReasonDefective, []ReturnLine{y1}, nil, 0, ReturnNotAccepted},
	} {
		so := sold()
		r, err := so.RequestReturn(asked(c.reason, c.lines...), time.Now())
		if err != nil {
			t.Fatal(name, err)
		}
		if _, err := so.CompleteReturn("r", c.accepted, ""); !errors.Is(err, ErrReturnNotApproved) {
			t.Fatalf("%s: 認める前に返金が決まりました: %v", name, err)
		}
		if _, err := r.Approve(); err != nil {
			t.Fatal(name, err)
		}
		if r, err = so.CompleteReturn("r", c.accepted, "メモ"); err != nil || r.Refund != c.want || r.Status != c.status {
			t.Errorf("%s: got %+v %v", name, r, err)
		}
		var sum int64
		for _, tax := range so.RefundTaxes(r) {
			sum += tax.Taxable
		}
		if sum != c.want {
			t.Errorf("%s: 税率ごとの内訳の合計が %d 円です", name, sum)
		}
	}
}

// 分けて返しても、返金の合計は支払った額を超えない。
func TestReturnInParts(t *testing.T) {
	so, total := sold(), int64(0)
	for _, l := range []ReturnLine{{SKUID: "x", Quantity: 1}, {SKUID: "x", Quantity: 1}, {SKUID: "y", Quantity: 1}} {
		r, err := so.RequestReturn(asked(ReasonDefective, l), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if so.Returnable(time.Now()) {
			t.Fatal("進めている返品があるのに、申し込めます")
		}
		_, _ = r.Approve()
		if r, err = so.CompleteReturn("r", map[string]int64{l.SKUID: 1}, ""); err != nil {
			t.Fatal(err)
		}
		total += r.Refund
		so.Returns[0].ID = "done"
	}
	if total != 3100 || so.Returnable(time.Now()) {
		t.Fatalf("返金の合計が %d 円です", total)
	}
}

func TestInvalidReturn(t *testing.T) {
	now := time.Now()
	for name, r := range map[string]Return{
		"商品なし":    asked(ReasonDefective),
		"ない商品":    asked(ReasonDefective, ReturnLine{SKUID: "z", Quantity: 1}),
		"多すぎる":    asked(ReasonDefective, ReturnLine{SKUID: "x", Quantity: 3}),
		"0個":      asked(ReasonDefective, ReturnLine{SKUID: "x"}),
		"同じ商品が2回": asked(ReasonDefective, ReturnLine{SKUID: "x", Quantity: 1}, ReturnLine{SKUID: "x", Quantity: 1}),
		"知らない理由":  asked("", ReturnLine{SKUID: "x", Quantity: 1}),
		"説明が空白だけ": {Reason: ReasonDefective, Detail: "  ", Lines: []ReturnLine{{SKUID: "x", Quantity: 1}}},
	} {
		if _, err := sold().RequestReturn(r, now); !errors.Is(err, ErrInvalidReturn) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	so := sold()
	so.Deliver(now.Add(-returnWindow - time.Minute))
	if _, err := so.RequestReturn(asked(ReasonDefective, ReturnLine{SKUID: "x", Quantity: 1}), now); !errors.Is(err, ErrNotReturnable) {
		t.Errorf("期限の後: got %v", err)
	}
	so = sold()
	so.Status = SellerPreparing
	if so.Returnable(now) {
		t.Error("発送の前に返品できます")
	}
}

// 発送の知らせは、どの順番で届いても同じ結果になる。
func TestDeliveryInAnyOrder(t *testing.T) {
	at := time.Now()
	steps := []func(*SellerOrder){
		(*SellerOrder).Prepare,
		func(so *SellerOrder) { so.Ship(Tracking{Number: "1"}, at) },
		func(so *SellerOrder) { so.Track(Tracking{Number: "2"}, at.Add(time.Minute)) },
		func(so *SellerOrder) { so.Deliver(at.Add(time.Hour)) },
	}
	var try func(rest []int, order []int)
	try = func(rest, order []int) {
		if len(rest) > 0 {
			for i := range rest {
				next := append(append([]int{}, rest[:i]...), rest[i+1:]...)
				try(next, append(append([]int{}, order...), rest[i]))
			}
			return
		}
		so := &SellerOrder{Status: SellerConfirmed}
		for _, i := range order {
			steps[i](so)
		}
		if so.Status != SellerDelivered || so.Delivery.Number != "2" || !so.Delivery.ShippedAt.Equal(at) {
			t.Errorf("%v の順: got %+v", order, so)
		}
	}
	try([]int{0, 1, 2, 3}, nil)

	so := &SellerOrder{Status: SellerCanceled}
	so.Prepare()
	if so.Status != SellerCanceled {
		t.Error("取り消した注文が動きました")
	}
}
