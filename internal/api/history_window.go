package api

import (
	"context"
	"time"

	"peerloom/internal/traffic"
)

// historyWindow takes longer periods where a series goes back to the older system,
// which kept its short ones for days and not for weeks. free is a range that the
// reader chose: it is widened to full periods, as trafficWhole does.
func (a *API) historyWindow(ctx context.Context, t *trafficTarget, w traffic.Window, free bool, now time.Time) (traffic.Window, error) {
	to := w
	for _, s := range historyParts(t) {
		var err error
		if to, err = a.Traffic.Coarser(ctx, s, to); err != nil {
			return w, err
		}
	}
	if !free || to.Step == w.Step {
		return to, nil
	}
	to.From -= to.From % to.Step
	to.To = min(to.To+(to.Step-to.To%to.Step)%to.Step, now.Unix())
	return to, nil
}

// TrafficHistory is what came over from the older system.
type TrafficHistory struct {
	Expected bool  `json:"expected"` // the records came from there, so there may be files
	Series   int   `json:"series"`
	Since    int64 `json:"since"` // begin of the oldest value
}

func (a *API) historyState(ctx context.Context) (h TrafficHistory, err error) {
	if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM settings WHERE key = 'legacy.numbers')`).Scan(&h.Expected); err != nil {
		return h, err
	}
	h.Series, h.Since, err = a.Traffic.PastSeries(ctx)
	return h, err
}
