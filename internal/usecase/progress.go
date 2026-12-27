package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/tsutsumi389/nakamise-order/internal/domain"
)

const (
	// lease は、1つの注文を他の処理に渡さない長さ。runTimeout より長くする。
	lease      = time.Minute
	runTimeout = 40 * time.Second

	dueInterval = time.Second
	waitForUser = 15 * time.Second
	maxBackoff  = 5 * time.Minute

	// giveUpAfter は、支払いの期限の後、売上の確定をやり直し続ける長さ。
	giveUpAfter = time.Hour
)

// Progress は、支払い待ちの注文を先に進める。
//
// 引当、与信、引当の確定、売上の確定の順に行う。クーポンとポイントは、引当と同じときに押さえて確定する。どこで止まっても、保存した状態から続きを行える。
// 他のサービスへの依頼は、どれも同じ鍵で何度送っても1回だけ行われる。
type Progress struct {
	Store    Store
	Services Services
	Log      *slog.Logger
}

// Do は注文を進め、最新の状態を返す。他の処理が進めている間は、いまの状態をそのまま返す。
// 他のサービスにつながらないときもエラーにせず、支払い待ちのまま返す。後で Run が続ける。
func (u Progress) Do(ctx context.Context, id string) (*domain.Order, error) {
	// お客さまが画面を閉じても、途中で止めない。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runTimeout)
	defer cancel()
	now := time.Now()
	o, found, err := u.Store.Claim(ctx, id, now, now.Add(lease))
	if err != nil {
		return nil, err
	}
	if !found {
		return u.Store.GetOrder(ctx, id)
	}
	wait := waitForUser
	if err := u.advance(ctx, o); err != nil {
		o.Attempts++
		wait = min(5*time.Second<<min(o.Attempts, 10), maxBackoff)
		u.Log.WarnContext(ctx, "注文を進められませんでした。後でやり直します", "order_id", id, "attempts", o.Attempts, "error", err)
	}
	if o.Status == domain.AwaitingPayment {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := u.Store.Unclaim(sctx, id, o.Attempts, time.Now().Add(wait)); err != nil {
			return nil, err
		}
	}
	return o, nil
}

func (u Progress) advance(ctx context.Context, o *domain.Order) error {
	now := time.Now()
	expired, first := o.Expired(now), o.PaymentID == ""
	if o.ReservationID == "" {
		if expired { // 引当の前なので、支払いも始めていない
			return u.fail(ctx, o, domain.FailedExpired)
		}
		ok, err := u.reserve(ctx, o)
		if err != nil {
			return err
		}
		if !ok {
			return u.fail(ctx, o, domain.FailedOutOfStock)
		}
	}
	if first {
		if err := u.holdDiscount(ctx, o); errors.Is(err, ErrDiscountUnavailable) {
			return u.fail(ctx, o, domain.FailedDiscount)
		} else if err != nil {
			return err
		}
	}
	p, err := u.payment(ctx, o)
	if err != nil {
		return err
	}
	switch waiting := p.Status == PaymentUnknown || p.Status == PaymentRequiresAction; {
	case waiting && !expired:
		return nil
	case waiting,
		// お客さまが結果を知らないまま期限が過ぎた。いまから請求しない。
		p.Status == PaymentAuthorized && expired && first,
		// 売上を確定できないまま長くたった。あきらめて与信を戻す。
		p.Status == PaymentAuthorized && now.After(o.ExpiresAt.Add(giveUpAfter)):
		// 取り消す直前に売上が確定していれば、その結果に従う。
		if p, err = u.Services.CancelPayment(ctx, o.PaymentID); err != nil {
			return err
		}
		if p.Status == PaymentAuthorized {
			return errors.New("与信を取り消せませんでした")
		}
	}
	switch p.Status {
	case PaymentAuthorized:
		return u.settle(ctx, o)
	case PaymentCaptured:
		return u.confirm(ctx, o)
	case PaymentFailed:
		return u.fail(ctx, o, p.Reason)
	case PaymentCanceled:
		return u.fail(ctx, o, domain.FailedExpired)
	}
	return nil
}

// reserve は在庫を引き当てる。引き当て直すたびに鍵を変える。
func (u Progress) reserve(ctx context.Context, o *domain.Order) (bool, error) {
	id, ok, err := u.Services.Reserve(ctx, o, fmt.Sprintf("%s/%d", o.ID, o.ReservationRound+1))
	if err != nil || !ok {
		return false, err
	}
	o.ReservationID, o.ReservationRound = id, o.ReservationRound+1
	return true, u.Store.SaveProgress(ctx, o)
}

// holdDiscount は、使うクーポンとポイントを押さえる。使わなければ何もしない。
func (u Progress) holdDiscount(ctx context.Context, o *domain.Order) error {
	r, ok := o.DiscountRequest()
	if !ok {
		return nil
	}
	d, err := u.Services.HoldDiscount(ctx, o.ID, r)
	if err == nil && !o.SameDiscount(d) { // 確認した後に内容が変わった
		return ErrDiscountUnavailable
	}
	return err
}

func (u Progress) payment(ctx context.Context, o *domain.Order) (Payment, error) {
	first := o.PaymentID == ""
	var p Payment
	var err error
	if first {
		p, err = u.Services.Authorize(ctx, o)
	} else {
		p, err = u.Services.SyncPayment(ctx, o.PaymentID)
	}
	if err != nil {
		return p, err
	}
	if first || o.ActionURL != p.ActionURL {
		o.PaymentID, o.ActionURL = p.ID, p.ActionURL
		if err := u.Store.SaveProgress(ctx, o); err != nil {
			return p, err
		}
	}
	return p, nil
}

// settle は、与信が通った注文の在庫を確保し直し、売上を確定する。
func (u Progress) settle(ctx context.Context, o *domain.Order) error {
	err := u.Services.ConfirmReservation(ctx, o.ReservationID)
	if errors.Is(err, ErrReservationEnded) {
		// 認証に時間がかかり、引当が切れていた。もう一度引き当てる。
		ok, rerr := u.reserve(ctx, o)
		if rerr != nil {
			return rerr
		}
		if !ok {
			return u.cancelAndFail(ctx, o, domain.FailedOutOfStock)
		}
		err = u.Services.ConfirmReservation(ctx, o.ReservationID)
	}
	if err != nil {
		return err
	}
	if _, ok := o.DiscountRequest(); ok {
		if err := u.Services.ConfirmDiscount(ctx, o.ID); errors.Is(err, ErrDiscountUnavailable) {
			return u.cancelAndFail(ctx, o, domain.FailedDiscount)
		} else if err != nil {
			return err
		}
	}
	p, err := u.Services.CapturePayment(ctx, o.PaymentID)
	if err != nil {
		return err
	}
	switch p.Status {
	case PaymentCaptured:
		return u.confirm(ctx, o)
	case PaymentFailed:
		return u.fail(ctx, o, p.Reason)
	case PaymentCanceled:
		return u.fail(ctx, o, domain.FailedExpired)
	}
	return fmt.Errorf("売上を確定できませんでした: 状態 %d", p.Status)
}

// cancelAndFail は、売上を確定する前の与信を取り消してから、注文を不成立にする。
func (u Progress) cancelAndFail(ctx context.Context, o *domain.Order, r domain.FailureReason) error {
	p, err := u.Services.CancelPayment(ctx, o.PaymentID)
	if err != nil {
		return err
	}
	if p.Status != PaymentCanceled && p.Status != PaymentFailed {
		return fmt.Errorf("与信を取り消せませんでした: 状態 %d", p.Status)
	}
	return u.fail(ctx, o, r)
}

func (u Progress) confirm(ctx context.Context, o *domain.Order) error {
	return u.finish(ctx, o, func(o *domain.Order) { o.Confirm() }, func(tx Tx, o *domain.Order) error {
		if err := tx.RemoveFromCart(ctx, o); err != nil {
			return err
		}
		return tx.PublishConfirmed(ctx, o)
	})
}

// fail は、引当と、クーポンとポイントを戻してから注文を不成立にする。
func (u Progress) fail(ctx context.Context, o *domain.Order, r domain.FailureReason) error {
	if o.ReservationID != "" {
		if err := u.Services.ReleaseReservation(ctx, o.ReservationID); err != nil {
			return err
		}
	}
	if _, ok := o.DiscountRequest(); ok {
		if err := u.Services.ReleaseDiscount(ctx, o.ID); err != nil {
			return err
		}
	}
	return u.finish(ctx, o, func(o *domain.Order) { o.Fail(r) }, func(Tx, *domain.Order) error { return nil })
}

func (u Progress) finish(ctx context.Context, o *domain.Order, change func(*domain.Order), then func(Tx, *domain.Order) error) error {
	return u.Store.InTx(ctx, func(tx Tx) error {
		cur, err := tx.LockOrder(ctx, o.ID)
		if err != nil {
			return err
		}
		if cur.Status == domain.AwaitingPayment {
			change(cur)
			if err := tx.SaveOrder(ctx, cur); err != nil {
				return err
			}
			if err := then(tx, cur); err != nil {
				return err
			}
		}
		*o = *cur
		return nil
	})
}

// Run は、止まった注文や、画面を閉じたお客さまの注文を進め続ける。複数台で動かしてもよい。
func (u Progress) Run(ctx context.Context) error {
	for {
		id, found, err := u.Store.NextDue(ctx, time.Now())
		if err == nil && found {
			_, err = u.Do(ctx, id)
		}
		if err != nil && ctx.Err() == nil {
			u.Log.ErrorContext(ctx, "支払い待ちの注文を確かめられませんでした", "error", err)
		}
		if err == nil && found && ctx.Err() == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(dueInterval):
		}
	}
}
