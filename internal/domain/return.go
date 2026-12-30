package domain

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// returnWindow は、配達が済んでから返品を申し込める長さ。
const returnWindow = 14 * 24 * time.Hour

var (
	ErrNotReturnable     = errors.New("この注文は、いま返品を申し込めません")
	ErrInvalidReturn     = errors.New("返品する商品と数、理由、説明（1から500文字）を正しく入力してください")
	ErrPersonalized      = errors.New("文字を入れた商品は、お客さまの都合では返品できません")
	ErrReturnNotFound    = errors.New("返品が見つかりません")
	ErrReturnAnswered    = errors.New("この返品には、すでに返事をしています")
	ErrReturnNotApproved = errors.New("認めていない返品の検品結果が届きました")
)

// ReturnStatus は返品の状態。
type ReturnStatus string

const (
	ReturnRequested   ReturnStatus = "requested" // 店舗の返事を待っている
	ReturnApproved    ReturnStatus = "approved"  // 商品が戻るのを待っている
	ReturnRejected    ReturnStatus = "rejected"
	ReturnRefunding   ReturnStatus = "refunding"
	ReturnRefunded    ReturnStatus = "refunded"
	ReturnNotAccepted ReturnStatus = "not_accepted" // 検品の結果、返金しない
)

// ReturnReason は返品の理由。
type ReturnReason string

const (
	ReasonDefective   ReturnReason = "defective"
	ReasonWrongItem   ReturnReason = "wrong_item"
	ReasonChangedMind ReturnReason = "changed_mind"
)

// shopFault は、店舗の責任による返品かを返す。知らない理由は ok が false。
func (r ReturnReason) shopFault() (fault, ok bool) {
	switch r {
	case ReasonDefective, ReasonWrongItem:
		return true, true
	case ReasonChangedMind:
		return false, true
	}
	return false, false
}

// ReturnLine は、返品する1つの商品。
type ReturnLine struct {
	SKUID    string `json:"sku_id"`
	Quantity int64  `json:"quantity"`
	Accepted int64  `json:"accepted"` // 検品で受け入れた数
}

// Return は、1回の返品。
type Return struct {
	ID          string
	Key         string
	Status      ReturnStatus
	Reason      ReturnReason
	Detail      string
	Lines       []ReturnLine
	ShopNote    string // 断る理由か、検品で気付いたこと
	Refund      int64  // カードに返す額
	Points      int64  // 戻すポイント
	Mall        int64  // モールが負担していた値引き。お客さまには返さない
	RequestedAt time.Time
}

// Value は、返品した商品の額。
func (r *Return) Value() int64 { return r.Refund + r.Points + r.Mall }

// SameRequest は、同じ内容の申し込みかを返す。
func (r *Return) SameRequest(o *Return) bool {
	return r.Reason == o.Reason && r.Detail == o.Detail && slices.EqualFunc(r.Lines, o.Lines, func(a, b ReturnLine) bool {
		return a.SKUID == b.SKUID && a.Quantity == b.Quantity
	})
}

// Returnable は、いま返品を申し込めるかを返す。
func (so *SellerOrder) Returnable(now time.Time) bool {
	if so.Status != SellerShipped && so.Status != SellerDelivered {
		return false
	}
	if at := so.Delivery.DeliveredAt; !at.IsZero() && now.After(at.Add(returnWindow)) {
		return false
	}
	for _, r := range so.Returns {
		if r.Status == ReturnRequested || r.Status == ReturnApproved {
			return false
		}
	}
	for _, l := range so.Lines {
		if l.Quantity > so.returned(l.SKUID) {
			return true
		}
	}
	return false
}

// returned は、これまでの返品で受け入れた数。
func (so *SellerOrder) returned(sku string) (n int64) {
	for _, r := range so.Returns {
		for _, l := range r.Lines {
			if l.SKUID == sku {
				n += l.Accepted
			}
		}
	}
	return n
}

// RequestReturn は返品を申し込む。
func (so *SellerOrder) RequestReturn(r Return, now time.Time) (*Return, error) {
	if !so.Returnable(now) {
		return nil, ErrNotReturnable
	}
	r.Detail = strings.TrimSpace(r.Detail)
	if _, ok := r.Reason.shopFault(); !ok || !between(r.Detail, 1, 500) || len(r.Lines) == 0 {
		return nil, ErrInvalidReturn
	}
	seen := map[string]bool{}
	for _, l := range r.Lines {
		i := slices.IndexFunc(so.Lines, func(o Line) bool { return o.SKUID == l.SKUID })
		if i < 0 || seen[l.SKUID] || l.Quantity < 1 || l.Quantity > so.Lines[i].Quantity-so.returned(l.SKUID) {
			return nil, ErrInvalidReturn
		}
		if r.Reason == ReasonChangedMind && so.Lines[i].personalized() {
			return nil, ErrPersonalized
		}
		seen[l.SKUID] = true
	}
	r.Status, r.RequestedAt = ReturnRequested, now
	so.Returns = slices.Insert(so.Returns, 0, r)
	return &so.Returns[0], nil
}

// Return は、IDの返品を返す。なければ nil。
func (so *SellerOrder) Return(id string) *Return {
	for i := range so.Returns {
		if so.Returns[i].ID == id {
			return &so.Returns[i]
		}
	}
	return nil
}

// Approve は返品を認める。認めていれば changed は false。
func (r *Return) Approve() (changed bool, err error) {
	switch r.Status {
	case ReturnRequested:
		r.Status = ReturnApproved
		return true, nil
	case ReturnApproved:
		return false, nil
	}
	return false, ErrReturnAnswered
}

// Reject は返品を断る。断っていれば changed は false。
func (r *Return) Reject(reason string) (changed bool, err error) {
	reason = strings.TrimSpace(reason)
	switch {
	case !between(reason, 1, 200):
		return false, ErrReasonRequired
	case r.Status == ReturnRejected:
		return false, nil
	case r.Status != ReturnRequested:
		return false, ErrReturnAnswered
	}
	r.Status, r.ShopNote = ReturnRejected, reason
	return true, nil
}

// returnedNet は、受け入れた商品の、店舗の値引きの後の金額を税区分ごとに返す。r は最後に検品した返品であること。
func (so *SellerOrder) returnedNet(r *Return) map[TaxCategory]int64 {
	net := map[TaxCategory]int64{}
	for _, l := range so.Lines {
		for _, rl := range r.Lines {
			if rl.SKUID == l.SKUID {
				n, before := so.returned(l.SKUID), map[TaxCategory]int64{}
				l.addNet(net, n)
				l.addNet(before, n-rl.Accepted)
				for c, yen := range before {
					net[c] -= yen
				}
			}
		}
	}
	return net
}

// RefundTaxes は、返品した商品の額の、税率ごとの内訳。
func (so *SellerOrder) RefundTaxes(r *Return) []Tax {
	net := so.returnedNet(r)
	shipping := r.Value()
	for _, n := range net {
		shipping -= n
	}
	net[TaxStandard] += shipping
	return taxesOf(net)
}

// CompleteReturn は、検品で受け入れた数から返金の額を決める。
// 送料は、店舗の責任で、この店舗の商品をすべて返したときだけ返す。
func (so *SellerOrder) CompleteReturn(id string, accepted map[string]int64, note string) (*Return, error) {
	r := so.Return(id)
	if r == nil {
		return nil, ErrReturnNotFound
	}
	if r.Status != ReturnApproved {
		return nil, ErrReturnNotApproved
	}
	for i := range r.Lines {
		l := &r.Lines[i]
		l.Accepted = min(max(accepted[l.SKUID], 0), l.Quantity)
	}
	var value int64
	for _, n := range so.returnedNet(r) {
		value += n
	}
	all := true
	for _, l := range so.Lines {
		all = all && so.returned(l.SKUID) == l.Quantity
	}
	if fault, _ := r.Reason.shopFault(); fault && all && value > 0 {
		value += so.ShippingFee
	}
	so.split(r, value)
	r.ShopNote = note
	switch {
	case value == 0:
		r.Status = ReturnNotAccepted
	case r.Refund == 0: // カードに返す額がないので、payment を待たない
		r.Status = ReturnRefunded
	default:
		r.Status = ReturnRefunding
	}
	return r, nil
}

// split は、返品した商品の額を、カード、ポイント、モールが負担した値引きに分ける。
// モールの値引きは割合で分け、残りは、カードで支払った額まではカードに返し、それを超える分をポイントで返す。
// これまでの返品との合計で計算し、すべて返すと支払ったときの内訳に合うようにする。
func (so *SellerOrder) split(r *Return, value int64) {
	if value == 0 {
		return
	}
	var before Return
	for _, old := range so.Returns {
		before.Refund, before.Points, before.Mall = before.Refund+old.Refund, before.Points+old.Points, before.Mall+old.Mall
	}
	sum := before.Value() + value
	mall := so.Mall * sum / so.Total
	cash := min(sum-mall, so.Charge())
	r.Refund, r.Points, r.Mall = cash-before.Refund, sum-mall-cash-before.Points, mall-before.Mall
}
