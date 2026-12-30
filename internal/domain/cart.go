// Package domain は、カート、注文、店舗別注文のルールを持つ。DBや通信には依存しない。
package domain

import "errors"

const (
	MaxQuantity  = 99
	MaxCartLines = 50
)

var (
	ErrInvalidQuantity = errors.New("数量は0から99です")
	ErrCartFull        = errors.New("カートに入れられるのは50種類までです")
	ErrNotPurchasable  = errors.New("この商品は、いま購入できません")
)

// TaxCategory は消費税の区分。
type TaxCategory string

const (
	TaxStandard TaxCategory = "standard"
	TaxReduced  TaxCategory = "reduced"
)

// Issue は、カートの明細をそのままでは注文できない理由。
type Issue string

const (
	IssueNone            Issue = ""
	IssueNotPurchasable  Issue = "not_purchasable"
	IssueOutOfStock      Issue = "out_of_stock"
	IssueInsufficientQty Issue = "insufficient_stock"
	IssueOptionsChanged  Issue = "options_changed"
)

// Item は、カートに入れたSKUと数量。
type Item struct {
	SKUID          string
	Quantity       int64
	Customizations []Customization `json:",omitempty"`
}

// Offer は、いまの商品の情報。
type Offer struct {
	SKUID, ProductID, ShopID string
	ProductName, SKUName     string
	ImageURL                 string
	UnitPrice                int64
	Tax                      TaxCategory
	Purchasable              bool
	Options                  []Option // 注文の写しでは空
}

// Shop は、いまの店舗の情報。
type Shop struct {
	Name            string
	AcceptingOrders bool
	ShippingFee     int64
	RegionalFees    map[string]int64 // 送料が違う都道府県
	FeeVaries       bool             // 届け先が決まらず、送料が変わることがある
	FreeThreshold   int64            // 0 なら送料無料にしない
	ShipBy          string           // いま注文したときの発送の期限。約束がなければ空
}

// To は、届け先の都道府県の送料にする。決まっていなければ、基本の送料のままにする。
func (s Shop) To(prefecture string) Shop {
	if fee, ok := s.RegionalFees[prefecture]; ok {
		s.ShippingFee = fee
	}
	s.FeeVaries = prefecture == "" && len(s.RegionalFees) > 0
	return s
}

// Line は、商品の情報と数量。注文では、注文したときの写しになる。
type Line struct {
	Offer
	Quantity       int64
	Customizations []Customization
	Extra          int64 // 選んだことで加わる額の合計
	Discount       int64 // 店舗が負担するクーポンの値引きのうち、この明細の分
}

// Amount は、値引きの前の明細の金額。
func (l Line) Amount() int64 { return l.UnitPrice*l.Quantity + l.Extra }

// net は、n 個分の、店舗の値引きの後の金額。端数は、すべての数を足すと明細の金額に合うように切り捨てる。
func (l Line) net(n int64) int64 { return (l.Amount() - l.Discount) * n / l.Quantity }

// addNet は、n 個分の店舗の値引きの後の金額を、税区分ごとの額に加える。
// 選んだことで加わる額は、別に代金をもらう包装や名入れなので、食品でも標準税率にする。
func (l Line) addNet(net map[TaxCategory]int64, n int64) {
	all := l.net(n)
	extra := all * l.Extra / l.Amount()
	net[TaxStandard] += extra
	net[l.Tax] += all - extra
}

// CartLine はカートの1明細。
type CartLine struct {
	Line
	Issue     Issue
	Available int64
}

// CartShop は、カートのうち1店舗の分。金額は、注文できない明細を除いて計算する。
type CartShop struct {
	ID, Name    string
	Lines       []CartLine
	ItemsTotal  int64
	ShippingFee int64
	FeeVaries   bool
	ShipBy      string
	ShopDiscount
}

// Total は店舗の売上。モールが負担する値引きとポイントは引かない。
func (s CartShop) Total() int64 { return s.ItemsTotal + s.ShippingFee - s.Discount }

// Cart は、いまの価格、送料、在庫で計算したカート。
type Cart struct {
	Shops []CartShop
	// Promotion は、クーポンとポイントの計算の結果。店舗ごとの値引きは Shops に入れる。
	Promotion Promotion
}

// NewCart はカートを計算する。明細は items の順、店舗は最初に入れた商品の順に並べる。
func NewCart(items []Item, offers map[string]Offer, shops map[string]Shop, stock map[string]int64) *Cart {
	c := &Cart{}
	index := map[string]int{}
	for _, it := range items {
		o, ok := offers[it.SKUID]
		if !ok {
			continue // 商品は消さない決まりなので、通常は起きない
		}
		i, ok := index[o.ShopID]
		if !ok {
			i = len(c.Shops)
			index[o.ShopID] = i
			c.Shops = append(c.Shops, CartShop{ID: o.ShopID, Name: shops[o.ShopID].Name, ShipBy: shops[o.ShopID].ShipBy})
		}
		l := CartLine{Line: Line{Offer: o, Quantity: it.Quantity, Customizations: it.Customizations}, Available: max(stock[it.SKUID], 0)}
		answers, err := Customize(o.Options, it.Quantity, it.Customizations)
		if err == nil {
			l.Customizations, l.Extra = answers, extraOf(answers)
		}
		switch {
		case !o.Purchasable || !shops[o.ShopID].AcceptingOrders:
			l.Issue = IssueNotPurchasable
		case err != nil:
			l.Issue = IssueOptionsChanged
		case l.Available == 0:
			l.Issue = IssueOutOfStock
		case l.Available < it.Quantity:
			l.Issue = IssueInsufficientQty
		default:
			c.Shops[i].ItemsTotal += l.Amount()
		}
		c.Shops[i].Lines = append(c.Shops[i].Lines, l)
	}
	for i := range c.Shops {
		s, rule := &c.Shops[i], shops[c.Shops[i].ID]
		if s.ItemsTotal > 0 && (rule.FreeThreshold == 0 || s.ItemsTotal < rule.FreeThreshold) {
			s.ShippingFee, s.FeeVaries = rule.ShippingFee, rule.FeeVaries
		}
	}
	return c
}

// Total は、カードで支払う額。
func (c *Cart) Total() (total int64) {
	for _, s := range c.Shops {
		total += s.Total() - s.Mall - s.Points
	}
	return total
}

// Orderable は、空でなく、すべての明細を注文できるかを返す。
func (c *Cart) Orderable() bool {
	for _, s := range c.Shops {
		for _, l := range s.Lines {
			if l.Issue != IssueNone {
				return false
			}
		}
	}
	return c.Total() > 0
}

// Matches は、お客さまが確認した中身と支払額が、いまのカートと同じかを返す。
func (c *Cart) Matches(items []Item, total int64) bool {
	want := make(map[string]Item, len(items))
	for _, it := range items {
		want[it.SKUID] = it
	}
	n := 0
	for _, s := range c.Shops {
		for _, l := range s.Lines {
			if w := want[l.SKUID]; w.Quantity != l.Quantity || !sameAnswers(w.Customizations, l.Customizations) {
				return false
			}
			n++
		}
	}
	return n == len(items) && total == c.Total()
}
