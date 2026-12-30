// server は order を起動する。
package main

import (
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1/orderv1connect"
	"github.com/tsutsumi389/nakamise-service-kit/app"
	"github.com/tsutsumi389/nakamise-service-kit/client"
	"github.com/tsutsumi389/nakamise-service-kit/config"
	kitevent "github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-order/db"
	"github.com/tsutsumi389/nakamise-order/internal/adapter/event"
	"github.com/tsutsumi389/nakamise-order/internal/adapter/postgres"
	"github.com/tsutsumi389/nakamise-order/internal/adapter/rpc"
	"github.com/tsutsumi389/nakamise-order/internal/adapter/services"
	"github.com/tsutsumi389/nakamise-order/internal/usecase"
)

func main() {
	app.Main("order", db.Migrations(), func(a *app.App) error {
		env := map[string]string{}
		for _, key := range []string{"API_URL", "SERVICE_TOKEN_URL", "RETURN_ORIGINS"} {
			v, err := config.Require(key)
			if err != nil {
				return err
			}
			env[key] = v
		}
		opts, err := client.Options(env["SERVICE_TOKEN_URL"])
		if err != nil {
			return err
		}
		return setup(a, services.New(client.NewHTTPClient(), env["API_URL"], opts), strings.Split(env["RETURN_ORIGINS"], ","))
	})
}

// setup はAPI、イベントの処理、定期処理を組み立てる。
func setup(a *app.App, others usecase.Services, returnOrigins []string) error {
	store := postgres.NewStore(a.DB, kitevent.NewOutbox(a.Name))
	cart := usecase.Cart{Store: store, Services: others, Log: a.Log}
	progress := usecase.Progress{Store: store, Services: others, Log: a.Log}
	h := &rpc.Handler{
		Cart:    cart,
		Place:   usecase.Place{Store: store, Cart: cart, Progress: progress, ReturnOrigins: returnOrigins},
		Read:    usecase.Read{Store: store, Progress: progress},
		Cancel:  usecase.Cancel{Store: store, Services: others},
		Return:  usecase.Return{Store: store},
		Inspect: usecase.Inspect{Store: store},
	}
	a.Server.Handle(func(opts ...connect.HandlerOption) (string, http.Handler) {
		return orderv1connect.NewOrderServiceHandler(h, opts...)
	})
	sub := kitevent.NewSubscriber(a.Name, a.DB, a.JS, a.Log)
	event.Subscribe(sub, store)
	a.Go(sub.Run)
	a.Go(progress.Run)
	return nil
}
