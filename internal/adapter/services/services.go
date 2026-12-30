// Package services は、catalog、seller、inventory、payment、fulfillment、promotion のAPIを呼ぶ。
package services

import (
	"context"
	"net/http"

	"connectrpc.com/connect"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1/catalogv1connect"
	fulfillmentv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/fulfillment/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/fulfillment/v1/fulfillmentv1connect"
	inventoryv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/inventory/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/inventory/v1/inventoryv1connect"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	paymentv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/payment/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/payment/v1/paymentv1connect"
	promotionv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/promotion/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/promotion/v1/promotionv1connect"
	sellerv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/seller/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/seller/v1/sellerv1connect"
	"golang.org/x/sync/errgroup"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
	"github.com/tsutsumi389/nakamise-order/internal/usecase"
)

// Services は usecase.Services の実装。
type Services struct {
	catalog     catalogv1connect.CatalogServiceClient
	seller      sellerv1connect.SellerServiceClient
	inventory   inventoryv1connect.InventoryServiceClient
	payment     paymentv1connect.PaymentServiceClient
	fulfillment fulfillmentv1connect.FulfillmentServiceClient
	promotion   promotionv1connect.PromotionServiceClient
}

func New(c *http.Client, url string, opts connect.ClientOption) *Services {
	return &Services{
		catalog:     catalogv1connect.NewCatalogServiceClient(c, url, opts),
		seller:      sellerv1connect.NewSellerServiceClient(c, url, opts),
		inventory:   inventoryv1connect.NewInventoryServiceClient(c, url, opts),
		payment:     paymentv1connect.NewPaymentServiceClient(c, url, opts),
		fulfillment: fulfillmentv1connect.NewFulfillmentServiceClient(c, url, opts),
		promotion:   promotionv1connect.NewPromotionServiceClient(c, url, opts),
	}
}

var taxCategories = map[catalogv1.TaxCategory]domain.TaxCategory{
	catalogv1.TaxCategory_TAX_CATEGORY_STANDARD: domain.TaxStandard,
	catalogv1.TaxCategory_TAX_CATEGORY_REDUCED:  domain.TaxReduced,
}

func (s *Services) Offers(ctx context.Context, skuIDs []string) (map[string]domain.Offer, error) {
	r, err := s.catalog.BatchGetSkus(ctx, connect.NewRequest(&catalogv1.BatchGetSkusRequest{SkuIds: skuIDs}))
	if err != nil {
		return nil, err
	}
	res := map[string]domain.Offer{}
	for _, o := range r.Msg.GetOffers() {
		tax, ok := taxCategories[o.GetTaxCategory()]
		res[o.GetSkuId()] = domain.Offer{
			SKUID: o.GetSkuId(), ProductID: o.GetProductId(), ShopID: o.GetShopId(), ProductName: o.GetProductName(), SKUName: o.GetSkuName(),
			ImageURL: o.GetImageUrl(), UnitPrice: o.GetPriceYen(), Tax: tax,
			Options:     options(o.GetOptions()),
			Purchasable: o.GetPurchasable() && ok, // 知らない税区分の商品は、税額を間違えないよう売らない
		}
	}
	return res, nil
}

func options(list []*catalogv1.ProductOption) []domain.Option {
	res := make([]domain.Option, len(list))
	for i, o := range list {
		res[i] = domain.Option{
			Name: o.GetName(), Required: o.GetRequired(), Text: o.GetKind() == catalogv1.OptionKind_OPTION_KIND_TEXT,
			MaxLength: int(o.GetMaxLength()), Extra: o.GetExtraYen(), Choices: map[string]int64{},
		}
		for _, c := range o.GetChoices() {
			res[i].Choices[c.GetName()] = c.GetExtraYen()
		}
	}
	return res
}

func (s *Services) Shops(ctx context.Context, shopIDs []string) (map[string]domain.Shop, error) {
	got := make([]domain.Shop, len(shopIDs))
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(8)
	for i, id := range shopIDs {
		g.Go(func() error {
			r, err := s.seller.GetPublicShop(ctx, connect.NewRequest(&sellerv1.GetPublicShopRequest{ShopId: id}))
			if connect.CodeOf(err) == connect.CodeNotFound {
				return nil // 退店した店舗。注文を受け付けない店舗として扱う
			}
			if err != nil {
				return err
			}
			shop := r.Msg.GetShop()
			fees := map[string]int64{}
			for _, f := range shop.GetShippingRule().GetRegionalFees() {
				fees[f.GetPrefecture()] = f.GetFeeYen()
			}
			got[i] = domain.Shop{
				Name: shop.GetProfile().GetName(), AcceptingOrders: shop.GetAcceptingOrders(),
				ShippingFee: shop.GetShippingRule().GetFlatFeeYen(), FreeThreshold: shop.GetShippingRule().GetFreeThresholdYen(),
				RegionalFees: fees, ShipBy: shop.GetShipBy(),
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	res := make(map[string]domain.Shop, len(shopIDs))
	for i, id := range shopIDs {
		res[id] = got[i]
	}
	return res, nil
}

func (s *Services) Availability(ctx context.Context, skuIDs []string) (map[string]int64, error) {
	r, err := s.inventory.BatchGetAvailability(ctx, connect.NewRequest(&inventoryv1.BatchGetAvailabilityRequest{SkuIds: skuIDs}))
	if err != nil {
		return nil, err
	}
	res := map[string]int64{}
	for _, a := range r.Msg.GetAvailabilities() {
		res[a.GetSkuId()] = a.GetAvailable()
	}
	return res, nil
}

func (s *Services) Reserve(ctx context.Context, o *domain.Order, key string) (string, bool, error) {
	req := &inventoryv1.ReserveStockRequest{OrderId: o.ID, TtlSeconds: int32(domain.PaymentWindow.Seconds()), IdempotencyKey: key}
	for _, so := range o.SellerOrders {
		for _, l := range so.Lines {
			req.Lines = append(req.Lines, &inventoryv1.ReserveLine{ShopId: so.ShopID, SkuId: l.SKUID, Quantity: l.Quantity})
		}
	}
	r, err := s.inventory.ReserveStock(ctx, connect.NewRequest(req))
	if err != nil {
		return "", false, err
	}
	return r.Msg.GetReservation().GetId(), r.Msg.GetReservation() != nil, nil
}

func (s *Services) ConfirmReservation(ctx context.Context, id string) error {
	_, err := s.inventory.ConfirmReservation(ctx, connect.NewRequest(&inventoryv1.ConfirmReservationRequest{ReservationId: id}))
	if connect.CodeOf(err) == connect.CodeFailedPrecondition {
		return usecase.ErrReservationEnded
	}
	return err
}

func (s *Services) ReleaseReservation(ctx context.Context, id string) error {
	_, err := s.inventory.ReleaseReservation(ctx, connect.NewRequest(&inventoryv1.ReleaseReservationRequest{ReservationId: id}))
	return err
}

func (s *Services) Quote(ctx context.Context, d domain.DiscountRequest) (domain.Discount, error) {
	r, err := s.promotion.QuoteDiscount(ctx, connect.NewRequest(&promotionv1.QuoteDiscountRequest{Input: discountInput(d)}))
	if err != nil {
		return domain.Discount{}, err
	}
	return discount(r.Msg.GetDiscount()), nil
}

func (s *Services) HoldDiscount(ctx context.Context, orderID string, d domain.DiscountRequest) (domain.Discount, error) {
	r, err := s.promotion.HoldDiscount(ctx, connect.NewRequest(&promotionv1.HoldDiscountRequest{
		OrderId: orderID, Input: discountInput(d), TtlSeconds: int32(domain.DiscountHold.Seconds()),
	}))
	if err != nil {
		return domain.Discount{}, unavailable(err)
	}
	return discount(r.Msg.GetDiscount()), nil
}

func (s *Services) ConfirmDiscount(ctx context.Context, orderID string) error {
	_, err := s.promotion.ConfirmDiscount(ctx, connect.NewRequest(&promotionv1.ConfirmDiscountRequest{OrderId: orderID}))
	return unavailable(err)
}

func (s *Services) ReleaseDiscount(ctx context.Context, orderID string) error {
	_, err := s.promotion.ReleaseDiscount(ctx, connect.NewRequest(&promotionv1.ReleaseDiscountRequest{OrderId: orderID}))
	return err
}

func unavailable(err error) error {
	if connect.CodeOf(err) == connect.CodeFailedPrecondition {
		return usecase.ErrDiscountUnavailable
	}
	return err
}

func discountInput(r domain.DiscountRequest) *promotionv1.DiscountInput {
	in := &promotionv1.DiscountInput{BuyerSubject: r.Buyer, CouponCode: r.Coupon, Points: r.Points}
	for _, s := range r.Shops {
		in.Shops = append(in.Shops, &promotionv1.DiscountShop{ShopId: s.ID, ItemsTotalYen: s.ItemsTotal, ShippingFeeYen: s.ShippingFee})
	}
	return in
}

var couponIssues = map[orderv1.CouponIssue]domain.CouponIssue{
	orderv1.CouponIssue_COUPON_ISSUE_UNSPECIFIED:  domain.CouponOK,
	orderv1.CouponIssue_COUPON_ISSUE_MIN_PURCHASE: domain.CouponMinPurchase,
	orderv1.CouponIssue_COUPON_ISSUE_USED_UP:      domain.CouponUsedUp,
}

func discount(d *promotionv1.Discount) domain.Discount {
	issue, ok := couponIssues[d.GetCouponIssue()]
	if !ok {
		issue = domain.CouponNotFound
	}
	res := domain.Discount{
		Promotion: domain.Promotion{
			CouponName: d.GetCouponName(), Issue: issue, Balance: d.GetPointsBalance(), MaxPoints: d.GetMaxPoints(), Earn: d.GetPointsToEarn(),
		},
		Shops: map[string]domain.ShopDiscount{},
	}
	for _, s := range d.GetShops() {
		res.Shops[s.GetShopId()] = domain.ShopDiscount{Discount: s.GetDiscountYen(), Mall: s.GetMallDiscountYen(), Points: s.GetPoints()}
	}
	return res
}

func (s *Services) Authorize(ctx context.Context, o *domain.Order) (usecase.Payment, error) {
	r, err := s.payment.AuthorizePayment(ctx, connect.NewRequest(&paymentv1.AuthorizePaymentRequest{
		OrderId: o.ID, AmountYen: o.Total, PaymentMethodToken: o.Token, ReturnUrl: o.ReturnURL, IdempotencyKey: o.ID,
	}))
	if err != nil {
		return usecase.Payment{}, err
	}
	return payment(r.Msg.GetPayment()), nil
}

func (s *Services) SyncPayment(ctx context.Context, id string) (usecase.Payment, error) {
	r, err := s.payment.SyncPayment(ctx, connect.NewRequest(&paymentv1.SyncPaymentRequest{PaymentId: id}))
	if err != nil {
		return usecase.Payment{}, err
	}
	return payment(r.Msg.GetPayment()), nil
}

func (s *Services) CapturePayment(ctx context.Context, id string) (usecase.Payment, error) {
	r, err := s.payment.CapturePayment(ctx, connect.NewRequest(&paymentv1.CapturePaymentRequest{PaymentId: id}))
	if err != nil {
		return usecase.Payment{}, err
	}
	return payment(r.Msg.GetPayment()), nil
}

func (s *Services) CancelPayment(ctx context.Context, id string) (usecase.Payment, error) {
	r, err := s.payment.CancelPayment(ctx, connect.NewRequest(&paymentv1.CancelPaymentRequest{PaymentId: id}))
	if err != nil {
		return usecase.Payment{}, err
	}
	return payment(r.Msg.GetPayment()), nil
}

var paymentStatuses = map[paymentv1.PaymentStatus]usecase.PaymentStatus{
	paymentv1.PaymentStatus_PAYMENT_STATUS_REQUIRES_ACTION: usecase.PaymentRequiresAction,
	paymentv1.PaymentStatus_PAYMENT_STATUS_AUTHORIZED:      usecase.PaymentAuthorized,
	paymentv1.PaymentStatus_PAYMENT_STATUS_CAPTURED:        usecase.PaymentCaptured,
	paymentv1.PaymentStatus_PAYMENT_STATUS_CANCELED:        usecase.PaymentCanceled,
	paymentv1.PaymentStatus_PAYMENT_STATUS_FAILED:          usecase.PaymentFailed,
}

func payment(p *paymentv1.Payment) usecase.Payment {
	res := usecase.Payment{ID: p.GetId(), Status: paymentStatuses[p.GetStatus()], ActionURL: p.GetActionUrl()}
	if res.Status == usecase.PaymentFailed {
		switch p.GetFailureReason() {
		case paymentv1.PaymentFailureReason_PAYMENT_FAILURE_REASON_AUTHENTICATION_FAILED:
			res.Reason = domain.FailedAuthentication
		case paymentv1.PaymentFailureReason_PAYMENT_FAILURE_REASON_EXPIRED:
			res.Reason = domain.FailedExpired
		default:
			res.Reason = domain.FailedDeclined
		}
	}
	return res
}

var stoppedBy = map[domain.CanceledBy]fulfillmentv1.StoppedBy{
	domain.ByBuyer: fulfillmentv1.StoppedBy_STOPPED_BY_BUYER,
	domain.ByShop:  fulfillmentv1.StoppedBy_STOPPED_BY_SHOP,
	domain.ByStaff: fulfillmentv1.StoppedBy_STOPPED_BY_STAFF,
}

func (s *Services) StopShipment(ctx context.Context, orderID, shopID string, c usecase.CancelInput) error {
	_, err := s.fulfillment.StopShipment(ctx, connect.NewRequest(&fulfillmentv1.StopShipmentRequest{
		OrderId: orderID, ShopId: shopID, SellerOrderId: c.SellerOrderID, StoppedBy: stoppedBy[c.By], RequestedBy: c.RequestedBy, Reason: c.Reason,
	}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		return err
	}
	if c.By == domain.ByBuyer {
		return domain.ErrPreparing
	}
	return domain.ErrShipped
}
