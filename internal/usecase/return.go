package usecase

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

// Return は、返品の申し込みと、店舗の返事を扱う。
type Return struct{ Store Store }

// Request は、お客さま本人が返品を申し込む。
func (u Return) Request(ctx context.Context, sellerOrderID string, r domain.Return) (o *domain.Order, err error) {
	buyer, err := buyerOf(ctx, authn.KindMember)
	if err != nil {
		return nil, err
	}
	if n := utf8.RuneCountInString(r.Key); n < 1 || n > 100 {
		return nil, ErrInvalidKey
	}
	r.Detail = strings.TrimSpace(r.Detail)
	err = u.Store.InTx(ctx, func(tx Tx) error {
		if o, err = tx.LockOrderOf(ctx, sellerOrderID); err != nil {
			return err
		}
		if o.Buyer != buyer {
			return domain.ErrOrderNotFound
		}
		so := o.SellerOrder(sellerOrderID)
		if i := slices.IndexFunc(so.Returns, func(old domain.Return) bool { return old.Key == r.Key }); i >= 0 {
			if !so.Returns[i].SameRequest(&r) {
				return ErrKeyReused
			}
			return nil
		}
		r.ID = uuid.NewV7().String()
		added, err := so.RequestReturn(r, time.Now())
		if err != nil {
			return err
		}
		if err := tx.InsertReturn(ctx, so, added); err != nil {
			return err
		}
		return tx.PublishReturn(ctx, o, so, added)
	})
	if err != nil {
		return nil, err
	}
	return o, nil
}

// Approve は、店舗が返品を認める。
func (u Return) Approve(ctx context.Context, shopID, id string) error {
	return u.answer(ctx, shopID, id, (*domain.Return).Approve)
}

// Reject は、店舗が返品を断る。
func (u Return) Reject(ctx context.Context, shopID, id, reason string) error {
	return u.answer(ctx, shopID, id, func(r *domain.Return) (bool, error) { return r.Reject(reason) })
}

func (u Return) answer(ctx context.Context, shopID, id string, do func(*domain.Return) (bool, error)) error {
	if err := authn.RequireSeller(ctx, shopID); err != nil {
		return err
	}
	return u.Store.InTx(ctx, func(tx Tx) error {
		o, so, err := lockReturn(ctx, tx, id)
		if err != nil {
			return err
		}
		if so.ShopID != shopID {
			return domain.ErrReturnNotFound
		}
		r := so.Return(id)
		changed, err := do(r)
		if err != nil || !changed {
			return err
		}
		if err := tx.SaveReturn(ctx, r); err != nil {
			return err
		}
		if err := tx.AuditReturn(ctx, so, r); err != nil {
			return err
		}
		return tx.PublishReturn(ctx, o, so, r)
	})
}

// List は、店舗の返品を新しい順に返す。
func (u Return) List(ctx context.Context, shopID string, status domain.ReturnStatus, before string, limit int32) ([]ShopReturn, error) {
	if err := authn.RequireSeller(ctx, shopID); err != nil {
		return nil, err
	}
	return u.Store.ListShopReturns(ctx, shopID, status, before, limit)
}

// CompleteReturn は、検品の結果を受けて返金の額を決め、payment に知らせる。
func CompleteReturn(ctx context.Context, tx Tx, id string, accepted map[string]int64, note string) error {
	o, so, err := lockReturn(ctx, tx, id)
	if err != nil {
		return err
	}
	r, err := so.CompleteReturn(id, accepted, note)
	if err != nil {
		return err
	}
	if err := tx.SaveReturn(ctx, r); err != nil {
		return err
	}
	return tx.PublishReturn(ctx, o, so, r)
}

// Refunded は、返金が済んだことを記録する。取消による返金では returnID は空。
func Refunded(ctx context.Context, tx Tx, sellerOrderID, returnID string, amount int64) error {
	if returnID != "" {
		_, so, err := lockReturn(ctx, tx, returnID)
		if err != nil {
			return err
		}
		r := so.Return(returnID)
		r.Status = domain.ReturnRefunded
		if err := tx.SaveReturn(ctx, r); err != nil {
			return err
		}
	}
	return tx.AddRefunded(ctx, sellerOrderID, amount)
}

func lockReturn(ctx context.Context, tx Tx, id string) (*domain.Order, *domain.SellerOrder, error) {
	sellerOrderID, err := tx.FindReturn(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	o, err := tx.LockOrderOf(ctx, sellerOrderID)
	if err != nil {
		return nil, nil, err
	}
	return o, o.SellerOrder(sellerOrderID), nil
}
