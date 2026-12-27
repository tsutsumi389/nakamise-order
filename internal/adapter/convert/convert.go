// Package convert は、業務の言葉をAPIとイベントの形に置き換える。
package convert

import (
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
	domain.SellerCanceled:  orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_CANCELED,
}

var CanceledBy = map[domain.CanceledBy]orderv1.CanceledBy{
	domain.ByBuyer: orderv1.CanceledBy_CANCELED_BY_BUYER,
	domain.ByShop:  orderv1.CanceledBy_CANCELED_BY_SHOP,
	domain.ByStaff: orderv1.CanceledBy_CANCELED_BY_STAFF,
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
}

var cartIssue = map[domain.Issue]orderv1.CartIssue{
	domain.IssueNotPurchasable:  orderv1.CartIssue_CART_ISSUE_NOT_PURCHASABLE,
	domain.IssueOutOfStock:      orderv1.CartIssue_CART_ISSUE_OUT_OF_STOCK,
	domain.IssueInsufficientQty: orderv1.CartIssue_CART_ISSUE_INSUFFICIENT_STOCK,
}

func Cart(c *domain.Cart) *orderv1.Cart {
	res := &orderv1.Cart{TotalYen: c.Total(), Orderable: c.Orderable()}
	for _, s := range c.Shops {
		shop := &orderv1.CartShop{ShopId: s.ID, ShopName: s.Name, ItemsTotalYen: s.ItemsTotal, ShippingFeeYen: s.ShippingFee, TotalYen: s.Total()}
		for _, l := range s.Lines {
			line := &orderv1.CartLine{
				SkuId: l.SKUID, ProductId: l.ProductID, ProductName: l.ProductName, SkuName: l.SKUName, ImageUrl: l.ImageURL,
				UnitPriceYen: l.UnitPrice, Quantity: l.Quantity, Issue: cartIssue[l.Issue],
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

func Order(o *domain.Order) *orderv1.Order {
	res := &orderv1.Order{
		Id: o.ID, Number: o.Number, Status: orderStatus[o.Status], FailureReason: failureReason[o.FailureReason],
		TotalYen: o.Total, ShippingAddress: address(o.Address), PlacedAt: timestamppb.New(o.PlacedAt),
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
		CanceledBy: CanceledBy[so.CanceledBy], CancelReason: so.CancelReason, RefundedYen: so.Refunded,
	}
	for _, l := range so.Lines {
		res.Lines = append(res.Lines, &orderv1.OrderLine{
			SkuId: l.SKUID, ProductId: l.ProductID, ProductName: l.ProductName, SkuName: l.SKUName, ImageUrl: l.ImageURL,
			UnitPriceYen: l.UnitPrice, Quantity: l.Quantity, AmountYen: l.Amount(), TaxCategory: TaxCategory[l.Tax],
		})
	}
	for _, t := range so.Taxes {
		res.Taxes = append(res.Taxes, &orderv1.TaxSummary{TaxCategory: TaxCategory[t.Category], RateBps: int32(t.RateBps), TaxableYen: t.Taxable, TaxYen: t.Amount})
	}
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
