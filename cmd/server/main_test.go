package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1/orderv1connect"
	paymentv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/payment/v1"
	"github.com/tsutsumi389/nakamise-service-kit/app"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/event"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"
	"github.com/tsutsumi389/nakamise-service-kit/testkit"

	"github.com/tsutsumi389/nakamise-order/db"
	"github.com/tsutsumi389/nakamise-order/internal/domain"
	"github.com/tsutsumi389/nakamise-order/internal/usecase"
)

type env struct {
	t   *testing.T
	app *app.App
	url string
	*fake
	buyer orderv1connect.OrderServiceClient
}

func start(t *testing.T) *env {
	e := &env{t: t, fake: newFake()}
	e.app, e.url = testkit.Serve(t, db.Migrations(), func(a *app.App) error { return setup(a, e.fake, []string{"https://shop.example.com"}) })
	e.buyer = e.as(authn.Principal{Subject: "buyer", Kind: authn.KindMember})
	return e
}

func (e *env) as(p authn.Principal) orderv1connect.OrderServiceClient {
	return orderv1connect.NewOrderServiceClient(http.DefaultClient, e.url, testkit.As(p))
}

func (e *env) shop(id string) orderv1connect.OrderServiceClient {
	return e.as(authn.Principal{Subject: "seller-" + id, Kind: authn.KindSeller, ShopIDs: []string{id}})
}

func (e *env) exec(q string) {
	e.t.Helper()
	if _, err := e.app.DB.Exec(e.t.Context(), q); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) count(q string) (n int) {
	e.t.Helper()
	if err := e.app.DB.QueryRow(e.t.Context(), q).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) put(sku string, n int64) *orderv1.Cart {
	e.t.Helper()
	res, err := e.buyer.SetCartItem(e.t.Context(), connect.NewRequest(&orderv1.SetCartItemRequest{SkuId: sku, Quantity: n}))
	if err != nil {
		e.t.Fatal(err)
	}
	return res.Msg.GetCart()
}

func request(key string, c *orderv1.Cart) *orderv1.PlaceOrderRequest {
	r := &orderv1.PlaceOrderRequest{
		ExpectedTotalYen: c.GetTotalYen(), PaymentMethodToken: "tok", ReturnUrl: "https://shop.example.com/orders/return", IdempotencyKey: key,
		ShippingAddress: &orderv1.ShippingAddress{RecipientName: "見本花子", PostalCode: "1110032", Prefecture: "東京都", AddressLine1: "台東区浅草1-1", PhoneNumber: "0312345678"},
	}
	for _, s := range c.GetShops() {
		for _, l := range s.GetLines() {
			r.Lines = append(r.Lines, &orderv1.PlaceOrderLine{SkuId: l.GetSkuId(), Quantity: l.GetQuantity()})
		}
	}
	return r
}

func (e *env) place(r *orderv1.PlaceOrderRequest) *orderv1.PlaceOrderResponse {
	e.t.Helper()
	res, err := e.buyer.PlaceOrder(e.t.Context(), connect.NewRequest(r))
	if err != nil {
		e.t.Fatal(err)
	}
	return res.Msg
}

func (e *env) get(id string) *orderv1.Order {
	e.t.Helper()
	res, err := e.buyer.GetOrder(e.t.Context(), connect.NewRequest(&orderv1.GetOrderRequest{OrderId: id}))
	if err != nil {
		e.t.Fatal(err)
	}
	return res.Msg.GetOrder()
}

func (e *env) resume(id string) *orderv1.Order {
	e.t.Helper()
	res, err := e.buyer.ResumeOrder(e.t.Context(), connect.NewRequest(&orderv1.ResumeOrderRequest{OrderId: id}))
	if err != nil {
		e.t.Fatal(err)
	}
	return res.Msg.GetOrder()
}

func wantCode(t *testing.T, what string, err error, want connect.Code) {
	t.Helper()
	if err == nil || connect.CodeOf(err) != want {
		t.Fatalf("%s: got %v, want %v", what, err, want)
	}
}

func wantStatus(t *testing.T, o *orderv1.Order, want orderv1.OrderStatus, reason orderv1.OrderFailureReason) {
	t.Helper()
	if o.GetStatus() != want || o.GetFailureReason() != reason {
		t.Fatalf("got %v %v, want %v %v", o.GetStatus(), o.GetFailureReason(), want, reason)
	}
}

const (
	awaiting  = orderv1.OrderStatus_ORDER_STATUS_AWAITING_PAYMENT
	confirmed = orderv1.OrderStatus_ORDER_STATUS_CONFIRMED
	failed    = orderv1.OrderStatus_ORDER_STATUS_FAILED

	noReason   = orderv1.OrderFailureReason_ORDER_FAILURE_REASON_UNSPECIFIED
	declined   = orderv1.OrderFailureReason_ORDER_FAILURE_REASON_PAYMENT_DECLINED
	expired    = orderv1.OrderFailureReason_ORDER_FAILURE_REASON_EXPIRED
	outOfStock = orderv1.OrderFailureReason_ORDER_FAILURE_REASON_OUT_OF_STOCK
)

// ログインの前でもカートは使えるが、注文は会員だけができる。
func TestGuestCannotOrder(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 5)
	e.buyer = e.as(authn.Principal{Subject: "guest-1", Kind: authn.KindGuest})
	c := e.put(x, 1)
	if len(c.GetShops()) != 1 {
		t.Fatalf("got %v", c)
	}
	_, err := e.buyer.PlaceOrder(t.Context(), connect.NewRequest(request("k", c)))
	wantCode(t, "ログイン前の注文", err, connect.CodePermissionDenied)
	_, err = e.buyer.ListOrders(t.Context(), connect.NewRequest(&orderv1.ListOrdersRequest{}))
	wantCode(t, "ログイン前の注文履歴", err, connect.CodePermissionDenied)
}

func TestCart(t *testing.T) {
	e := start(t)
	ctx, x, y := t.Context(), e.sku("a", 1000, 5), e.sku("b", 1500, 5)
	e.put(x, 1)
	c := e.put(y, 2)
	// a: 1000+600、b: 3000 で送料無料。
	if c.GetTotalYen() != 4600 || !c.GetOrderable() || len(c.GetShops()) != 2 || c.GetShops()[0].GetShopName() != "店A" {
		t.Fatalf("got %v", c)
	}
	if c = e.put(y, 9); c.GetOrderable() || c.GetShops()[1].GetLines()[0].GetAvailable() != 5 {
		t.Fatalf("got %v", c)
	}
	if c = e.put(y, 0); len(c.GetShops()) != 1 {
		t.Fatalf("got %v", c)
	}
	_, err := e.buyer.SetCartItem(ctx, connect.NewRequest(&orderv1.SetCartItemRequest{SkuId: x, Quantity: 100}))
	wantCode(t, "多すぎる数量", err, connect.CodeInvalidArgument)
	_, err = e.buyer.SetCartItem(ctx, connect.NewRequest(&orderv1.SetCartItemRequest{SkuId: "00000000-0000-0000-0000-000000000000", Quantity: 1}))
	wantCode(t, "ない商品", err, connect.CodeFailedPrecondition)
	_, err = e.shop("a").GetCart(ctx, connect.NewRequest(&orderv1.GetCartRequest{}))
	wantCode(t, "店舗のカート", err, connect.CodePermissionDenied)
	other, err := e.as(authn.Principal{Subject: "other", Kind: authn.KindMember}).GetCart(ctx, connect.NewRequest(&orderv1.GetCartRequest{}))
	if err != nil || len(other.Msg.GetCart().GetShops()) != 0 {
		t.Fatalf("他の人のカートが見えます: %v %v", other, err)
	}
}

func TestOrderTwoShopsWithOnePayment(t *testing.T) {
	e := start(t)
	x, y := e.sku("a", 1000, 5), e.sku("b", 1500, 5)
	e.put(x, 1)
	r := request("k", e.put(y, 2))
	var wg sync.WaitGroup
	for range 5 { // 同時に押されても、注文も支払いも1つ
		wg.Go(func() { _, _ = e.buyer.PlaceOrder(t.Context(), connect.NewRequest(r)) })
	}
	wg.Wait()
	o := e.place(r).GetOrder()
	testkit.Eventually(t, "成立", func() bool { return e.get(o.GetId()).GetStatus() == confirmed })
	o = e.get(o.GetId())
	if len(o.GetSellerOrders()) != 2 || o.GetTotalYen() != 4600 || o.GetSellerOrders()[0].GetTaxes()[0].GetTaxYen() != 145 {
		t.Fatalf("got %v", o)
	}
	if n := e.count(`SELECT count(*) FROM orders`); n != 1 || len(e.payments) != 1 || e.available(x) != 4 || e.available(y) != 3 {
		t.Fatalf("注文 %d 件、支払い %d 件", n, len(e.payments))
	}
	if n := e.count(`SELECT count(*) FROM cart_items`) + e.count(`SELECT count(*) FROM orders WHERE payment_method_token <> ''`); n != 0 {
		t.Fatal("カートか支払いのトークンが残っています")
	}
	if n := e.count(`SELECT count(*) FROM kit.outbox WHERE subject LIKE '%OrderConfirmed'`); n != 1 {
		t.Fatalf("成立の知らせが %d 件です", n)
	}
	if n := e.count(`SELECT count(*) FROM kit.outbox WHERE position('見本花子'::bytea in data) > 0`); n != 0 {
		t.Fatal("イベントに氏名が入っています")
	}
	r.ShippingAddress.RecipientName = "別の人"
	_, err := e.buyer.PlaceOrder(t.Context(), connect.NewRequest(r))
	wantCode(t, "同じ鍵で別の内容", err, connect.CodeAlreadyExists)
	list, err := e.buyer.ListOrders(t.Context(), connect.NewRequest(&orderv1.ListOrdersRequest{}))
	if err != nil || len(list.Msg.GetOrders()) != 1 || len(list.Msg.GetOrders()[0].GetSellerOrders()) != 2 {
		t.Fatalf("got %v %v", list, err)
	}
}

func TestChangedCartIsNotOrdered(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 5)
	r := request("k", e.put(x, 2))
	e.with(func() { o := e.offers[x]; o.UnitPrice = 1100; e.offers[x] = o })
	if got := e.place(r); got.GetOrder() != nil || got.GetChangedCart().GetTotalYen() != 2800 {
		t.Fatalf("got %v", got)
	}
	r = request("k", e.put(x, 2))
	r.Lines[0].Quantity = 1
	if got := e.place(r); got.GetOrder() != nil {
		t.Fatalf("確認した数量と違う注文が通りました: %v", got)
	}
	if n := e.count(`SELECT count(*) FROM orders`); n != 0 {
		t.Fatal("注文が残っています")
	}
}

// 送料は届け先で決まり、確認した額が届け先と合わなければ注文しない。発送の期限は、注文したときのものを持つ。
func TestRegionalFeeAndShipBy(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 5)
	setShop := func(shipBy string) {
		e.with(func() {
			s := e.shops["a"]
			s.RegionalFees, s.ShipBy = map[string]int64{"北海道": 1500}, shipBy
			e.shops["a"] = s
		})
	}
	setShop("2027-01-05")
	e.put(x, 1)
	cart := func(prefecture string) *orderv1.Cart {
		t.Helper()
		r, err := e.buyer.GetCart(t.Context(), connect.NewRequest(&orderv1.GetCartRequest{Prefecture: prefecture}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg.GetCart()
	}
	for prefecture, want := range map[string]struct {
		fee    int64
		varies bool
	}{"": {600, true}, "東京都": {600, false}, "北海道": {1500, false}} {
		if s := cart(prefecture).GetShops()[0]; s.GetShippingFeeYen() != want.fee || s.GetShippingFeeVaries() != want.varies || s.GetShipBy() != "2027-01-05" {
			t.Fatalf("%q: got %v", prefecture, s)
		}
	}

	r := request("k", cart("東京都"))
	r.ShippingAddress.Prefecture = "北海道"
	if got := e.place(r); got.GetOrder() != nil || got.GetChangedCart().GetTotalYen() != 2500 {
		t.Fatalf("東京都の送料で、北海道への注文が通りました: %v", got)
	}
	r.ExpectedTotalYen, r.IdempotencyKey = 2500, "k2"
	o := e.place(r).GetOrder()
	setShop("2027-02-01")
	if so := e.get(o.GetId()).GetSellerOrders()[0]; so.GetShippingFeeYen() != 1500 || so.GetShipBy() != "2027-01-05" {
		t.Fatalf("got %v", so)
	}
}

// 確認した直後に売り切れたら、支払いを始めずにカートを返す。
func TestSoldOutBeforePayment(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 1)
	r := request("k", e.put(x, 1))
	var wg sync.WaitGroup
	results := make([]*orderv1.PlaceOrderResponse, 8)
	for i := range results {
		wg.Go(func() {
			c := e.as(authn.Principal{Subject: fmt.Sprint("b", i), Kind: authn.KindMember})
			if _, err := c.SetCartItem(t.Context(), connect.NewRequest(&orderv1.SetCartItemRequest{SkuId: x, Quantity: 1})); err != nil {
				return // 先に売り切れた
			}
			if res, err := c.PlaceOrder(t.Context(), connect.NewRequest(r)); err == nil {
				results[i] = res.Msg
			}
		})
	}
	wg.Wait()
	ok := 0
	for _, res := range results {
		if res.GetOrder() != nil {
			ok++
		} else if res.GetChangedCart().GetOrderable() {
			t.Fatalf("got %v", res)
		}
	}
	if ok != 1 || e.available(x) != 0 || len(e.payments) != 1 {
		t.Fatalf("成立 %d 件、在庫 %d、支払い %d 件", ok, e.available(x), len(e.payments))
	}
}

func TestDeclinedReturnsStockAndKeepsCart(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 5)
	e.onAuthorize = usecase.Payment{Status: usecase.PaymentFailed, Reason: domain.FailedDeclined}
	r := request("k", e.put(x, 2))
	o := e.place(r).GetOrder()
	wantStatus(t, o, failed, declined)
	if e.available(x) != 5 || e.count(`SELECT count(*) FROM cart_items`) != 1 {
		t.Fatal("在庫かカートが元に戻っていません")
	}
	list, err := e.buyer.ListOrders(t.Context(), connect.NewRequest(&orderv1.ListOrdersRequest{}))
	if err != nil || len(list.Msg.GetOrders()) != 0 {
		t.Fatalf("成立しなかった注文が一覧に出ます: %v %v", list, err)
	}
	e.with(func() { e.onAuthorize = usecase.Payment{} })
	r.IdempotencyKey = "k2"
	wantStatus(t, e.place(r).GetOrder(), confirmed, noReason)
}

// 盗んだカードの番号を、注文で試し続けられない。
func TestTooManyDeclined(t *testing.T) {
	e := start(t)
	c := e.put(e.sku("a", 1000, 5), 1)
	e.onAuthorize = usecase.Payment{Status: usecase.PaymentFailed, Reason: domain.FailedDeclined}
	for i := range 10 {
		wantStatus(t, e.place(request(fmt.Sprint("k", i), c)).GetOrder(), failed, declined)
	}
	e.with(func() { e.onAuthorize = usecase.Payment{} })
	_, err := e.buyer.PlaceOrder(t.Context(), connect.NewRequest(request("next", c)))
	wantCode(t, "断られ続けた後", err, connect.CodeResourceExhausted)
	if n := len(e.payments); n != 10 {
		t.Fatalf("支払いを %d 件試しました", n)
	}
	// 送り直しには、前の結果を返す。日がたつと、また注文できる。
	wantStatus(t, e.place(request("k0", c)).GetOrder(), failed, declined)
	e.exec(`UPDATE orders SET placed_at = placed_at - interval '25 hours'`)
	wantStatus(t, e.place(request("next", c)).GetOrder(), confirmed, noReason)
}

// 払わない注文を重ねて、在庫を押さえ続けられない。同時に送っても同じ。
func TestTooManyAwaiting(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 50)
	c := e.put(x, 1)
	e.onAuthorize = usecase.Payment{Status: usecase.PaymentRequiresAction, ActionURL: "https://bank.example.com/3ds"}
	errs := make(chan error, 12)
	for i := range cap(errs) {
		go func() {
			_, err := e.buyer.PlaceOrder(t.Context(), connect.NewRequest(request(fmt.Sprint("k", i), c)))
			errs <- err
		}()
	}
	accepted := 0
	for range cap(errs) {
		if err := <-errs; err == nil {
			accepted++
		} else {
			wantCode(t, "支払い待ちが多すぎるとき", err, connect.CodeResourceExhausted)
		}
	}
	if accepted != 5 || e.available(x) != 45 {
		t.Fatalf("受け付けた注文 %d 件、在庫 %d", accepted, e.available(x))
	}
}

func (e *env) placeWithAuthentication(sku string) *orderv1.Order {
	e.t.Helper()
	e.with(func() {
		e.onAuthorize = usecase.Payment{Status: usecase.PaymentRequiresAction, ActionURL: "https://bank.example.com/3ds"}
	})
	res := e.place(request("k", e.put(sku, 1)))
	if res.GetActionUrl() != "https://bank.example.com/3ds" {
		e.t.Fatalf("got %v", res)
	}
	wantStatus(e.t, res.GetOrder(), awaiting, noReason)
	return res.GetOrder()
}

func TestAuthentication(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 5)
	o := e.placeWithAuthentication(x)
	if n := e.count(`SELECT count(*) FROM orders WHERE return_url = 'https://shop.example.com/orders/return?order=` + o.GetId() + `'`); n != 1 {
		t.Fatal("戻り先に注文のIDがありません")
	}
	wantStatus(t, e.resume(o.GetId()), awaiting, noReason)
	e.setPayment(o.GetId(), usecase.PaymentAuthorized, "")
	wantStatus(t, e.resume(o.GetId()), confirmed, noReason)
	wantStatus(t, e.resume(o.GetId()), confirmed, noReason)
}

// 認証の後に画面を閉じても、定期処理が注文を成立させる。
func TestWorkerFinishesOrder(t *testing.T) {
	e := start(t)
	o := e.placeWithAuthentication(e.sku("a", 1000, 5))
	e.setPayment(o.GetId(), usecase.PaymentAuthorized, "")
	e.exec(`UPDATE orders SET next_check_at = now()`)
	testkit.Eventually(t, "成立", func() bool { return e.get(o.GetId()).GetStatus() == confirmed })
}

func TestAbandonedAuthenticationExpires(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 5)
	o := e.placeWithAuthentication(x)
	e.exec(`UPDATE orders SET next_check_at = now(), expires_at = now()`)
	testkit.Eventually(t, "期限切れ", func() bool { return e.get(o.GetId()).GetStatus() == failed })
	wantStatus(t, e.get(o.GetId()), failed, expired)
	if e.available(x) != 5 || e.payments[o.GetId()].Status != usecase.PaymentCanceled {
		t.Fatal("在庫か与信が残っています")
	}
}

func TestReservationExpiredDuringAuthentication(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 1)
	o := e.placeWithAuthentication(x)
	e.expireReservations()
	e.setPayment(o.GetId(), usecase.PaymentAuthorized, "")
	wantStatus(t, e.resume(o.GetId()), confirmed, noReason)
	if e.available(x) != 0 {
		t.Fatal("引き当て直していません")
	}
}

// 引当が切れた間に売り切れたら、与信を取り消し、代金を受け取らない。
func TestSoldOutDuringAuthentication(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 1)
	o := e.placeWithAuthentication(x)
	e.expireReservations()
	e.with(func() { e.stock[x] = 0 })
	e.setPayment(o.GetId(), usecase.PaymentAuthorized, "")
	wantStatus(t, e.resume(o.GetId()), failed, outOfStock)
	if e.payments[o.GetId()].Status != usecase.PaymentCanceled || e.available(x) != 0 {
		t.Fatal("与信が残っているか、在庫が増えました")
	}
}

// どの依頼の返答が失われても、やり直しで1回だけ成立する。
func TestRecoversFromLostResponses(t *testing.T) {
	for _, step := range []string{"reserve", "authorize", "confirm", "capture"} {
		for _, kind := range []string{"down", "lost"} {
			t.Run(step+"/"+kind, func(t *testing.T) {
				e := start(t)
				x := e.sku("a", 1000, 5)
				broken := map[string]map[string]bool{"down": e.down, "lost": e.lost}[kind]
				broken[step] = true
				o := e.place(request("k", e.put(x, 1))).GetOrder()
				wantStatus(t, o, awaiting, noReason)
				e.with(func() { broken[step] = false })
				e.exec(`UPDATE orders SET next_check_at = now()`)
				testkit.Eventually(t, "成立", func() bool { return e.get(o.GetId()).GetStatus() == confirmed })
				if e.available(x) != 4 || len(e.payments) != 1 {
					t.Fatalf("在庫 %d、支払い %d 件", e.available(x), len(e.payments))
				}
			})
		}
	}
}

// 返答が失われたまま期限が過ぎたら、請求せずに終える。
func TestLateRecoveryDoesNotCharge(t *testing.T) {
	for name, late := range map[string]struct{ step, expires string }{
		"与信の返答がない":  {"authorize", "0 minutes"},
		"売上を確定できない": {"capture", "2 hours"},
	} {
		t.Run(name, func(t *testing.T) {
			e := start(t)
			x := e.sku("a", 1000, 5)
			e.down[late.step] = true
			o := e.place(request("k", e.put(x, 1))).GetOrder()
			e.with(func() { e.down[late.step] = false })
			e.exec(`UPDATE orders SET next_check_at = now(), expires_at = now() - interval '` + late.expires + `'`)
			testkit.Eventually(t, "終了", func() bool { return e.get(o.GetId()).GetStatus() == failed })
			wantStatus(t, e.get(o.GetId()), failed, expired)
			if e.available(x) != 5 || e.payments[o.GetId()].Status != usecase.PaymentCanceled {
				t.Fatal("在庫か与信が残っています")
			}
		})
	}
}

func TestCancelOneShop(t *testing.T) {
	e := start(t)
	ctx, x, y := t.Context(), e.sku("a", 1000, 5), e.sku("b", 1500, 5)
	e.put(x, 1)
	o := e.place(request("k", e.put(y, 1))).GetOrder()
	a, b := o.GetSellerOrders()[0], o.GetSellerOrders()[1]
	stranger := e.as(authn.Principal{Subject: "other", Kind: authn.KindMember})
	_, err := stranger.CancelSellerOrder(ctx, connect.NewRequest(&orderv1.CancelSellerOrderRequest{SellerOrderId: a.GetId()}))
	wantCode(t, "他の人の取消", err, connect.CodeNotFound)
	for range 2 {
		res, err := e.buyer.CancelSellerOrder(ctx, connect.NewRequest(&orderv1.CancelSellerOrderRequest{SellerOrderId: a.GetId()}))
		if err != nil || res.Msg.GetOrder().GetSellerOrders()[0].GetStatus() != orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_CANCELED ||
			res.Msg.GetOrder().GetSellerOrders()[1].GetStatus() != orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_CONFIRMED {
			t.Fatalf("got %v %v", res, err)
		}
	}
	cancel := func(shop, id, reason string) (*connect.Response[orderv1.CancelShopOrderResponse], error) {
		return e.shop("b").CancelShopOrder(ctx, connect.NewRequest(&orderv1.CancelShopOrderRequest{ShopId: shop, SellerOrderId: id, Reason: reason}))
	}
	_, err = cancel("b", b.GetId(), " ")
	wantCode(t, "理由のない取消", err, connect.CodeInvalidArgument)
	_, err = cancel("b", a.GetId(), "欠品")
	wantCode(t, "他の店舗の注文の取消", err, connect.CodeNotFound)
	_, err = cancel("a", a.GetId(), "欠品")
	wantCode(t, "他の店舗としての取消", err, connect.CodePermissionDenied)
	if res, err := cancel("b", b.GetId(), "欠品"); err != nil || res.Msg.GetOrder().GetShippingAddress() != nil {
		t.Fatalf("got %v %v", res, err)
	}
	if n := e.count(`SELECT count(*) FROM kit.outbox WHERE subject LIKE '%SellerOrderCanceled'`); n != 2 {
		t.Fatalf("取消の知らせが %d 件です", n)
	}
	if n := e.count(`SELECT count(*) FROM kit.audit_log WHERE actor_id = 'seller-b'`); n != 1 {
		t.Fatalf("操作の記録が %d 件です", n)
	}

	if err := postgres.InTx(ctx, e.app.DB, func(tx pgx.Tx) error {
		return event.NewOutbox("payment").Add(ctx, tx, "a", time.Now(), &paymentv1.PaymentRefunded{SellerOrderId: a.GetId(), AmountYen: a.GetTotalYen()})
	}); err != nil {
		t.Fatal(err)
	}
	testkit.Eventually(t, "返金の記録", func() bool { return e.get(o.GetId()).GetSellerOrders()[0].GetRefundedYen() == 1600 })
}

func TestShopSeesOnlyItsOrders(t *testing.T) {
	e := start(t)
	ctx, x, y := t.Context(), e.sku("a", 1000, 5), e.sku("b", 1500, 5)
	e.put(x, 1)
	o := e.place(request("k", e.put(y, 1))).GetOrder()
	e.with(func() { e.onAuthorize = usecase.Payment{Status: usecase.PaymentFailed, Reason: domain.FailedDeclined} })
	e.place(request("k2", e.put(x, 1)))
	res, err := e.shop("a").ListShopOrders(ctx, connect.NewRequest(&orderv1.ListShopOrdersRequest{ShopId: "a"}))
	if err != nil || len(res.Msg.GetOrders()) != 1 { // 支払われなかった注文は見せない
		t.Fatalf("got %v %v", res, err)
	}
	got := res.Msg.GetOrders()[0]
	if got.GetOrderNumber() != o.GetNumber() || got.GetSellerOrder().GetShopId() != "a" || got.GetShippingAddress().GetRecipientName() != "見本花子" || strings.Contains(got.String(), y) {
		t.Fatalf("got %v", got)
	}
	res, err = e.shop("a").ListShopOrders(ctx, connect.NewRequest(&orderv1.ListShopOrdersRequest{ShopId: "a", Status: orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_CANCELED}))
	if err != nil || len(res.Msg.GetOrders()) != 0 {
		t.Fatalf("got %v %v", res, err)
	}
	_, err = e.shop("a").ListShopOrders(ctx, connect.NewRequest(&orderv1.ListShopOrdersRequest{ShopId: "b"}))
	wantCode(t, "他の店舗の一覧", err, connect.CodePermissionDenied)
	_, err = e.shop("a").GetShopOrder(ctx, connect.NewRequest(&orderv1.GetShopOrderRequest{ShopId: "a", SellerOrderId: o.GetSellerOrders()[1].GetId()}))
	wantCode(t, "他の店舗の注文", err, connect.CodeNotFound)
	_, err = e.as(authn.Principal{Subject: "other", Kind: authn.KindMember}).GetOrder(ctx, connect.NewRequest(&orderv1.GetOrderRequest{OrderId: o.GetId()}))
	wantCode(t, "他の人の注文", err, connect.CodeNotFound)

	// 運営は、役割を確かめて見た人を残す InspectOrder だけを使う。
	for _, p := range []authn.Principal{{Subject: "s", Kind: authn.KindStaff, Roles: []string{"admin"}}, {Subject: "search", Kind: authn.KindService}} {
		_, err = e.as(p).ListShopOrders(ctx, connect.NewRequest(&orderv1.ListShopOrdersRequest{ShopId: "a"}))
		wantCode(t, "店舗の人ではない人の一覧", err, connect.CodePermissionDenied)
		_, err = e.as(p).GetShopOrder(ctx, connect.NewRequest(&orderv1.GetShopOrderRequest{ShopId: "a", SellerOrderId: o.GetSellerOrders()[0].GetId()}))
		wantCode(t, "店舗の人ではない人の閲覧", err, connect.CodePermissionDenied)
		_, err = e.as(p).ListShopReturns(ctx, connect.NewRequest(&orderv1.ListShopReturnsRequest{ShopId: "a"}))
		wantCode(t, "店舗の人ではない人の返品の一覧", err, connect.CodePermissionDenied)
	}
}

func TestInvalidRequests(t *testing.T) {
	e := start(t)
	c := e.put(e.sku("a", 1000, 5), 1)
	for name, change := range map[string]func(*orderv1.PlaceOrderRequest){
		"知らない戻り先":  func(r *orderv1.PlaceOrderRequest) { r.ReturnUrl = "https://evil.example.com/" },
		"紛らわしい戻り先": func(r *orderv1.PlaceOrderRequest) { r.ReturnUrl = "https://shop.example.com@evil.example.com/" },
		"届け先なし":    func(r *orderv1.PlaceOrderRequest) { r.ShippingAddress = nil },
		"鍵なし":      func(r *orderv1.PlaceOrderRequest) { r.IdempotencyKey = "" },
		"トークンなし":   func(r *orderv1.PlaceOrderRequest) { r.PaymentMethodToken = "" },
	} {
		r := request("k", c)
		change(r)
		_, err := e.buyer.PlaceOrder(t.Context(), connect.NewRequest(r))
		wantCode(t, name, err, connect.CodeInvalidArgument)
	}
}

// 選択肢への答えが、カートから注文に写り、イベントには入らないことを確かめる。
func TestCustomizedOrder(t *testing.T) {
	e := start(t)
	x := e.sku("a", 1000, 5)
	engrave := domain.Option{Name: "名入れ", Text: true, MaxLength: 10, Extra: 300}
	setOptions := func(options ...domain.Option) {
		e.with(func() { o := e.offers[x]; o.Options = options; e.offers[x] = o })
	}
	setOptions(engrave)
	want := []*orderv1.Customization{{Quantity: 1, Answers: []*orderv1.OptionAnswer{{Option: "名入れ", Value: "見本太郎"}}}, {Quantity: 1}}
	res, err := e.buyer.SetCartItem(t.Context(), connect.NewRequest(&orderv1.SetCartItemRequest{SkuId: x, Quantity: 2, Customizations: want}))
	if err != nil {
		t.Fatal(err)
	}
	c := res.Msg.GetCart()
	if l := c.GetShops()[0].GetLines()[0]; c.GetTotalYen() != 2900 || l.GetOptionsYen() != 300 || len(l.GetCustomizations()) != 2 {
		t.Fatalf("got %v", c)
	}
	_, err = e.buyer.SetCartItem(t.Context(), connect.NewRequest(&orderv1.SetCartItemRequest{SkuId: x, Quantity: 3, Customizations: want}))
	wantCode(t, "数の合わない答え", err, connect.CodeInvalidArgument)

	setOptions()
	if got := e.place(request("k0", c)); got.GetOrder() != nil || got.GetChangedCart().GetShops()[0].GetLines()[0].GetIssue() != orderv1.CartIssue_CART_ISSUE_OPTIONS_CHANGED {
		t.Fatalf("選択肢がなくなったのに注文できました: %v", got)
	}
	setOptions(engrave)
	r := request("k", c)
	if got := e.place(r); got.GetOrder() != nil {
		t.Fatal("確認していない答えで注文できました")
	}
	r.Lines[0].Customizations, r.IdempotencyKey = c.GetShops()[0].GetLines()[0].GetCustomizations(), "k2"
	l := e.get(e.place(r).GetOrder().GetId()).GetSellerOrders()[0].GetLines()[0]
	if l.GetAmountYen() != 2300 || l.GetOptionsYen() != 300 || l.GetCustomizations()[0].GetAnswers()[0].GetValue() != "見本太郎" || !l.GetCustomizations()[0].GetAnswers()[0].GetText() {
		t.Fatalf("got %v", l)
	}
	if n := e.count(`SELECT count(*) FROM kit.outbox WHERE subject LIKE '%OrderConfirmed' AND position(convert_to('見本太郎', 'UTF8') in data) = 0`); n != 1 {
		t.Fatal("名入れの文がイベントに入っています")
	}
}

// 運営が注文を探し、内容を見ると記録が残ることを確かめる。
func TestStaffInspectsOrders(t *testing.T) {
	e := start(t)
	ctx, x, y := t.Context(), e.sku("a", 1000, 5), e.sku("b", 1500, 5)
	e.put(x, 1)
	o := e.place(request("k", e.put(y, 1))).GetOrder()
	e.with(func() { e.onAuthorize = usecase.Payment{Status: usecase.PaymentFailed, Reason: domain.FailedDeclined} })
	failed := e.place(request("k2", e.put(x, 1))).GetOrder()

	staff := func(role string) orderv1connect.OrderServiceClient {
		return e.as(authn.Principal{Subject: "staff-1", Kind: authn.KindStaff, Roles: []string{role}})
	}
	search := func(r *orderv1.SearchOrdersRequest) (ids []string) {
		t.Helper()
		res, err := staff("support").SearchOrders(ctx, connect.NewRequest(r))
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range res.Msg.GetOrders() {
			if o.GetShippingAddress() != nil || o.GetBuyerSubject() == "" {
				t.Fatalf("got %v", o)
			}
			ids = append(ids, o.GetId())
		}
		return ids
	}
	today := time.Now().In(time.FixedZone("JST", 9*60*60))
	day := func(n int) string { return today.AddDate(0, 0, n).Format(time.DateOnly) }
	both := []string{failed.GetId(), o.GetId()}
	for name, c := range map[string]struct {
		req  *orderv1.SearchOrdersRequest
		want []string
	}{
		"条件なし":     {&orderv1.SearchOrdersRequest{}, both},
		"注文番号":     {&orderv1.SearchOrdersRequest{OrderNumber: " " + strings.ToLower(o.GetNumber())}, both[1:]},
		"電話番号":     {&orderv1.SearchOrdersRequest{PhoneNumber: "03-1234-5678"}, both},
		"違う電話番号":   {&orderv1.SearchOrdersRequest{PhoneNumber: "0300000000"}, nil},
		"数字のない電話":  {&orderv1.SearchOrdersRequest{PhoneNumber: "-"}, nil},
		"店舗":       {&orderv1.SearchOrdersRequest{ShopId: "b"}, both[1:]},
		"成立しなかった":  {&orderv1.SearchOrdersRequest{Status: orderv1.OrderStatus_ORDER_STATUS_FAILED}, both[:1]},
		"店舗の分の状態":  {&orderv1.SearchOrdersRequest{ShopId: "a", SellerOrderStatus: orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_CONFIRMED}, both[1:]},
		"今日":       {&orderv1.SearchOrdersRequest{PlacedFrom: day(0), PlacedTo: day(0)}, both},
		"きのうまで":    {&orderv1.SearchOrdersRequest{PlacedTo: day(-1)}, nil},
		"あしたから":    {&orderv1.SearchOrdersRequest{PlacedFrom: day(1)}, nil},
		"知らないお客さま": {&orderv1.SearchOrdersRequest{BuyerSubject: "nobody"}, nil},
	} {
		if got := search(c.req); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
	first, err := staff("admin").SearchOrders(ctx, connect.NewRequest(&orderv1.SearchOrdersRequest{PageSize: 1}))
	if err != nil || len(first.Msg.GetOrders()) != 1 || !slices.Equal(search(&orderv1.SearchOrdersRequest{PageToken: first.Msg.GetNextPageToken()}), both[1:]) {
		t.Fatalf("got %v %v", first, err)
	}
	_, err = staff("support").SearchOrders(ctx, connect.NewRequest(&orderv1.SearchOrdersRequest{PlacedFrom: "2026/1/1"}))
	wantCode(t, "日付の形", err, connect.CodeInvalidArgument)

	inspect := func(c orderv1connect.OrderServiceClient) (*connect.Response[orderv1.InspectOrderResponse], error) {
		return c.InspectOrder(ctx, connect.NewRequest(&orderv1.InspectOrderRequest{OrderId: o.GetId()}))
	}
	res, err := inspect(staff("support"))
	if err != nil || res.Msg.GetOrder().GetShippingAddress().GetPhoneNumber() != "0312345678" || res.Msg.GetPaymentId() == "" {
		t.Fatalf("got %v %v", res, err)
	}
	if n := e.count(`SELECT count(*) FROM kit.audit_log WHERE actor_id = 'staff-1' AND action = 'order.inspect'`); n != 1 {
		t.Fatalf("見た記録が %d 件です", n)
	}
	for name, c := range map[string]orderv1connect.OrderServiceClient{"お客さま": e.buyer, "店舗": e.shop("a"), "経理": staff("accountant")} {
		_, err := c.SearchOrders(ctx, connect.NewRequest(&orderv1.SearchOrdersRequest{}))
		wantCode(t, name, err, connect.CodePermissionDenied)
		_, err = inspect(c)
		wantCode(t, name, err, connect.CodePermissionDenied)
	}
}
