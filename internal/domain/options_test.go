package domain

import (
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"
)

var (
	wrap    = Option{Name: "包装", Choices: map[string]int64{"なし": 0, "箱": 200}}
	engrave = Option{Name: "名入れ", Text: true, Required: true, MaxLength: 4, Extra: 500}
)

func answered(n int64, pairs ...string) Customization {
	c := Customization{Quantity: n}
	for i := 0; i < len(pairs); i += 2 {
		c.Answers = append(c.Answers, Answer{Option: pairs[i], Value: pairs[i+1]})
	}
	return c
}

func TestCustomize(t *testing.T) {
	options := []Option{wrap, engrave}
	got, err := Customize(options, 4, []Customization{answered(1, "名入れ", " 太郎 ", "包装", "箱"), answered(1, "名入れ", "花子"), answered(2, "包装", "箱", "名入れ", "太郎")})
	want := []Customization{
		{Quantity: 3, Answers: []Answer{{Option: "包装", Value: "箱", Extra: 200}, {Option: "名入れ", Value: "太郎", Extra: 500, Text: true}}},
		{Quantity: 1, Answers: []Answer{{Option: "名入れ", Value: "花子", Extra: 500, Text: true}}},
	}
	if err != nil || !reflect.DeepEqual(got, want) || extraOf(got) != 2600 {
		t.Fatalf("got %+v %v", got, err)
	}
	if got, err := Customize([]Option{wrap}, 2, []Customization{answered(2, "包装", "")}); err != nil || got != nil {
		t.Fatalf("何も選んでいないのに残りました: %+v %v", got, err)
	}
	for name, in := range map[string][]Customization{
		"必要なものがない":    nil,
		"数が合わない":      {answered(1, "名入れ", "太郎")},
		"長すぎる":        {answered(2, "名入れ", "見本太郎左")},
		"選べないもの":      {answered(2, "名入れ", "太郎", "包装", "袋")},
		"知らない選択肢":     {answered(2, "名入れ", "太郎", "のし", "お祝い")},
		"2回の答え":       {answered(2, "名入れ", "太郎", "名入れ", "花子")},
		"見えない文字":      {answered(2, "名入れ", "太\x00郎")},
		"負の数を混ぜて合わせる": {answered(3, "名入れ", "太郎"), answered(-1, "名入れ", "花子")},
	} {
		if _, err := Customize(options, 2, in); !errors.Is(err, ErrInvalidOptions) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// 大量に分けて送られても、比べ続けずに断る。
func TestCustomizeStopsEarly(t *testing.T) {
	in := make([]Customization, 200_000)
	for i := range in {
		in[i] = answered(1, "名入れ", strconv.Itoa(i%10_000))
	}
	began := time.Now()
	if _, err := Customize([]Option{engrave}, 2, in); !errors.Is(err, ErrInvalidOptions) || time.Since(began) > time.Second {
		t.Fatalf("got %v %v", err, time.Since(began))
	}
}

// 食品でも、選んだことで加わる額は標準税率にする。返品の内訳を足すと、注文の内訳に合う。
func TestExtraIsStandardRated(t *testing.T) {
	item := Item{SKUID: "tea", Quantity: 3, Customizations: []Customization{answered(1, "包装", "箱"), answered(2)}}
	offers := map[string]Offer{"tea": {SKUID: "tea", ShopID: "a", UnitPrice: 1000, Tax: TaxReduced, Purchasable: true, Options: []Option{wrap}}}
	c := NewCart([]Item{item}, offers, map[string]Shop{"a": {AcceptingOrders: true, ShippingFee: 600}}, map[string]int64{"tea": 3})
	if c.Total() != 3800 || !c.Orderable() || !c.Matches([]Item{item}, 3800) || c.Matches([]Item{{SKUID: "tea", Quantity: 3}}, 3800) {
		t.Fatalf("got %+v", c)
	}
	c.Shops[0].Discount = 320 // 10%引き
	o := NewOrder(func() string { return "id" }, "n", "b", "", c, Address{}, time.Now())
	so := &o.SellerOrders[0]
	if tx := so.Taxes; len(tx) != 2 || tx[0].Taxable != 600+180 || tx[1].Taxable != 2700 {
		t.Fatalf("内訳が違います: %+v", tx)
	}
	so.Status = SellerShipped
	sum := map[TaxCategory]int64{}
	for _, id := range []string{"1", "2"} {
		n := map[string]int64{"1": 1, "2": 2}[id]
		r, err := so.RequestReturn(Return{ID: id, Reason: ReasonDefective, Detail: "割れていました", Lines: []ReturnLine{{SKUID: "tea", Quantity: n}}}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = r.Approve()
		if r, err = so.CompleteReturn(id, map[string]int64{"tea": n}, ""); err != nil {
			t.Fatal(err)
		}
		r.Status = ReturnRefunded
		for _, x := range so.RefundTaxes(r) {
			sum[x.Category] += x.Taxable
		}
	}
	if sum[TaxReduced] != 2700 || sum[TaxStandard] != 780 {
		t.Fatalf("返品の内訳が違います: %v", sum)
	}
}

func TestPersonalizedIsNotReturnedForChangedMind(t *testing.T) {
	so := sold()
	so.Lines[0].Customizations = []Customization{{Quantity: 1, Answers: []Answer{{Option: "名入れ", Value: "太郎", Text: true}}}, {Quantity: 1}}
	if _, err := so.RequestReturn(asked(ReasonChangedMind, ReturnLine{SKUID: "x", Quantity: 1}), time.Now()); !errors.Is(err, ErrPersonalized) {
		t.Fatalf("got %v", err)
	}
	if _, err := so.RequestReturn(asked(ReasonDefective, ReturnLine{SKUID: "x", Quantity: 1}), time.Now()); err != nil {
		t.Fatal(err)
	}
}
