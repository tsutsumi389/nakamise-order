// Package convert は、業務の言葉をAPIとイベントの形に置き換える。
package convert

import (
	"time"

	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

var TaxCategory = map[domain.TaxCategory]catalogv1.TaxCategory{
	domain.TaxStandard: catalogv1.TaxCategory_TAX_CATEGORY_STANDARD,
	domain.TaxReduced:  catalogv1.TaxCategory_TAX_CATEGORY_REDUCED,
}

var SellerStatus = map[domain.SellerStatus]orderv1.SellerOrderStatus{
	domain.SellerPending:   orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_PENDING,
	domain.SellerConfirmed: orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_CONFIRMED,
	domain.SellerPreparing: orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_PREPARING,
	domain.SellerShipped:   orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_SHIPPED,
	domain.SellerDelivered: orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_DELIVERED,
	domain.SellerCanceled:  orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_CANCELED,
}

var CanceledBy = map[domain.CanceledBy]orderv1.CanceledBy{
	domain.ByBuyer: orderv1.CanceledBy_CANCELED_BY_BUYER,
	domain.ByShop:  orderv1.CanceledBy_CANCELED_BY_SHOP,
	domain.ByStaff: orderv1.CanceledBy_CANCELED_BY_STAFF,
}

var ReturnStatus = map[domain.ReturnStatus]orderv1.ReturnStatus{
	domain.ReturnRequested:   orderv1.ReturnStatus_RETURN_STATUS_REQUESTED,
	domain.ReturnApproved:    orderv1.ReturnStatus_RETURN_STATUS_APPROVED,
	domain.ReturnRejected:    orderv1.ReturnStatus_RETURN_STATUS_REJECTED,
	domain.ReturnRefunding:   orderv1.ReturnStatus_RETURN_STATUS_REFUNDING,
	domain.ReturnRefunded:    orderv1.ReturnStatus_RETURN_STATUS_REFUNDED,
	domain.ReturnNotAccepted: orderv1.ReturnStatus_RETURN_STATUS_NOT_ACCEPTED,
}

var ReturnReason = map[domain.ReturnReason]orderv1.ReturnReason{
	domain.ReasonDefective:   orderv1.ReturnReason_RETURN_REASON_DEFECTIVE,
	domain.ReasonWrongItem:   orderv1.ReturnReason_RETURN_REASON_WRONG_ITEM,
	domain.ReasonChangedMind: orderv1.ReturnReason_RETURN_REASON_CHANGED_MIND,
}

var orderStatus = map[domain.Status]orderv1.OrderStatus{
	domain.AwaitingPayment: orderv1.OrderStatus_ORDER_STATUS_AWAITING_PAYMENT,
	domain.Confirmed:       orderv1.OrderStatus_ORDER_STATUS_CONFIRMED,
	domain.Failed:          orderv1.OrderStatus_ORDER_STATUS_FAILED,
}

var failureReason = map[domain.FailureReason]orderv1.OrderFailureReason{
	domain.FailedDeclined:       orderv1.OrderFailureReason_ORDER_FAILURE_REASON_PAYMENT_DECLINED,
	domain.FailedAuthentication: orderv1.OrderFailureReason_ORDER_FAILURE_REASON_AUTHENTICATION_FAILED,
	domain.FailedExpired:        orderv1.OrderFailureReason_ORDER_FAILURE_REASON_EXPIRED,
	domain.FailedOutOfStock:     orderv1.OrderFailureReason_ORDER_FAILURE_REASON_OUT_OF_STOCK,
	domain.FailedDiscount:       orderv1.OrderFailureReason_ORDER_FAILURE_REASON_DISCOUNT_UNAVAILABLE,
}

var cartIssue = map[domain.Issue]orderv1.CartIssue{
	domain.IssueNotPurchasable:  orderv1.CartIssue_CART_ISSUE_NOT_PURCHASABLE,
	domain.IssueOutOfStock:      orderv1.CartIssue_CART_ISSUE_OUT_OF_STOCK,
	domain.IssueInsufficientQty: orderv1.CartIssue_CART_ISSUE_INSUFFICIENT_STOCK,
	domain.IssueOptionsChanged:  orderv1.CartIssue_CART_ISSUE_OPTIONS_CHANGED,
}

var couponIssue = map[domain.CouponIssue]orderv1.CouponIssue{
	domain.CouponNotFound:    orderv1.CouponIssue_COUPON_ISSUE_NOT_FOUND,
	domain.CouponMinPurchase: orderv1.CouponIssue_COUPON_ISSUE_MIN_PURCHASE,
	domain.CouponUsedUp:      orderv1.CouponIssue_COUPON_ISSUE_USED_UP,
}

func Cart(c *domain.Cart) *orderv1.Cart {
	res := &orderv1.Cart{
		TotalYen: c.Total(), Orderable: c.Orderable(), MallDiscountYen: c.MallDiscount(), Points: c.Points(),
		CouponName: c.Promotion.CouponName, CouponIssue: couponIssue[c.Promotion.Issue],
		PointsBalance: c.Promotion.Balance, MaxPoints: c.Promotion.MaxPoints, PointsToEarn: c.Promotion.Earn,
	}
	for _, s := range c.Shops {
		shop := &orderv1.CartShop{ShopId: s.ID, ShopName: s.Name, ItemsTotalYen: s.ItemsTotal, ShippingFeeYen: s.ShippingFee, TotalYen: s.Total(), DiscountYen: s.Discount, ShipBy: s.ShipBy, ShippingFeeVaries: s.FeeVaries}
		for _, l := range s.Lines {
			line := &orderv1.CartLine{
				SkuId: l.SKUID, ProductId: l.ProductID, ProductName: l.ProductName, SkuName: l.SKUName, ImageUrl: l.ImageURL,
				UnitPriceYen: l.UnitPrice, Quantity: l.Quantity, Issue: cartIssue[l.Issue],
				Customizations: customizations(l.Customizations), OptionsYen: l.Extra,
			}
			if l.Issue == domain.IssueInsufficientQty { // それ以外では在庫数を見せない
				line.Available = l.Available
			}
			shop.Lines = append(shop.Lines, line)
		}
		res.Shops = append(res.Shops, shop)
	}
	return res
}

func customizations(list []domain.Customization) []*orderv1.Customization {
	res := make([]*orderv1.Customization, len(list))
	for i, c := range list {
		res[i] = &orderv1.Customization{Quantity: c.Quantity}
		for _, a := range c.Answers {
			res[i].Answers = append(res[i].Answers, &orderv1.OptionAnswer{Option: a.Option, Value: a.Value, ExtraYen: a.Extra, Text: a.Text})
		}
	}
	return res
}

func Order(o *domain.Order) *orderv1.Order {
	res := &orderv1.Order{
		Id: o.ID, Number: o.Number, Status: orderStatus[o.Status], FailureReason: failureReason[o.FailureReason],
		TotalYen: o.Total, CouponName: o.CouponName, ShippingAddress: address(o.Address), PlacedAt: timestamppb.New(o.PlacedAt),
	}
	for _, so := range o.SellerOrders {
		res.SellerOrders = append(res.SellerOrders, SellerOrder(so))
	}
	return res
}

func SellerOrder(so domain.SellerOrder) *orderv1.SellerOrder {
	res := &orderv1.SellerOrder{
		Id: so.ID, ShopId: so.ShopID, ShopName: so.ShopName, Status: SellerStatus[so.Status],
		ItemsTotalYen: so.ItemsTotal, ShippingFeeYen: so.ShippingFee, TotalYen: so.Total,
		DiscountYen: so.Discount, MallDiscountYen: so.Mall, Points: so.Points, ShipBy: so.ShipBy,
		CanceledBy: CanceledBy[so.CanceledBy], CancelReason: so.CancelReason, RefundedYen: so.Refunded,
		Delivery: delivery(so.Delivery), Cancelable: so.Status == domain.SellerConfirmed, Returnable: so.Returnable(time.Now()),
	}
	for i := range so.Returns {
		res.Returns = append(res.Returns, Return(so.ID, &so.Returns[i]))
	}
	for _, l := range so.Lines {
		res.Lines = append(res.Lines, &orderv1.OrderLine{
			SkuId: l.SKUID, ProductId: l.ProductID, ProductName: l.ProductName, SkuName: l.SKUName, ImageUrl: l.ImageURL,
			UnitPriceYen: l.UnitPrice, Quantity: l.Quantity, AmountYen: l.Amount(), DiscountYen: l.Discount, TaxCategory: TaxCategory[l.Tax],
			Customizations: customizations(l.Customizations), OptionsYen: l.Extra,
		})
	}
	res.Taxes = Taxes(so.Taxes)
	return res
}

// ShopOrder は店舗に見せる形にする。o には、その店舗の店舗別注文だけが入っていること。
// 取り消した注文では、発送に要らなくなった届け先を見せない。
func ShopOrder(o *domain.Order, so domain.SellerOrder) *orderv1.ShopOrder {
	res := &orderv1.ShopOrder{OrderNumber: o.Number, SellerOrder: SellerOrder(so), PlacedAt: timestamppb.New(o.PlacedAt)}
	if so.Status != domain.SellerCanceled {
		res.ShippingAddress = address(o.Address)
	}
	return res
}

func address(a domain.Address) *orderv1.ShippingAddress {
	return &orderv1.ShippingAddress{
		RecipientName: a.Recipient, PostalCode: a.PostalCode, Prefecture: a.Prefecture, AddressLine1: a.Line1, AddressLine2: a.Line2, PhoneNumber: a.Phone,
	}
}

func delivery(d domain.Delivery) *orderv1.Delivery {
	if d.ShippedAt.IsZero() {
		return nil
	}
	return &orderv1.Delivery{
		CarrierName: d.CarrierName, TrackingNumber: d.Number, TrackingUrl: d.URL, ShippedAt: timestamp(d.ShippedAt), DeliveredAt: timestamp(d.DeliveredAt),
	}
}

func timestamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func Return(sellerOrderID string, r *domain.Return) *orderv1.Return {
	return &orderv1.Return{
		Id: r.ID, SellerOrderId: sellerOrderID, Status: ReturnStatus[r.Status], Reason: ReturnReason[r.Reason], Detail: r.Detail,
		Lines: ReturnLines(r.Lines), ShopNote: r.ShopNote, RefundYen: r.Refund, RefundPoints: r.Points, RequestedAt: timestamppb.New(r.RequestedAt),
	}
}

func ReturnLines(lines []domain.ReturnLine) []*orderv1.ReturnLine {
	res := make([]*orderv1.ReturnLine, len(lines))
	for i, l := range lines {
		res[i] = &orderv1.ReturnLine{SkuId: l.SKUID, Quantity: l.Quantity, AcceptedQuantity: l.Accepted}
	}
	return res
}

// Taxes は、税率ごとの内訳を返す。
func Taxes(taxes []domain.Tax) []*orderv1.TaxSummary {
	res := make([]*orderv1.TaxSummary, len(taxes))
	for i, t := range taxes {
		res[i] = &orderv1.TaxSummary{TaxCategory: TaxCategory[t.Category], RateBps: int32(t.RateBps), TaxableYen: t.Taxable, TaxYen: t.Amount}
	}
	return res
}
