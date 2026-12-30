// Package usecase は、APIから呼ばれる操作と定期処理を1ファイルに1つずつ持つ。
package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

// ErrReservationEnded は、引当が期限切れなどで終わっていたことを表す。
var ErrReservationEnded = errors.New("引当が終わっています")

// ErrDiscountUnavailable は、クーポンかポイントを使えなくなったことを表す。
var ErrDiscountUnavailable = errors.New("クーポンかポイントを使えません")

// Services は、注文のために呼ぶ他のサービス。実装は adapter/services にある。
type Services interface {
	// Offers は、いまの商品の情報を返す。登録のないSKUは結果に含めない。
	Offers(ctx context.Context, skuIDs []string) (map[string]domain.Offer, error)
	Shops(ctx context.Context, shopIDs []string) (map[string]domain.Shop, error)
	Availability(ctx context.Context, skuIDs []string) (map[string]int64, error)

	// Reserve は、全店舗分の在庫をまとめて引き当てる。1つでも足りなければ ok は false。
	Reserve(ctx context.Context, o *domain.Order, key string) (reservationID string, ok bool, err error)
	// ConfirmReservation は、引当の期限をなくす。終わっていれば ErrReservationEnded を返す。
	ConfirmReservation(ctx context.Context, id string) error
	ReleaseReservation(ctx context.Context, id string) error

	// Quote は値引きを計算する。
	Quote(ctx context.Context, r domain.DiscountRequest) (domain.Discount, error)
	// HoldDiscount は、クーポンとポイントを押さえる。使えなければ ErrDiscountUnavailable を返す。
	HoldDiscount(ctx context.Context, orderID string, r domain.DiscountRequest) (domain.Discount, error)
	// ConfirmDiscount は、押さえた期限をなくす。終わっていれば ErrDiscountUnavailable を返す。
	ConfirmDiscount(ctx context.Context, orderID string) error
	ReleaseDiscount(ctx context.Context, orderID string) error

	Authorize(ctx context.Context, o *domain.Order) (Payment, error)
	SyncPayment(ctx context.Context, id string) (Payment, error)
	CapturePayment(ctx context.Context, id string) (Payment, error)
	CancelPayment(ctx context.Context, id string) (Payment, error)

	// StopShipment は、店舗別注文の発送を止める。止められなければ domain.ErrPreparing か domain.ErrShipped を返す。
	StopShipment(ctx context.Context, orderID, shopID string, c CancelInput) error
}

// PaymentStatus は payment が返す決済の状態。
type PaymentStatus int

const (
	PaymentUnknown PaymentStatus = iota // 結果がまだ分からない
	PaymentRequiresAction
	PaymentAuthorized
	PaymentCaptured
	PaymentCanceled
	PaymentFailed
)

// Payment は決済の状態。
type Payment struct {
	ID        string
	Status    PaymentStatus
	ActionURL string
	Reason    domain.FailureReason // 失敗したときだけ入る
}

// Store はカートと注文の保存先。実装は adapter/postgres にある。
type Store interface {
	InTx(ctx context.Context, fn func(Tx) error) error

	ListCart(ctx context.Context, buyer string) ([]domain.Item, error)
	// SetCart は数量を決める。0 なら外す。種類が上限を超えるときは domain.ErrCartFull を返す。
	SetCart(ctx context.Context, buyer string, it domain.Item) error

	// InsertOrder は、同じ鍵の注文がすでにあれば、保存せずにそれを返す。
	// 1人が試せる数を超えるときは、保存せずに domain.CheckAttempts のエラーを返す。
	InsertOrder(ctx context.Context, o *domain.Order, firstCheck time.Time) (existing *domain.Order, err error)
	FindOrder(ctx context.Context, buyer, key string) (o *domain.Order, found bool, err error)
	// GetOrder は、なければ domain.ErrOrderNotFound を返す。
	GetOrder(ctx context.Context, id string) (*domain.Order, error)
	// GetOrderOf は、店舗別注文を含む注文を返す。
	GetOrderOf(ctx context.Context, sellerOrderID string) (*domain.Order, error)
	ListOrders(ctx context.Context, buyer, before string, limit int32) ([]*domain.Order, error)
	// SearchOrders は、条件に合う注文を新しい順に返す。成立しなかった注文も含める。
	SearchOrders(ctx context.Context, s Search, before string, limit int32) ([]*domain.Order, error)
	// GetShopOrder と ListShopOrders は、成立したことのある店舗別注文だけを、その店舗の分に絞って返す。
	GetShopOrder(ctx context.Context, shopID, sellerOrderID string) (*domain.Order, error)
	ListShopOrders(ctx context.Context, shopID string, status domain.SellerStatus, before string, limit int32) ([]*domain.Order, error)
	// ListShopReturns は、その店舗の返品を、それを含む店舗別注文と一緒に返す。
	ListShopReturns(ctx context.Context, shopID string, status domain.ReturnStatus, before string, limit int32) ([]ShopReturn, error)

	// Claim は、支払い待ちの注文を until まで他の処理に渡さずに取る。取れなければ found は false。
	Claim(ctx context.Context, id string, now, until time.Time) (o *domain.Order, found bool, err error)
	// Unclaim は注文を手放し、次に確かめる時刻を決める。
	Unclaim(ctx context.Context, id string, attempts int, next time.Time) error
	// NextDue は、確かめる時刻が来た支払い待ちの注文を1件返す。
	NextDue(ctx context.Context, now time.Time) (id string, found bool, err error)
	// SaveProgress は、支払いの途中の状態を保存する。
	SaveProgress(ctx context.Context, o *domain.Order) error
}

// Tx はトランザクションの中でできること。
type Tx interface {
	LockOrder(ctx context.Context, id string) (*domain.Order, error)
	// LockOrderOf は、店舗別注文を含む注文を占有して返す。
	LockOrderOf(ctx context.Context, sellerOrderID string) (*domain.Order, error)
	SaveOrder(ctx context.Context, o *domain.Order) error
	// RemoveFromCart は、注文した商品をカートから外す。
	RemoveFromCart(ctx context.Context, o *domain.Order) error
	PublishConfirmed(ctx context.Context, o *domain.Order) error
	PublishCanceled(ctx context.Context, o *domain.Order, so *domain.SellerOrder) error
	// AuditCancel は、店舗か運営が注文を取り消したことを記録する。
	AuditCancel(ctx context.Context, so *domain.SellerOrder, requestedBy string) error
	// AuditInspect は、運営が注文の内容を見たことを記録する。
	AuditInspect(ctx context.Context, o *domain.Order) error
	// AddRefunded は、返金が済んだ額を店舗別注文に加える。
	AddRefunded(ctx context.Context, sellerOrderID string, amount int64) error

	// FindReturn は、返品のある店舗別注文のIDを返す。なければ domain.ErrReturnNotFound を返す。
	FindReturn(ctx context.Context, id string) (sellerOrderID string, err error)
	InsertReturn(ctx context.Context, so *domain.SellerOrder, r *domain.Return) error
	SaveReturn(ctx context.Context, r *domain.Return) error
	// PublishReturn は、返品がいまの状態になったことを知らせる。
	PublishReturn(ctx context.Context, o *domain.Order, so *domain.SellerOrder, r *domain.Return) error
	// AuditReturn は、店舗の返事を記録する。
	AuditReturn(ctx context.Context, so *domain.SellerOrder, r *domain.Return) error
}

// ShopReturn は、返品と、それを含む店舗別注文だけを持つ注文。
type ShopReturn struct {
	Order  *domain.Order
	Return *domain.Return
}
