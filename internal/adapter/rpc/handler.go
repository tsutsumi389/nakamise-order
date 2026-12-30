// Package rpc は、APIの要求と返答を業務の言葉に置き換える。
package rpc

import (
	"context"
	"errors"
	"uuid"

	"connectrpc.com/connect"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-order/internal/adapter/convert"
	"github.com/tsutsumi389/nakamise-order/internal/domain"
	"github.com/tsutsumi389/nakamise-order/internal/usecase"
)

const maxPageSize = 100

// Handler は OrderService の実装。
type Handler struct {
	Cart    usecase.Cart
	Place   usecase.Place
	Read    usecase.Read
	Cancel  usecase.Cancel
	Return  usecase.Return
	Inspect usecase.Inspect
}

func (h *Handler) GetCart(ctx context.Context, req *connect.Request[orderv1.GetCartRequest]) (*connect.Response[orderv1.GetCartResponse], error) {
	c, err := h.Cart.Get(ctx, req.Msg.GetCouponCode(), req.Msg.GetPoints(), req.Msg.GetPrefecture())
	if err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&orderv1.GetCartResponse{Cart: convert.Cart(c)}), nil
}

func (h *Handler) SetCartItem(ctx context.Context, req *connect.Request[orderv1.SetCartItemRequest]) (*connect.Response[orderv1.SetCartItemResponse], error) {
	if err := requireID(req.Msg.GetSkuId()); err != nil {
		return nil, err
	}
	c, err := h.Cart.Set(ctx, domain.Item{SKUID: req.Msg.GetSkuId(), Quantity: req.Msg.GetQuantity(), Customizations: customizations(req.Msg.GetCustomizations())})
	if err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&orderv1.SetCartItemResponse{Cart: convert.Cart(c)}), nil
}

// customizations は、お客さまの答えを読む。額は受け取らず、いまの商品から決める。
func customizations(list []*orderv1.Customization) (res []domain.Customization) {
	for _, c := range list {
		r := domain.Customization{Quantity: c.GetQuantity()}
		for _, a := range c.GetAnswers() {
			r.Answers = append(r.Answers, domain.Answer{Option: a.GetOption(), Value: a.GetValue()})
		}
		res = append(res, r)
	}
	return res
}

func (h *Handler) PlaceOrder(ctx context.Context, req *connect.Request[orderv1.PlaceOrderRequest]) (*connect.Response[orderv1.PlaceOrderResponse], error) {
	m, a := req.Msg, req.Msg.GetShippingAddress()
	in := usecase.PlaceInput{
		Total: m.GetExpectedTotalYen(), Token: m.GetPaymentMethodToken(), ReturnURL: m.GetReturnUrl(), Key: m.GetIdempotencyKey(),
		Coupon: m.GetCouponCode(), Points: m.GetPoints(),
		Address: domain.Address{
			Recipient: a.GetRecipientName(), PostalCode: a.GetPostalCode(), Prefecture: a.GetPrefecture(),
			Line1: a.GetAddressLine1(), Line2: a.GetAddressLine2(), Phone: a.GetPhoneNumber(),
		},
	}
	for _, l := range m.GetLines() {
		in.Items = append(in.Items, domain.Item{SKUID: l.GetSkuId(), Quantity: l.GetQuantity(), Customizations: customizations(l.GetCustomizations())})
	}
	o, changed, err := h.Place.Do(ctx, in)
	if err != nil {
		return nil, toError(err)
	}
	if o == nil {
		return connect.NewResponse(&orderv1.PlaceOrderResponse{ChangedCart: convert.Cart(changed)}), nil
	}
	return connect.NewResponse(&orderv1.PlaceOrderResponse{Order: convert.Order(o), ActionUrl: o.ActionURL}), nil
}

func (h *Handler) ResumeOrder(ctx context.Context, req *connect.Request[orderv1.ResumeOrderRequest]) (*connect.Response[orderv1.ResumeOrderResponse], error) {
	if err := requireID(req.Msg.GetOrderId()); err != nil {
		return nil, err
	}
	o, err := h.Read.Resume(ctx, req.Msg.GetOrderId())
	if err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&orderv1.ResumeOrderResponse{Order: convert.Order(o), ActionUrl: o.ActionURL}), nil
}

func (h *Handler) GetOrder(ctx context.Context, req *connect.Request[orderv1.GetOrderRequest]) (*connect.Response[orderv1.GetOrderResponse], error) {
	if err := requireID(req.Msg.GetOrderId()); err != nil {
		return nil, err
	}
	o, err := h.Read.Order(ctx, req.Msg.GetOrderId())
	if err != nil {
		return nil, toError(err)
	}
	res := convert.Order(o)
	if authn.RequireKind(ctx, authn.KindService) == nil {
		res.BuyerSubject = o.Buyer
	}
	return connect.NewResponse(&orderv1.GetOrderResponse{Order: res}), nil
}

func (h *Handler) ListOrders(ctx context.Context, req *connect.Request[orderv1.ListOrdersRequest]) (*connect.Response[orderv1.ListOrdersResponse], error) {
	before, size, err := page(req.Msg.GetPageToken(), req.Msg.GetPageSize(), 20)
	if err != nil {
		return nil, err
	}
	rows, err := h.Read.Orders(ctx, before, size+1)
	if err != nil {
		return nil, toError(err)
	}
	res := &orderv1.ListOrdersResponse{}
	if len(rows) > int(size) {
		rows = rows[:size]
		res.NextPageToken = rows[size-1].ID
	}
	for _, o := range rows {
		res.Orders = append(res.Orders, convert.Order(o))
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) CancelSellerOrder(ctx context.Context, req *connect.Request[orderv1.CancelSellerOrderRequest]) (*connect.Response[orderv1.CancelSellerOrderResponse], error) {
	if err := requireID(req.Msg.GetSellerOrderId()); err != nil {
		return nil, err
	}
	o, err := h.Cancel.ByBuyer(ctx, req.Msg.GetSellerOrderId())
	if err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&orderv1.CancelSellerOrderResponse{Order: convert.Order(o)}), nil
}

func (h *Handler) GetShopOrder(ctx context.Context, req *connect.Request[orderv1.GetShopOrderRequest]) (*connect.Response[orderv1.GetShopOrderResponse], error) {
	if err := requireID(req.Msg.GetSellerOrderId()); err != nil {
		return nil, err
	}
	o, err := h.Read.ShopOrder(ctx, req.Msg.GetShopId(), req.Msg.GetSellerOrderId())
	if err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&orderv1.GetShopOrderResponse{Order: convert.ShopOrder(o, o.SellerOrders[0])}), nil
}

func (h *Handler) ListShopOrders(ctx context.Context, req *connect.Request[orderv1.ListShopOrdersRequest]) (*connect.Response[orderv1.ListShopOrdersResponse], error) {
	before, size, err := page(req.Msg.GetPageToken(), req.Msg.GetPageSize(), 50)
	if err != nil {
		return nil, err
	}
	rows, err := h.Read.ShopOrders(ctx, req.Msg.GetShopId(), keyOf(convert.SellerStatus, req.Msg.GetStatus()), before, size+1)
	if err != nil {
		return nil, toError(err)
	}
	res := &orderv1.ListShopOrdersResponse{}
	if len(rows) > int(size) {
		rows = rows[:size]
		res.NextPageToken = rows[size-1].SellerOrders[0].ID
	}
	for _, o := range rows {
		res.Orders = append(res.Orders, convert.ShopOrder(o, o.SellerOrders[0]))
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) CancelShopOrder(ctx context.Context, req *connect.Request[orderv1.CancelShopOrderRequest]) (*connect.Response[orderv1.CancelShopOrderResponse], error) {
	m := req.Msg
	if err := requireID(m.GetSellerOrderId()); err != nil {
		return nil, err
	}
	o, err := h.Cancel.ByShop(ctx, m.GetShopId(), m.GetSellerOrderId(), m.GetReason())
	if err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&orderv1.CancelShopOrderResponse{Order: convert.ShopOrder(o, *o.SellerOrder(m.GetSellerOrderId()))}), nil
}

func (h *Handler) RequestReturn(ctx context.Context, req *connect.Request[orderv1.RequestReturnRequest]) (*connect.Response[orderv1.RequestReturnResponse], error) {
	m := req.Msg
	if err := requireID(m.GetSellerOrderId()); err != nil {
		return nil, err
	}
	r := domain.Return{Key: m.GetIdempotencyKey(), Reason: keyOf(convert.ReturnReason, m.GetReason()), Detail: m.GetDetail()}
	for _, l := range m.GetLines() {
		r.Lines = append(r.Lines, domain.ReturnLine{SKUID: l.GetSkuId(), Quantity: l.GetQuantity()})
	}
	o, err := h.Return.Request(ctx, m.GetSellerOrderId(), r)
	if err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&orderv1.RequestReturnResponse{Order: convert.Order(o)}), nil
}

func (h *Handler) ListShopReturns(ctx context.Context, req *connect.Request[orderv1.ListShopReturnsRequest]) (*connect.Response[orderv1.ListShopReturnsResponse], error) {
	before, size, err := page(req.Msg.GetPageToken(), req.Msg.GetPageSize(), 50)
	if err != nil {
		return nil, err
	}
	rows, err := h.Return.List(ctx, req.Msg.GetShopId(), keyOf(convert.ReturnStatus, req.Msg.GetStatus()), before, size+1)
	if err != nil {
		return nil, toError(err)
	}
	res := &orderv1.ListShopReturnsResponse{}
	if len(rows) > int(size) {
		rows = rows[:size]
		res.NextPageToken = rows[size-1].Return.ID
	}
	for _, r := range rows {
		so := r.Order.SellerOrders[0]
		res.Returns = append(res.Returns, &orderv1.ShopReturn{
			Return: convert.Return(so.ID, r.Return), OrderNumber: r.Order.Number, SellerOrder: convert.SellerOrder(so),
		})
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) ApproveReturn(ctx context.Context, req *connect.Request[orderv1.ApproveReturnRequest]) (*connect.Response[orderv1.ApproveReturnResponse], error) {
	if err := requireID(req.Msg.GetReturnId()); err != nil {
		return nil, err
	}
	if err := h.Return.Approve(ctx, req.Msg.GetShopId(), req.Msg.GetReturnId()); err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&orderv1.ApproveReturnResponse{}), nil
}

func (h *Handler) RejectReturn(ctx context.Context, req *connect.Request[orderv1.RejectReturnRequest]) (*connect.Response[orderv1.RejectReturnResponse], error) {
	if err := requireID(req.Msg.GetReturnId()); err != nil {
		return nil, err
	}
	if err := h.Return.Reject(ctx, req.Msg.GetShopId(), req.Msg.GetReturnId(), req.Msg.GetReason()); err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&orderv1.RejectReturnResponse{}), nil
}

// keyOf は、APIの値を業務の言葉に戻す。対応するものがなければ空を返す。
func (h *Handler) SearchOrders(ctx context.Context, req *connect.Request[orderv1.SearchOrdersRequest]) (*connect.Response[orderv1.SearchOrdersResponse], error) {
	m := req.Msg
	before, size, err := page(m.GetPageToken(), m.GetPageSize(), 50)
	if err != nil {
		return nil, err
	}
	rows, err := h.Inspect.Search(ctx, usecase.Search{
		Number: m.GetOrderNumber(), Phone: m.GetPhoneNumber(), Buyer: m.GetBuyerSubject(), ShopID: m.GetShopId(),
		Status: keyOf(convert.OrderStatus, m.GetStatus()), SellerStatus: keyOf(convert.SellerStatus, m.GetSellerOrderStatus()),
		From: m.GetPlacedFrom(), To: m.GetPlacedTo(),
	}, before, size+1)
	if err != nil {
		return nil, toError(err)
	}
	res := &orderv1.SearchOrdersResponse{}
	if len(rows) > int(size) {
		rows = rows[:size]
		res.NextPageToken = rows[size-1].ID
	}
	for _, o := range rows {
		c := convert.Order(o)
		// 届け先は、見たことを記録する InspectOrder だけで返す。
		c.BuyerSubject, c.ShippingAddress = o.Buyer, nil
		res.Orders = append(res.Orders, c)
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) InspectOrder(ctx context.Context, req *connect.Request[orderv1.InspectOrderRequest]) (*connect.Response[orderv1.InspectOrderResponse], error) {
	if err := requireID(req.Msg.GetOrderId()); err != nil {
		return nil, err
	}
	o, err := h.Inspect.Order(ctx, req.Msg.GetOrderId())
	if err != nil {
		return nil, toError(err)
	}
	res := convert.Order(o)
	res.BuyerSubject = o.Buyer
	return connect.NewResponse(&orderv1.InspectOrderResponse{Order: res, PaymentId: o.PaymentID}), nil
}

func keyOf[K, V comparable](m map[K]V, want V) (key K) {
	for k, v := range m {
		if v == want {
			return k
		}
	}
	return key
}

func requireID(id string) error {
	// DBが返す形と比べられるよう、小文字とハイフンの形だけを受ける。
	if u, err := uuid.Parse(id); err != nil || u.String() != id {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("IDの形式が正しくありません"))
	}
	return nil
}

func page(token string, size, fallback int32) (string, int32, error) {
	if token == "" {
		token = uuid.Max().String()
	} else if err := requireID(token); err != nil {
		return "", 0, err
	}
	if size <= 0 {
		size = fallback
	}
	return token, min(size, maxPageSize), nil
}

// toError は業務のエラーをAPIのエラーに変える。それ以外はそのまま返し、server が中身を隠す。
func toError(err error) error {
	for code, targets := range map[connect.Code][]error{
		connect.CodeInvalidArgument: {
			domain.ErrInvalidQuantity, domain.ErrInvalidAddress, domain.ErrReasonRequired, domain.ErrInvalidReturn, domain.ErrInvalidOptions,
			usecase.ErrInvalidKey, usecase.ErrInvalidToken, usecase.ErrInvalidReturnURL, usecase.ErrInvalidDiscount, usecase.ErrInvalidSearch,
		},
		connect.CodeFailedPrecondition: {
			domain.ErrCartFull, domain.ErrNotPurchasable, domain.ErrNotCancelable, domain.ErrPreparing, domain.ErrShipped,
			domain.ErrNotReturnable, domain.ErrReturnAnswered, domain.ErrPersonalized,
		},
		connect.CodeResourceExhausted: {domain.ErrTooManyDeclined, domain.ErrTooManyAwaiting},
		connect.CodeAlreadyExists:     {usecase.ErrKeyReused},
		connect.CodeNotFound:          {domain.ErrOrderNotFound, domain.ErrReturnNotFound},
	} {
		for _, target := range targets {
			if errors.Is(err, target) {
				return connect.NewError(code, target)
			}
		}
	}
	return err
}
