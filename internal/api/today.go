package api

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/settings"
)

// today is the exchange's calendar day; see settings.Day. Queries write
// settings.Today instead.
func (a *API) today(ctx context.Context, q settings.Queryer) (string, error) {
	return settings.Day(ctx, q, a.peopleNow())
}

func (a *API) todayRoutes(viewer chi.Router) {
	// Forms offer this day and none later, because the browser may stand in
	// another time zone than the exchange.
	handle(viewer, "GET", "/today", func(w http.ResponseWriter, r *http.Request) error {
		day, err := a.today(r.Context(), a.DB)
		if err != nil {
			return err
		}
		zone, err := settings.Zone(r.Context(), a.DB)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, map[string]string{"date": day, "timeZone": zone.String()})
	})
}
