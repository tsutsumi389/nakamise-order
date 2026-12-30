package usecase

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

// ErrInvalidSearch は、探す条件の形が正しくないことを表す。
var ErrInvalidSearch = errors.New("日付は YYYY-MM-DD の形で入力してください")

// Search は、注文を探す条件。空のものでは絞らない。
type Search struct {
	Number       string
	Phone        string
	Buyer        string
	ShopID       string
	Status       domain.Status
	SellerStatus domain.SellerStatus
	From, To     string // 日本時間の日付。どちらの日も含む
}

// Inspect は、お客さまや店舗から相談を受けた運営が、注文を調べる。
type Inspect struct {
	Store Store
}

var notDigit = regexp.MustCompile(`[^0-9]`)

func requireSupport(ctx context.Context) error {
	return authn.RequireStaffRole(ctx, "support", "admin")
}

// Search は、条件に合う注文を新しい順に返す。
func (u Inspect) Search(ctx context.Context, s Search, before string, limit int32) ([]*domain.Order, error) {
	if err := requireSupport(ctx); err != nil {
		return nil, err
	}
	for _, d := range []string{s.From, s.To} {
		if _, err := time.Parse(time.DateOnly, d); d != "" && err != nil {
			return nil, ErrInvalidSearch
		}
	}
	s.Number = strings.ToUpper(strings.TrimSpace(s.Number))
	if s.Phone != "" {
		if s.Phone = notDigit.ReplaceAllString(s.Phone, ""); s.Phone == "" {
			return nil, nil // 数字のない電話番号に合う注文はない。条件なしとはしない
		}
	}
	return u.Store.SearchOrders(ctx, s, before, limit)
}

// Order は、注文の内容を返す。届け先を含むので、誰が見たかを残す。
func (u Inspect) Order(ctx context.Context, id string) (o *domain.Order, err error) {
	if err := requireSupport(ctx); err != nil {
		return nil, err
	}
	if o, err = u.Store.GetOrder(ctx, id); err != nil {
		return nil, err
	}
	return o, u.Store.InTx(ctx, func(tx Tx) error { return tx.AuditInspect(ctx, o) })
}
