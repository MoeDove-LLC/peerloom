package api

import (
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"time"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/latency"
	"peerloom/internal/traffic"
)

// latencyTargets tells the measuring machine whom to ask, and what time it is
// here: periods are counted by the clock of the server.
func (a *API) latencyTargets(w http.ResponseWriter, r *http.Request) error {
	list, err := a.latencyAddresses(r.Context(), latencySettings{}, `ORDER BY vlan_id, family, sort_key`)
	if err != nil {
		return err
	}
	out := latency.Targets{Targets: []latency.Target{}}
	for _, x := range list {
		if x.Why == "" {
			out.Targets = append(out.Targets, latency.Target{ID: x.ID, Family: x.Family, Address: x.Address, Name: x.Member, VLAN: x.VLAN})
		}
	}
	out.Now = platformNow().Unix()
	return httpx.JSON(w, 200, out)
}

const (
	latencyLate  = 48 * time.Hour  // the machine keeps a day of reports while the server is away
	latencyEarly = 2 * time.Minute // a report comes a little before its period ends
)

// Why a result is not stored. The words are part of the answer to the machine.
const (
	latencyInvalid = "invalid"
	latencyTime    = "time"
	latencyUnknown = "unknown_address"
	latencyFormer  = "former_holder"
	latencyNone    = "not_measured_here" // pings were switched off, or the port, since the list was read
)

// latencyReport stores one period of one machine. A result that cannot be used
// is counted and left out; it never stops the others.
func (a *API) latencyReport(w http.ResponseWriter, r *http.Request) error {
	var in latency.Report
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, step := check{}, traffic.Steps[0].Seconds
	c.line("host", &in.Host, false, 255)
	if in.Time <= 0 || in.Time%step != 0 {
		c["time"] = "time"
	}
	if in.Elsewhere < 0 {
		c["elsewhere"] = "range"
	}
	if err := c.err(); err != nil {
		return err
	}
	ctx, now := r.Context(), platformNow()
	type key struct {
		id     int64
		family int
	}
	type place struct {
		key
		address, why, mark, since string
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT id, family, address, why, mark, coalesce(since, '') FROM (`+latencyPlaces+`)`)
	all, err := collect(rs, err, func(rs *sql.Rows, x *place) error {
		return rs.Scan(&x.id, &x.family, &x.address, &x.why, &x.mark, &x.since)
	})
	if err != nil {
		return err
	}
	known := map[key]place{}
	for _, x := range all {
		known[x.key] = x
	}
	begun := platformStamp(time.Unix(in.Time-step, 0))
	usable, reasons, answered := map[traffic.Address]traffic.Answers{}, map[string]int64{}, int64(0)
	for _, m := range in.Results {
		x, ok := known[key{m.ID, m.Family}]
		v, good := latencyRead(m)
		reason := ""
		switch {
		case !good:
			reason = latencyInvalid
		case in.Time < now.Add(-latencyLate).Unix() || in.Time > now.Add(latencyEarly).Unix():
			reason = latencyTime
		case !ok || x.address != m.Address:
			reason = latencyUnknown
		case x.since > begun && x.since <= platformStamp(now):
			reason = latencyFormer // the answers may be those of whoever had the address before
		case x.why != "":
			reason = latencyNone
		}
		if reason != "" {
			reasons[reason]++
			continue
		}
		if v.Received > 0 {
			answered++
		}
		usable[traffic.Address{PortVLAN: m.ID, Family: m.Family, Mark: x.mark}] = v
	}
	ignored := int64(len(in.Results) - len(usable))
	if err := a.Traffic.AddLatency(ctx, in.Time, traffic.Probe{Source: a.ID.ClientIP(r), Host: in.Host, Username: identity.From(ctx).Username, LastAt: now.Unix(),
		Targets: int64(len(usable)), Answered: answered, Elsewhere: in.Elsewhere, Ignored: ignored}, usable); err != nil {
		return fmt.Errorf("store latency: %w", err)
	}
	return httpx.JSON(w, 200, map[string]any{"accepted": len(usable), "ignored": ignored, "reasons": reasons})
}

// latencyRead checks one result and turns milliseconds into microseconds.
func latencyRead(m latency.Measured) (v traffic.Answers, ok bool) {
	nan := math.NaN()
	v = traffic.Answers{Sent: m.Sent, Received: m.Received, Low: nan, Median: nan, High: nan}
	if m.Sent < 1 || m.Sent > 10_000 || m.Received < 0 || m.Received > m.Sent {
		return v, false
	}
	if m.Received == 0 {
		return v, true
	}
	if m.Lowest == nil || m.Median == nil || m.Highest == nil || !(*m.Lowest >= 0 && *m.Lowest <= *m.Median && *m.Median <= *m.Highest && *m.Highest <= 600_000) {
		return v, false
	}
	v.Low, v.Median, v.High = *m.Lowest*1e3, *m.Median*1e3, *m.Highest*1e3
	return v, true
}
