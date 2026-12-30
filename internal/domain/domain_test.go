package domain

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func fixture() ([]Item, map[string]Offer, map[string]Shop, map[string]int64) {
	return []Item{{SKUID: "tea", Quantity: 2}, {SKUID: "cup", Quantity: 1}, {SKUID: "cake", Quantity: 3}},
		map[string]Offer{
			"tea":  {SKUID: "tea", ShopID: "a", UnitPrice: 500, Tax: TaxReduced, Purchasable: true},
			"cup":  {SKUID: "cup", ShopID: "b", UnitPrice: 1980, Tax: TaxStandard, Purchasable: true},
			"cake": {SKUID: "cake", ShopID: "a", UnitPrice: 333, Tax: TaxReduced, Purchasable: true},
		},
		map[string]Shop{"a": {Name: "茶", AcceptingOrders: true, ShippingFee: 600, FreeThreshold: 2000}, "b": {Name: "器", AcceptingOrders: true, ShippingFee: 800}},
		map[string]int64{"tea": 10, "cup": 1, "cake": 3}
}

func TestCartTotals(t *testing.T) {
	items, offers, shops, stock := fixture()
	c := NewCart(items, offers, shops, stock)
	// a: 1000+999=1999 は無料の基準に1円足りない。
	if len(c.Shops) != 2 || c.Shops[0].Total() != 2599 || c.Shops[1].Total() != 2780 || c.Total() != 5379 || !c.Orderable() {
		t.Fatalf("got %+v", c)
	}
	shops["a"] = Shop{AcceptingOrders: true, ShippingFee: 600, FreeThreshold: 1999}
	if got := NewCart(items, offers, shops, stock).Shops[0].ShippingFee; got != 0 {
		t.Fatalf("送料が %d 円です", got)
	}
	if !c.Matches(items, 5379) || c.Matches(items, 5378) || c.Matches(items[:2], 5379) || c.Matches([]Item{{SKUID: "tea", Quantity: 2}, {SKUID: "cup", Quantity: 1}, {SKUID: "cake", Quantity: 2}}, 5379) {
		t.Fatal("確認した中身との比較が違います")
	}
}

func TestCartIssues(t *testing.T) {
	for want, change := range map[Issue]func(map[string]Offer, map[string]Shop, map[string]int64){
		IssueInsufficientQty: func(_ map[string]Offer, _ map[string]Shop, s map[string]int64) { s["tea"] = 1 },
		IssueOutOfStock:      func(_ map[string]Offer, _ map[string]Shop, s map[string]int64) { delete(s, "tea") },
		IssueNotPurchasable: func(o map[string]Offer, _ map[string]Shop, _ map[string]int64) {
			x := o["tea"]
			x.Purchasable = false
			o["tea"] = x
		},
	} {
		items, offers, shops, stock := fixture()
		change(offers, shops, stock)
		c := NewCart(items, offers, shops, stock)
		// 注文できない明細は金額に入れない。
		if l := c.Shops[0].Lines[0]; l.Issue != want || c.Orderable() || c.Shops[0].Total() != 999+600 {
			t.Errorf("%s: got %+v", want, c.Shops[0])
		}
	}
	items, offers, shops, stock := fixture()
	shops["a"] = Shop{ShippingFee: 600}
	if c := NewCart(items, offers, shops, stock); c.Orderable() || c.Shops[0].Total() != 0 {
		t.Fatalf("休止中の店舗の金額が残っています: %+v", c.Shops[0])
	}
	if NewCart(nil, nil, nil, nil).Orderable() {
		t.Fatal("空のカートを注文できます")
	}
}

func newOrder() *Order {
	n := 0
	id := func() string { n++; return fmt.Sprint("id", n) }
	return NewOrder(id, "N", "buyer", "", NewCart(fixture()), Address{}, time.Now())
}

func TestTaxIsRoundedOncePerRate(t *testing.T) {
	o := newOrder()
	a := o.SellerOrders[0].Taxes
	// 標準: 送料600 → 54.5。軽減: 1999 → 148.07。明細ごとに切り捨てると合わない。
	if len(a) != 2 || a[0] != (Tax{TaxStandard, 1000, 600, 54}) || a[1] != (Tax{TaxReduced, 800, 1999, 148}) {
		t.Fatalf("got %+v", a)
	}
	if o.Total != 5379 || o.SellerOrders[1].Taxes[0].Taxable != 2780 {
		t.Fatalf("got %+v", o)
	}
}

func TestCancelOneShop(t *testing.T) {
	o := newOrder()
	id := o.SellerOrders[0].ID
	if _, _, err := o.Cancel(id, ByBuyer, ""); !errors.Is(err, ErrNotCancelable) {
		t.Fatal(err)
	}
	o.Token = "x"
	if o.Confirm(); o.Token != "" {
		t.Fatal("トークンが残っています")
	}
	if _, _, err := o.Cancel(id, ByShop, ""); !errors.Is(err, ErrReasonRequired) {
		t.Fatal(err)
	}
	so, changed, err := o.Cancel(id, ByShop, "欠品")
	if err != nil || !changed || so.Status != SellerCanceled || o.SellerOrders[1].Status != SellerConfirmed {
		t.Fatalf("got %+v %v", o, err)
	}
	if so, changed, err := o.Cancel(id, ByBuyer, ""); err != nil || changed || so.CanceledBy != ByShop {
		t.Fatalf("got %+v %v %v", so, changed, err)
	}
	if _, _, err := o.Cancel("other", ByBuyer, ""); !errors.Is(err, ErrOrderNotFound) {
		t.Fatal(err)
	}
}

func TestAddress(t *testing.T) {
	ok := Address{Recipient: " 見本 花子 ", PostalCode: "1110032", Prefecture: "東京都", Line1: "台東区浅草1-1", Phone: "0312345678"}
	if a, err := ok.Validate(); err != nil || a.Recipient != "見本 花子" {
		t.Fatalf("got %+v %v", a, err)
	}
	for name, change := range map[string]func(*Address){
		"氏名":   func(a *Address) { a.Recipient = " " },
		"郵便番号": func(a *Address) { a.PostalCode = "111-0032" },
		"都道府県": func(a *Address) { a.Prefecture = "東京" },
		"番地":   func(a *Address) { a.Line1 = "" },
		"電話番号": func(a *Address) { a.Phone = "312345678" },
	} {
		a := ok
		change(&a)
		if _, err := a.Validate(); !errors.Is(err, ErrInvalidAddress) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
