package main

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	fulfillmentv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/fulfillment/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	paymentv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/payment/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/event"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"
	"github.com/tsutsumi389/nakamise-service-kit/testkit"
	"google.golang.org/protobuf/proto"
)

func (e *env) publish(shop string, m proto.Message) {
	e.t.Helper()
	if err := postgres.InTx(e.t.Context(), e.app.DB, func(tx pgx.Tx) error {
		return event.NewOutbox("other").Add(e.t.Context(), tx, shop, time.Now(), m)
	}); err != nil {
		e.t.Fatal(err)
	}
}

// buy は店舗 a の商品を2つ買い、注文のIDと店舗別注文を返す。
func (e *env) buy() (string, *orderv1.SellerOrder) {
	e.t.Helper()
	o := e.place(request("k", e.put(e.sku("a", 1000, 5), 2))).GetOrder()
	wantStatus(e.t, o, confirmed, noReason)
	return o.GetId(), o.GetSellerOrders()[0]
}

func (e *env) sellerOrder(orderID string) *orderv1.SellerOrder {
	e.t.Helper()
	return e.get(orderID).GetSellerOrders()[0]
}

func (e *env) waitSeller(orderID string, want orderv1.SellerOrderStatus) *orderv1.SellerOrder {
	e.t.Helper()
	testkit.Eventually(e.t, want.String(), func() bool { return e.sellerOrder(orderID).GetStatus() == want })
	return e.sellerOrder(orderID)
}

const (
	preparing = orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_PREPARING
	shipped   = orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_SHIPPED
	delivered = orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_DELIVERED
	canceled  = orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_CANCELED
)

func TestDeliveryAndCancel(t *testing.T) {
	e := start(t)
	id, so := e.buy()
	if !so.GetCancelable() || so.GetReturnable() || so.GetDelivery() != nil {
		t.Fatalf("got %v", so)
	}
	buyerCancel := func() error {
		_, err := e.buyer.CancelSellerOrder(t.Context(), connect.NewRequest(&orderv1.CancelSellerOrderRequest{SellerOrderId: so.GetId()}))
		return err
	}
	shopCancel := func() error {
		_, err := e.shop("a").CancelShopOrder(t.Context(), connect.NewRequest(&orderv1.CancelShopOrderRequest{ShopId: "a", SellerOrderId: so.GetId(), Reason: "欠品"}))
		return err
	}

	// 準備の知らせがまだ届いていなくても、fulfillment が断れば取り消さない。
	e.with(func() { e.packed[so.GetId()] = true })
	wantCode(t, "準備の後のお客さまの取消", buyerCancel(), connect.CodeFailedPrecondition)
	e.publish("a", &fulfillmentv1.ShipmentPackingStarted{SellerOrderId: so.GetId()})
	if got := e.waitSeller(id, preparing); got.GetCancelable() {
		t.Fatalf("got %v", got)
	}

	e.with(func() { e.shipped[so.GetId()] = true })
	wantCode(t, "発送の後の店舗の取消", shopCancel(), connect.CodeFailedPrecondition)
	e.publish("a", &fulfillmentv1.ShipmentShipped{SellerOrderId: so.GetId(), Tracking: &fulfillmentv1.Tracking{
		Carrier: fulfillmentv1.Carrier_CARRIER_YAMATO, Number: "123", Url: "https://example.com/123",
	}})
	if got := e.waitSeller(id, shipped); got.GetDelivery().GetCarrierName() != "ヤマト運輸" || got.GetDelivery().GetTrackingUrl() == "" || !got.GetReturnable() {
		t.Fatalf("got %v", got)
	}
	e.publish("a", &fulfillmentv1.ShipmentTrackingCorrected{SellerOrderId: so.GetId(), Tracking: &fulfillmentv1.Tracking{Carrier: fulfillmentv1.Carrier_CARRIER_OTHER, Number: "9"}})
	testkit.Eventually(t, "送り状の訂正", func() bool { return e.sellerOrder(id).GetDelivery().GetTrackingNumber() == "9" })
	e.publish("a", &fulfillmentv1.ShipmentDelivered{SellerOrderId: so.GetId()})
	if got := e.waitSeller(id, delivered); got.GetDelivery().GetDeliveredAt() == nil {
		t.Fatalf("got %v", got)
	}
	wantCode(t, "配達の後の取消", buyerCancel(), connect.CodeFailedPrecondition)
	if n := e.count(`SELECT count(*) FROM kit.outbox WHERE subject LIKE '%SellerOrderCanceled'`); n != 0 {
		t.Fatal("取り消していないのに知らせが出ました")
	}
}

// 発送を止めた後に返答が届かなくても、止まった知らせを受けて取消を終える。
func TestCancelFinishesFromEvent(t *testing.T) {
	e := start(t)
	id, so := e.buy()
	e.with(func() { e.lost["stop"] = true })
	_, err := e.shop("a").CancelShopOrder(t.Context(), connect.NewRequest(&orderv1.CancelShopOrderRequest{ShopId: "a", SellerOrderId: so.GetId(), Reason: "欠品"}))
	if err == nil || e.sellerOrder(id).GetStatus() != orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_CONFIRMED {
		t.Fatalf("got %v", err)
	}
	for range 2 {
		e.publish("a", &fulfillmentv1.ShipmentStopped{SellerOrderId: so.GetId(), StoppedBy: fulfillmentv1.StoppedBy_STOPPED_BY_SHOP, RequestedBy: "seller-a", Reason: "欠品"})
	}
	if got := e.waitSeller(id, canceled); got.GetCancelReason() != "欠品" || got.GetCanceledBy() != orderv1.CanceledBy_CANCELED_BY_SHOP {
		t.Fatalf("got %v", got)
	}
	testkit.Eventually(t, "2件の処理", func() bool { return e.count(`SELECT count(*) FROM kit.inbox`) == 2 })
	if n := e.count(`SELECT count(*) FROM kit.outbox WHERE subject LIKE '%SellerOrderCanceled'`); n != 1 {
		t.Fatalf("取消の知らせが %d 件です", n)
	}
}

func TestReturn(t *testing.T) {
	e := start(t)
	ctx := t.Context()
	id, so := e.buy()
	sku := so.GetLines()[0].GetSkuId()
	request := func(key string, n int64) (*orderv1.SellerOrder, error) {
		r, err := e.buyer.RequestReturn(ctx, connect.NewRequest(&orderv1.RequestReturnRequest{
			SellerOrderId: so.GetId(), Lines: []*orderv1.RequestReturnLine{{SkuId: sku, Quantity: n}},
			Reason: orderv1.ReturnReason_RETURN_REASON_DEFECTIVE, Detail: "欠けていました", IdempotencyKey: key,
		}))
		if err != nil {
			return nil, err
		}
		return r.Msg.GetOrder().GetSellerOrders()[0], nil
	}
	_, err := request("k1", 1)
	wantCode(t, "発送の前の返品", err, connect.CodeFailedPrecondition)
	e.publish("a", &fulfillmentv1.ShipmentShipped{SellerOrderId: so.GetId(), Tracking: &fulfillmentv1.Tracking{Carrier: fulfillmentv1.Carrier_CARRIER_YAMATO}})
	e.waitSeller(id, shipped)

	_, err = e.as(authn.Principal{Subject: "other", Kind: authn.KindMember}).RequestReturn(ctx, connect.NewRequest(&orderv1.RequestReturnRequest{SellerOrderId: so.GetId(), IdempotencyKey: "k"}))
	wantCode(t, "他の人の返品", err, connect.CodeNotFound)
	for range 2 {
		got, err := request("k1", 1)
		if err != nil || len(got.GetReturns()) != 1 || got.GetReturnable() {
			t.Fatalf("got %v %v", got, err)
		}
	}
	_, err = request("k1", 2)
	wantCode(t, "同じ鍵で別の内容", err, connect.CodeAlreadyExists)
	_, err = request("k2", 1)
	wantCode(t, "進めている返品がある", err, connect.CodeFailedPrecondition)

	list := func(status orderv1.ReturnStatus) []*orderv1.ShopReturn {
		t.Helper()
		r, err := e.shop("a").ListShopReturns(ctx, connect.NewRequest(&orderv1.ListShopReturnsRequest{ShopId: "a", Status: status}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg.GetReturns()
	}
	got := list(orderv1.ReturnStatus_RETURN_STATUS_REQUESTED)
	if len(got) != 1 || got[0].GetSellerOrder().GetId() != so.GetId() || got[0].GetReturn().GetDetail() != "欠けていました" || got[0].GetOrderNumber() == "" {
		t.Fatalf("got %v", got)
	}
	returnID := got[0].GetReturn().GetId()
	approve := func(shop, as string) error {
		_, err := e.shop(as).ApproveReturn(ctx, connect.NewRequest(&orderv1.ApproveReturnRequest{ShopId: shop, ReturnId: returnID}))
		return err
	}
	wantCode(t, "他の店舗を名乗る", approve("a", "b"), connect.CodePermissionDenied)
	wantCode(t, "他の店舗の返品", approve("b", "b"), connect.CodeNotFound)
	for range 2 {
		if err := approve("a", "a"); err != nil {
			t.Fatal(err)
		}
	}
	_, err = e.shop("a").RejectReturn(ctx, connect.NewRequest(&orderv1.RejectReturnRequest{ShopId: "a", ReturnId: returnID, Reason: "やはり断る"}))
	wantCode(t, "認めた後に断る", err, connect.CodeFailedPrecondition)

	e.publish("a", &fulfillmentv1.ReturnInspected{ReturnId: returnID, Note: "確かめました", Lines: []*fulfillmentv1.InspectedLine{{SkuId: sku, AcceptedQuantity: 1}}})
	testkit.Eventually(t, "返金の額", func() bool { return len(list(orderv1.ReturnStatus_RETURN_STATUS_REFUNDING)) == 1 })
	if r := e.sellerOrder(id).GetReturns()[0]; r.GetRefundYen() != 1000 || r.GetShopNote() != "確かめました" || r.GetLines()[0].GetAcceptedQuantity() != 1 {
		t.Fatalf("got %v", r)
	}
	e.publish("a", &paymentv1.PaymentRefunded{SellerOrderId: so.GetId(), ReturnId: returnID, AmountYen: 1000})
	testkit.Eventually(t, "返金", func() bool { return e.sellerOrder(id).GetRefundedYen() == 1000 })
	if r := e.sellerOrder(id); r.GetReturns()[0].GetStatus() != orderv1.ReturnStatus_RETURN_STATUS_REFUNDED || !r.GetReturnable() {
		t.Fatalf("got %v", r)
	}

	// 残りの1つを申し込み、断られる。
	if _, err = request("k3", 1); err != nil {
		t.Fatal(err)
	}
	second := list(orderv1.ReturnStatus_RETURN_STATUS_UNSPECIFIED)
	if len(second) != 2 || second[0].GetReturn().GetStatus() != orderv1.ReturnStatus_RETURN_STATUS_REQUESTED {
		t.Fatalf("got %v", second)
	}
	if _, err := e.shop("a").RejectReturn(ctx, connect.NewRequest(&orderv1.RejectReturnRequest{ShopId: "a", ReturnId: second[0].GetReturn().GetId(), Reason: "使った跡があります"})); err != nil {
		t.Fatal(err)
	}
	if r := e.sellerOrder(id).GetReturns()[0]; r.GetStatus() != orderv1.ReturnStatus_RETURN_STATUS_REJECTED || r.GetShopNote() != "使った跡があります" {
		t.Fatalf("got %v", r)
	}
	for kind, want := range map[string]int{"ReturnRequested": 2, "ReturnApproved": 1, "ReturnRejected": 1, "ReturnCompleted": 1} {
		if n := e.count(`SELECT count(*) FROM kit.outbox WHERE subject LIKE '%` + kind + `'`); n != want {
			t.Errorf("%s が %d 件です", kind, n)
		}
	}
}

// 他のサービスは、知らせを送るために、注文した人のIDを含めて読める。
func TestServiceReadsOrder(t *testing.T) {
	e := start(t)
	id, _ := e.buy()
	r, err := e.as(authn.Principal{Subject: "notification", Kind: authn.KindService}).GetOrder(t.Context(), connect.NewRequest(&orderv1.GetOrderRequest{OrderId: id}))
	if err != nil || r.Msg.GetOrder().GetBuyerSubject() != "buyer" {
		t.Fatalf("got %v %v", r, err)
	}
	if got := e.get(id).GetBuyerSubject(); got != "" {
		t.Fatalf("お客さまの画面に %q を返しました", got)
	}
	_, err = e.as(authn.Principal{Subject: "search", Kind: authn.KindService}).GetOrder(t.Context(), connect.NewRequest(&orderv1.GetOrderRequest{OrderId: id}))
	wantCode(t, "使わないサービス", err, connect.CodePermissionDenied)
}
