package api

import (
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/traffic"
)

func (a *API) mrtgRoutes(operator, public chi.Router) {
	handle(operator, "GET", "/settings/mrtg-check", a.mrtgCheck)
	handle(public.With(a.ID.LoadKey), "GET", "/v4/statistics/overall-by-month", func(w http.ResponseWriter, r *http.Request) error { return a.mrtgMonths(w, r, platformUser(r)) })
	// Gives everybody what a visitor gets, whoever asks.
	handle(public, "GET", "/v4/public/statistics/overall-by-month", func(w http.ResponseWriter, r *http.Request) error { return a.mrtgMonths(w, r, nil) })
}

type mrtgMonth struct {
	Start   string        `json:"start"`
	StartTs int64         `json:"startTs"`
	End     string        `json:"end"` // the last second of it
	EndTs   int64         `json:"endTs"`
	Max     trafficNumber `json:"max"` // bits per second in five minutes, whichever direction had more
}

// mrtgMonths answers with the highest traffic of the exchange in this month and
// the five before, in UTC, oldest first as ever. A month without values has 0 there: readers do sums
// with it.
func (a *API) mrtgMonths(w http.ResponseWriter, r *http.Request, p *identity.Principal) error {
	target, err := a.trafficFind(r.Context(), p, traffic.Exchange, 1)
	if errors.Is(err, identity.ErrSignedOut) {
		err = errTrafficHidden // like the graph with the same values
	}
	if err != nil {
		return err
	}
	now, out := platformNow(), []mrtgMonth{}
	for ago := time.Month(5); ago >= 0; ago-- {
		start := time.Date(now.Year(), now.Month()-ago, 1, 0, 0, 0, 0, time.UTC)
		end := start.AddDate(0, 1, 0)
		days, err := a.Traffic.Read(r.Context(), target.subject, traffic.Bits, traffic.Window{From: start.Unix(), To: end.Unix(), Step: 86400})
		if err != nil {
			return err
		}
		m := mrtgMonth{Start: platformStamp(start), StartTs: start.Unix(), End: platformStamp(end.Add(-time.Second)), EndTs: end.Unix() - 1}
		for _, d := range days {
			for _, v := range []float64{d.MaxIn, d.MaxOut} {
				if !math.IsNaN(v) {
					m.Max = max(m.Max, trafficNumber(v))
				}
			}
		}
		out = append(out, m)
	}
	return httpx.JSON(w, 200, out)
}
