package domain

import (
	"fmt"
	"testing"
	"time"
)

func discounted(shops map[string]ShopDiscount) *Order {
	c := NewCart(fixture())
	c.Apply(Discount{Shops: shops})
	n := 0
	return NewOrder(func() string { n++; return fmt.Sprint("id", n) }, "N", "buyer", "HARU", c, Address{}, time.Now())
}

func TestDiscountedOrder(t *testing.T) {
	o := discounted(map[string]ShopDiscount{"a": {Discount: 100, Mall: 50, Points: 200}, "b": {Mall: 80}})
	a := o.SellerOrders[0]
	// a: 1000+999+600-100=2499。明細の値引きは 50 と 50。
	if a.Total != 2499 || a.Charge() != 2249 || o.Total != 2249+2700 || a.Lines[0].Discount != 50 || a.Lines[1].Discount != 50 {
		t.Fatalf("got %+v", a)
	}
	// 税額は、店舗の値引きだけを引いて計算する。
	if a.Taxes[0].Taxable != 600 || a.Taxes[1].Taxable != 1899 {
		t.Fatalf("got %+v", a.Taxes)
	}
	r, ok := o.DiscountRequest()
	if !ok || r.Points != 200 || r.Coupon != "HARU" || len(r.Shops) != 2 || r.Shops[0].ItemsTotal != 1999 {
		t.Fatalf("got %+v", r)
	}
	if _, ok := newOrder().DiscountRequest(); ok {
		t.Fatal("何も使わない注文で、値引きを押さえようとします")
	}
}

// どう分けて返しても、すべて返すと、支払ったときの内訳にちょうど戻る。
func TestDiscountedReturnInParts(t *testing.T) {
	for _, d := range []ShopDiscount{{}, {Discount: 101, Mall: 77, Points: 333}, {Points: 1500}, {Discount: 7, Mall: 1100}, {Mall: 599, Points: 1900}} {
		so := discounted(map[string]ShopDiscount{"a": d}).SellerOrders[0]
		so.Status = SellerShipped
		var sum Return
		for i, sku := range []string{"cake", "tea", "cake", "tea", "cake"} {
			r, err := so.RequestReturn(asked(ReasonDefective, ReturnLine{SKUID: sku, Quantity: 1}), time.Now())
			if err != nil {
				t.Fatal(err)
			}
			_, _ = r.Approve()
			if r, err = so.CompleteReturn("r", map[string]int64{sku: 1}, ""); err != nil {
				t.Fatal(err)
			}
			if r.Refund < 0 || r.Points < 0 || r.Mall < 0 || (r.Refund == 0) != (r.Status == ReturnRefunded) {
				t.Fatalf("%+v の %d 回目: got %+v", d, i, r)
			}
			var taxable int64
			for _, tax := range so.RefundTaxes(r) {
				taxable += tax.Taxable
			}
			if taxable != r.Value() {
				t.Fatalf("%+v の %d 回目: 税率ごとの内訳の合計が %d 円です: %+v", d, i, taxable, r)
			}
			sum.Refund, sum.Points, sum.Mall = sum.Refund+r.Refund, sum.Points+r.Points, sum.Mall+r.Mall
			so.Returns[0].ID = "done"
		}
		if sum.Refund != so.Charge() || sum.Points != d.Points || sum.Mall != d.Mall {
			t.Errorf("%+v: 返した合計が %+v です", d, sum)
		}
	}
}
