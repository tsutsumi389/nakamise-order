package main

import (
	"testing"

	"connectrpc.com/connect"
	eventv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/event/v1"
	fulfillmentv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/fulfillment/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/testkit"
	"google.golang.org/protobuf/proto"

	"github.com/tsutsumi389/nakamise-order/internal/usecase"
)

const discountGone = orderv1.OrderFailureReason_ORDER_FAILURE_REASON_DISCOUNT_UNAVAILABLE

func (e *env) priced(code string, points int64) *orderv1.Cart {
	e.t.Helper()
	res, err := e.buyer.GetCart(e.t.Context(), connect.NewRequest(&orderv1.GetCartRequest{CouponCode: code, Points: points}))
	if err != nil {
		e.t.Fatal(err)
	}
	return res.Msg.GetCart()
}

func (e *env) discounted(key, code string, points int64) *orderv1.PlaceOrderRequest {
	r := request(key, e.priced(code, points))
	r.CouponCode, r.Points = code, points
	return r
}

// a の店舗に 1600 円、b の店舗に 2300 円の注文。a は店舗のクーポン100円とモールの50円、ポイント500を使う。
func (e *env) placeDiscounted() *orderv1.Order {
	e.t.Helper()
	e.with(func() {
		e.balance = 500
		e.coupon = coupon{code: "HARU", shop: map[string]int64{"a": 100}, mall: map[string]int64{"a": 50, "b": 80}}
	})
	e.put(e.sku("a", 1000, 5), 1)
	e.put(e.sku("b", 1500, 5), 1)
	o := e.place(e.discounted("k", "HARU", 500)).GetOrder()
	wantStatus(e.t, o, confirmed, noReason)
	return o
}

// sent は、送った最後のイベントを m に読み込む。
func (e *env) sent(name string, m proto.Message) {
	e.t.Helper()
	var data []byte
	if err := e.app.DB.QueryRow(e.t.Context(), `SELECT data FROM kit.outbox WHERE subject LIKE '%' || $1 ORDER BY seq DESC LIMIT 1`, name).Scan(&data); err != nil {
		e.t.Fatal(err)
	}
	var env eventv1.Envelope
	if err := proto.Unmarshal(data, &env); err != nil {
		e.t.Fatal(err)
	}
	if err := env.GetPayload().UnmarshalTo(m); err != nil {
		e.t.Fatal(err)
	}
}

func TestDiscountedOrder(t *testing.T) {
	e := start(t)
	o := e.placeDiscounted()
	a, b := o.GetSellerOrders()[0], o.GetSellerOrders()[1]
	if a.GetTotalYen() != 1500 || a.GetDiscountYen() != 100 || a.GetMallDiscountYen() != 50 || a.GetPoints() != 500 || a.GetLines()[0].GetDiscountYen() != 100 {
		t.Fatalf("got %v", a)
	}
	// 1500-50-500 と 2300-80
	if b.GetTotalYen() != 2300 || o.GetTotalYen() != 950+2220 || e.charged != o.GetTotalYen() || o.GetCouponName() != "見本のクーポン" {
		t.Fatalf("got %v、与信 %d 円", o, e.charged)
	}
	if e.holds[o.GetId()].status != "confirmed" || e.balance != 0 {
		t.Fatalf("got %+v", e.holds[o.GetId()])
	}
	if _, err := e.buyer.CancelSellerOrder(t.Context(), connect.NewRequest(&orderv1.CancelSellerOrderRequest{SellerOrderId: a.GetId()})); err != nil {
		t.Fatal(err)
	}
	var got orderv1.SellerOrderCanceled
	if e.sent("SellerOrderCanceled", &got); got.GetRefundYen() != 950 || got.GetPoints() != 500 || got.GetMallDiscountYen() != 50 {
		t.Fatalf("got %v", &got)
	}
}

func TestDiscountedReturn(t *testing.T) {
	e := start(t)
	o := e.placeDiscounted()
	id := o.GetSellerOrders()[1].GetId()
	e.exec(`UPDATE seller_orders SET status = 'shipped', shipped_at = now()`)
	res, err := e.buyer.RequestReturn(t.Context(), connect.NewRequest(&orderv1.RequestReturnRequest{
		SellerOrderId: id, Reason: orderv1.ReturnReason_RETURN_REASON_DEFECTIVE, Detail: "欠けていました", IdempotencyKey: "r",
		Lines: []*orderv1.RequestReturnLine{{SkuId: o.GetSellerOrders()[1].GetLines()[0].GetSkuId(), Quantity: 1}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	r := res.Msg.GetOrder().GetSellerOrders()[1].GetReturns()[0]
	if _, err := e.shop("b").ApproveReturn(t.Context(), connect.NewRequest(&orderv1.ApproveReturnRequest{ShopId: "b", ReturnId: r.GetId()})); err != nil {
		t.Fatal(err)
	}
	e.publish("b", &fulfillmentv1.ReturnInspected{ReturnId: r.GetId(), Lines: []*fulfillmentv1.InspectedLine{{SkuId: r.GetLines()[0].GetSkuId(), AcceptedQuantity: 1}}})
	testkit.Eventually(t, "返金の額", func() bool { return e.get(o.GetId()).GetSellerOrders()[1].GetReturns()[0].GetRefundYen() == 2220 })
	var got orderv1.ReturnCompleted
	if e.sent("ReturnCompleted", &got); got.GetMallDiscountYen() != 80 || got.GetPoints() != 0 || got.GetTaxes()[0].GetTaxableYen() != 2300 {
		t.Fatalf("got %v", &got)
	}
}

func TestUnavailableDiscountIsNotOrdered(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 5)
	e.with(func() { e.balance = 300; e.coupon = coupon{code: "HARU", shop: map[string]int64{"a": 100}} })
	e.put(x, 1)
	if c := e.priced("NONE", 0); c.GetCouponIssue() != orderv1.CouponIssue_COUPON_ISSUE_NOT_FOUND || c.GetTotalYen() != 1600 || c.GetPointsBalance() != 300 {
		t.Fatalf("got %v", c)
	}
	// 値引きのない額を確認していても、使えないクーポンが付いていれば注文しない。
	if got := e.place(e.discounted("k1", "NONE", 0)); got.GetOrder() != nil {
		t.Fatalf("got %v", got)
	}
	if got := e.place(e.discounted("k2", "", 400)); got.GetOrder() != nil || got.GetChangedCart().GetPoints() != 300 {
		t.Fatalf("got %v", got)
	}
	r := e.discounted("k3", "HARU", 300)
	e.with(func() { e.down["hold"] = true })
	o := e.place(r).GetOrder() // つながらない間は、支払いを始めずに待つ
	wantStatus(t, o, awaiting, noReason)
	if len(e.payments) != 0 {
		t.Fatal("ポイントを押さえる前に、支払いを始めました")
	}
	// 待つ間に、別の注文でポイントを使った。
	e.with(func() { e.down["hold"] = false; e.balance = 0 })
	if got := e.resume(o.GetId()); got.GetFailureReason() != discountGone || e.available(x) != 5 || len(e.payments) != 0 {
		t.Fatalf("got %v", got)
	}
	_, err := e.buyer.GetCart(t.Context(), connect.NewRequest(&orderv1.GetCartRequest{Points: -1}))
	wantCode(t, "負のポイント", err, connect.CodeInvalidArgument)
}

func TestDeclinedReturnsPoints(t *testing.T) {
	e := start(t)
	e.put(e.sku("a", 1000, 5), 1)
	e.with(func() {
		e.balance = 300
		e.onAuthorize = usecase.Payment{Status: usecase.PaymentFailed, Reason: "payment_declined"}
	})
	wantStatus(t, e.place(e.discounted("k", "", 300)).GetOrder(), failed, declined)
	if e.balance != 300 {
		t.Fatalf("ポイントが %d です", e.balance)
	}
}

// 認証の間に、押さえた値引きがなくなっていたら、請求しない。
func TestDiscountLostDuringAuthentication(t *testing.T) {
	e := start(t)
	e.put(e.sku("a", 1000, 5), 1)
	e.with(func() {
		e.balance = 300
		e.onAuthorize = usecase.Payment{Status: usecase.PaymentRequiresAction, ActionURL: "https://bank.example.com/3ds"}
	})
	o := e.place(e.discounted("k", "", 300)).GetOrder()
	e.with(func() { e.holds[o.GetId()].status = "released" })
	e.setPayment(o.GetId(), usecase.PaymentAuthorized, "")
	wantStatus(t, e.resume(o.GetId()), failed, discountGone)
	if e.payments[o.GetId()].Status != usecase.PaymentCanceled {
		t.Fatal("与信が残っています")
	}
}

// クーポンもポイントも使わない注文は、promotion が止まっていても受け付ける。ログインの前は promotion を呼ばない。
func TestWithoutPromotion(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 5)
	e.put(x, 1)
	e.with(func() { e.down["quote"], e.down["hold"], e.down["confirmDiscount"] = true, true, true })
	wantStatus(t, e.place(e.discounted("k", "", 0)).GetOrder(), confirmed, noReason)
	e.put(x, 1)
	if _, err := e.buyer.GetCart(t.Context(), connect.NewRequest(&orderv1.GetCartRequest{Points: 100})); err == nil {
		t.Fatal("ポイントを使えないのに、カートを返しました")
	}
	calls := e.calls["quote"]
	e.buyer = e.as(authn.Principal{Subject: "guest", Kind: authn.KindGuest})
	e.put(x, 1)
	if c := e.priced("HARU", 100); c.GetTotalYen() != 1600 || e.calls["quote"] != calls {
		t.Fatalf("got %v", c)
	}
}
