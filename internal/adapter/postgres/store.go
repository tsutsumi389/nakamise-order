// Package postgres はカートと注文を PostgreSQL に保存する。
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tsutsumi389/nakamise-service-kit/event"
	kitpg "github.com/tsutsumi389/nakamise-service-kit/postgres"

	"github.com/tsutsumi389/nakamise-order/internal/adapter/postgres/sqlcgen"
	"github.com/tsutsumi389/nakamise-order/internal/domain"
	"github.com/tsutsumi389/nakamise-order/internal/usecase"
)

// Store は usecase.Store の実装。
type Store struct {
	pool   *pgxpool.Pool
	outbox *event.Outbox
}

func NewStore(pool *pgxpool.Pool, outbox *event.Outbox) *Store {
	return &Store{pool: pool, outbox: outbox}
}

func (s *Store) q() *sqlcgen.Queries { return sqlcgen.New(s.pool) }

func (s *Store) InTx(ctx context.Context, fn func(usecase.Tx) error) error {
	return kitpg.InTx(ctx, s.pool, func(tx pgx.Tx) error { return fn(s.WithTx(tx)) })
}

// WithTx は、すでに始まっているトランザクションの中で使う usecase.Tx を返す。
func (s *Store) WithTx(tx pgx.Tx) usecase.Tx {
	return &txStore{tx: tx, q: sqlcgen.New(tx), outbox: s.outbox}
}

func (s *Store) ListCart(ctx context.Context, buyer string) ([]domain.Item, error) {
	rows, err := s.q().ListCart(ctx, buyer)
	if err != nil {
		return nil, err
	}
	res := make([]domain.Item, len(rows))
	for i, r := range rows {
		res[i] = domain.Item{SKUID: r.SkuID, Quantity: r.Quantity}
		if err := json.Unmarshal(r.Customizations, &res[i].Customizations); err != nil {
			return nil, fmt.Errorf("カートの選択肢への答え: %w", err)
		}
	}
	return res, nil
}

func (s *Store) SetCart(ctx context.Context, buyer string, it domain.Item) error {
	if it.Quantity == 0 {
		return s.q().DeleteCartItems(ctx, sqlcgen.DeleteCartItemsParams{Buyer: buyer, SkuIds: []string{it.SKUID}})
	}
	answers, err := customizations(it.Customizations)
	if err != nil {
		return err
	}
	return kitpg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlcgen.New(tx)
		if err := q.UpsertCartItem(ctx, sqlcgen.UpsertCartItemParams{Buyer: buyer, SkuID: it.SKUID, Quantity: it.Quantity, Customizations: answers}); err != nil {
			return err
		}
		n, err := q.CountCart(ctx, buyer)
		if err == nil && n > domain.MaxCartLines {
			return domain.ErrCartFull
		}
		return err
	})
}

func customizations(list []domain.Customization) ([]byte, error) {
	if list == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(list)
}

func (s *Store) InsertOrder(ctx context.Context, o *domain.Order, firstCheck time.Time) (existing *domain.Order, err error) {
	address, err := json.Marshal(o.Address)
	if err != nil {
		return nil, err
	}
	err = kitpg.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlcgen.New(tx)
		if err := q.LockBuyer(ctx, o.Buyer); err != nil {
			return err
		}
		n, err := q.InsertOrder(ctx, sqlcgen.InsertOrderParams{
			ID: o.ID, Number: o.Number, Buyer: o.Buyer, IdempotencyKey: o.Key, RequestHash: o.RequestHash, Status: string(o.Status),
			TotalYen: o.Total, CouponCode: o.CouponCode, CouponName: o.CouponName, ShippingAddress: address, PlacedAt: o.PlacedAt, PaymentMethodToken: o.Token, ReturnUrl: o.ReturnURL,
			ExpiresAt: o.ExpiresAt, NextCheckAt: firstCheck,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			row, err := q.FindOrder(ctx, sqlcgen.FindOrderParams{Buyer: o.Buyer, IdempotencyKey: o.Key})
			if err != nil {
				return err
			}
			existing, err = load(ctx, q, row)
			return err
		}
		tried, err := q.CountAttempts(ctx, sqlcgen.CountAttemptsParams{Buyer: o.Buyer, ExceptID: o.ID, Since: o.PlacedAt.Add(-domain.DeclinedWindow)})
		if err != nil {
			return err
		}
		if err := domain.CheckAttempts(tried.Declined, tried.Awaiting); err != nil {
			return err
		}
		for _, so := range o.SellerOrders {
			taxes, err := json.Marshal(so.Taxes)
			if err != nil {
				return err
			}
			if err := q.InsertSellerOrder(ctx, sqlcgen.InsertSellerOrderParams{
				ID: so.ID, OrderID: o.ID, ShopID: so.ShopID, ShopName: so.ShopName, Status: string(so.Status),
				ItemsTotalYen: so.ItemsTotal, ShippingFeeYen: so.ShippingFee, TotalYen: so.Total, Taxes: taxes,
				DiscountYen: so.Discount, MallDiscountYen: so.Mall, Points: so.Points, ShipBy: so.ShipBy,
			}); err != nil {
				return err
			}
			for i, l := range so.Lines {
				answers, err := customizations(l.Customizations)
				if err != nil {
					return err
				}
				if err := q.InsertOrderLine(ctx, sqlcgen.InsertOrderLineParams{
					SellerOrderID: so.ID, Position: int32(i), SkuID: l.SKUID, ProductID: l.ProductID, ProductName: l.ProductName, SkuName: l.SKUName,
					ImageUrl: l.ImageURL, UnitPriceYen: l.UnitPrice, Quantity: l.Quantity, TaxCategory: string(l.Tax), DiscountYen: l.Discount,
					Customizations: answers, OptionsYen: l.Extra,
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return existing, err
}

func (s *Store) FindOrder(ctx context.Context, buyer, key string) (*domain.Order, bool, error) {
	row, err := s.q().FindOrder(ctx, sqlcgen.FindOrderParams{Buyer: buyer, IdempotencyKey: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	o, err := load(ctx, s.q(), row)
	return o, err == nil, err
}

func (s *Store) GetOrder(ctx context.Context, id string) (*domain.Order, error) {
	row, err := s.q().GetOrder(ctx, id)
	return found(ctx, s.q(), row, err)
}

func (s *Store) GetOrderOf(ctx context.Context, sellerOrderID string) (*domain.Order, error) {
	row, err := s.q().GetOrderOf(ctx, sellerOrderID)
	return found(ctx, s.q(), row, err)
}

func (s *Store) ListOrders(ctx context.Context, buyer, before string, limit int32) ([]*domain.Order, error) {
	rows, err := s.q().ListOrders(ctx, sqlcgen.ListOrdersParams{Buyer: buyer, Before: before, MaxRows: limit})
	if err != nil {
		return nil, err
	}
	return s.whole(ctx, rows)
}

func (s *Store) SearchOrders(ctx context.Context, w usecase.Search, before string, limit int32) ([]*domain.Order, error) {
	rows, err := s.q().SearchOrders(ctx, sqlcgen.SearchOrdersParams{
		Number: w.Number, Phone: w.Phone, Buyer: w.Buyer, ShopID: w.ShopID, Status: string(w.Status), SellerStatus: string(w.SellerStatus),
		PlacedFrom: w.From, PlacedTo: w.To, Before: before, MaxRows: limit,
	})
	if err != nil {
		return nil, err
	}
	return s.whole(ctx, rows)
}

// whole は、注文に店舗別注文をすべて付けて返す。
func (s *Store) whole(ctx context.Context, rows []sqlcgen.Order) ([]*domain.Order, error) {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	sellers, err := s.q().ListSellerOrders(ctx, ids)
	if err != nil {
		return nil, err
	}
	return assemble(ctx, s.q(), rows, sellers)
}

func (s *Store) GetShopOrder(ctx context.Context, shopID, sellerOrderID string) (*domain.Order, error) {
	row, err := s.q().GetShopOrder(ctx, sqlcgen.GetShopOrderParams{ShopID: shopID, ID: sellerOrderID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	res, err := s.shopOrders(ctx, []sqlcgen.SellerOrder{row})
	if err != nil {
		return nil, err
	}
	return res[0], nil
}

func (s *Store) ListShopOrders(ctx context.Context, shopID string, status domain.SellerStatus, before string, limit int32) ([]*domain.Order, error) {
	rows, err := s.q().ListShopOrders(ctx, sqlcgen.ListShopOrdersParams{ShopID: shopID, Before: before, Status: string(status), MaxRows: limit})
	if err != nil {
		return nil, err
	}
	return s.shopOrders(ctx, rows)
}

func (s *Store) ListShopReturns(ctx context.Context, shopID string, status domain.ReturnStatus, before string, limit int32) ([]usecase.ShopReturn, error) {
	rows, err := s.q().ListShopReturns(ctx, sqlcgen.ListShopReturnsParams{ShopID: shopID, Before: before, Status: string(status), MaxRows: limit})
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.SellerOrderID
	}
	sellers, err := s.q().ListSellerOrdersByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	orders, err := s.shopOrders(ctx, sellers)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*domain.Order, len(orders))
	for _, o := range orders {
		byID[o.SellerOrders[0].ID] = o
	}
	res := make([]usecase.ShopReturn, len(rows))
	for i, r := range rows {
		o := byID[r.SellerOrderID]
		res[i] = usecase.ShopReturn{Order: o, Return: o.SellerOrders[0].Return(r.ID)}
	}
	return res, nil
}

// shopOrders は、渡した店舗別注文だけを含む注文を、同じ順番で返す。他の店舗の分は読まない。
func (s *Store) shopOrders(ctx context.Context, sellers []sqlcgen.SellerOrder) ([]*domain.Order, error) {
	ids := make([]string, len(sellers))
	for i, r := range sellers {
		ids[i] = r.OrderID
	}
	rows, err := s.q().ListOrdersByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]sqlcgen.Order, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	ordered := make([]sqlcgen.Order, len(sellers))
	for i, id := range ids {
		ordered[i] = byID[id]
	}
	return assemble(ctx, s.q(), ordered, sellers)
}

func (s *Store) Claim(ctx context.Context, id string, now, until time.Time) (*domain.Order, bool, error) {
	row, err := s.q().ClaimOrder(ctx, sqlcgen.ClaimOrderParams{ID: id, Now: now, Until: until})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	o, err := load(ctx, s.q(), row)
	return o, err == nil, err
}

func (s *Store) Unclaim(ctx context.Context, id string, attempts int, next time.Time) error {
	return s.q().UnclaimOrder(ctx, sqlcgen.UnclaimOrderParams{ID: id, Attempts: int32(attempts), NextCheckAt: next})
}

func (s *Store) NextDue(ctx context.Context, now time.Time) (string, bool, error) {
	id, err := s.q().NextDueOrder(ctx, now)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

func (s *Store) SaveProgress(ctx context.Context, o *domain.Order) error {
	return s.q().SaveProgress(ctx, sqlcgen.SaveProgressParams{
		ID: o.ID, ReservationID: o.ReservationID, ReservationRound: int32(o.ReservationRound), PaymentID: o.PaymentID, ActionUrl: o.ActionURL,
	})
}

func found(ctx context.Context, q *sqlcgen.Queries, row sqlcgen.Order, err error) (*domain.Order, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	return load(ctx, q, row)
}

func load(ctx context.Context, q *sqlcgen.Queries, row sqlcgen.Order) (*domain.Order, error) {
	sellers, err := q.ListSellerOrders(ctx, []string{row.ID})
	if err != nil {
		return nil, err
	}
	res, err := assemble(ctx, q, []sqlcgen.Order{row}, sellers)
	if err != nil {
		return nil, err
	}
	return res[0], nil
}

// assemble は、行を注文の形に組み立てる。渡した店舗別注文だけを含める。
func assemble(ctx context.Context, q *sqlcgen.Queries, rows []sqlcgen.Order, sellers []sqlcgen.SellerOrder) ([]*domain.Order, error) {
	ids := make([]string, len(sellers))
	for i, s := range sellers {
		ids[i] = s.ID
	}
	lineRows, err := q.ListLines(ctx, ids)
	if err != nil {
		return nil, err
	}
	lines := map[string][]domain.Line{}
	for _, l := range lineRows {
		var answers []domain.Customization
		if err := json.Unmarshal(l.Customizations, &answers); err != nil {
			return nil, fmt.Errorf("店舗別注文 %s の選択肢への答え: %w", l.SellerOrderID, err)
		}
		lines[l.SellerOrderID] = append(lines[l.SellerOrderID], domain.Line{Quantity: l.Quantity, Customizations: answers, Extra: l.OptionsYen, Discount: l.DiscountYen, Offer: domain.Offer{
			SKUID: l.SkuID, ProductID: l.ProductID, ProductName: l.ProductName, SKUName: l.SkuName, ImageURL: l.ImageUrl,
			UnitPrice: l.UnitPriceYen, Tax: domain.TaxCategory(l.TaxCategory),
		}})
	}
	returnRows, err := q.ListReturns(ctx, ids)
	if err != nil {
		return nil, err
	}
	returns := map[string][]domain.Return{}
	for _, r := range returnRows {
		ret := domain.Return{
			ID: r.ID, Key: r.IdempotencyKey, Status: domain.ReturnStatus(r.Status), Reason: domain.ReturnReason(r.Reason), Detail: r.Detail,
			ShopNote: r.ShopNote, Refund: r.RefundYen, Points: r.RefundPoints, Mall: r.MallDiscountYen, RequestedAt: r.RequestedAt,
		}
		if err := json.Unmarshal(r.Lines, &ret.Lines); err != nil {
			return nil, fmt.Errorf("返品 %s の商品: %w", r.ID, err)
		}
		returns[r.SellerOrderID] = append(returns[r.SellerOrderID], ret)
	}
	res := make([]*domain.Order, len(rows))
	index := make(map[string]*domain.Order, len(rows))
	for i, r := range rows {
		o := &domain.Order{
			ID: r.ID, Number: r.Number, Buyer: r.Buyer, Key: r.IdempotencyKey, RequestHash: r.RequestHash, Status: domain.Status(r.Status),
			FailureReason: domain.FailureReason(r.FailureReason), Total: r.TotalYen, CouponCode: r.CouponCode, CouponName: r.CouponName, PlacedAt: r.PlacedAt, Token: r.PaymentMethodToken,
			ReturnURL: r.ReturnUrl, ReservationID: r.ReservationID, ReservationRound: int(r.ReservationRound), PaymentID: r.PaymentID,
			ActionURL: r.ActionUrl, ExpiresAt: r.ExpiresAt, Attempts: int(r.Attempts),
		}
		if err := json.Unmarshal(r.ShippingAddress, &o.Address); err != nil {
			return nil, fmt.Errorf("注文 %s の届け先: %w", r.ID, err)
		}
		res[i], index[r.ID] = o, o
	}
	for _, s := range sellers {
		so := domain.SellerOrder{
			ID: s.ID, ShopID: s.ShopID, ShopName: s.ShopName, Status: domain.SellerStatus(s.Status), Lines: lines[s.ID],
			ItemsTotal: s.ItemsTotalYen, ShippingFee: s.ShippingFeeYen, Total: s.TotalYen, ShipBy: s.ShipBy,
			ShopDiscount: domain.ShopDiscount{Discount: s.DiscountYen, Mall: s.MallDiscountYen, Points: s.Points},
			CanceledBy:   domain.CanceledBy(s.CanceledBy), CancelReason: s.CancelReason, Refunded: s.RefundedYen,
			Delivery: domain.Delivery{
				Tracking:  domain.Tracking{CarrierName: s.CarrierName, Number: s.TrackingNumber, URL: s.TrackingUrl},
				TrackedAt: s.TrackedAt.Time, ShippedAt: s.ShippedAt.Time, DeliveredAt: s.DeliveredAt.Time,
			},
			Returns: returns[s.ID],
		}
		if err := json.Unmarshal(s.Taxes, &so.Taxes); err != nil {
			return nil, fmt.Errorf("店舗別注文 %s の消費税: %w", s.ID, err)
		}
		index[s.OrderID].SellerOrders = append(index[s.OrderID].SellerOrders, so)
	}
	return res, nil
}
