package api

import (
	"cmp"
	"context"
	"database/sql"
	"math"
	"net/http"
	"slices"
	"strings"

	"peerloom/internal/httpx"
	"peerloom/internal/ixf"
	"peerloom/internal/settings"
)

// FlowsSender is a switch that sends samples, by the address it uses.
type FlowsSender struct {
	Address  string        `json:"address"`
	SwitchID int64         `json:"switchId"` // 0 when no switch has the address
	Switch   string        `json:"switch"`
	Rate     int64         `json:"rate"` // frames that one sample stands for
	FirstAt  int64         `json:"firstAt"`
	LastAt   int64         `json:"lastAt"`
	Samples  int64         `json:"samples"` // in the last day
	Placed   trafficNumber `json:"placed"`  // share of the bytes that belong to two ports, null without any
	Silent   bool          `json:"silent"`
}

// FlowsStranger is a MAC address that no port has.
type FlowsStranger struct {
	MAC      string `json:"mac"`
	Vendor   string `json:"vendor"`
	Tag      int64  `json:"tag"`
	SwitchID int64  `json:"switchId"`
	Switch   string `json:"switch"` // or the address, where no switch has it
	Port     string `json:"port"`   // where it came in, empty for an address that was only sent to
	PortID   int64  `json:"portId"` // of the member behind it
	Member   string `json:"member"`
	MemberID int64  `json:"memberId"`
	LastAt   int64  `json:"lastAt"`
	Samples  int64  `json:"samples"`
	Bytes    int64  `json:"bytes"`
}

type FlowsReason struct {
	Reason  string        `json:"reason"`
	Samples int64         `json:"samples"`
	Bytes   int64         `json:"bytes"`
	Share   trafficNumber `json:"share"` // of all bytes
}

type FlowsCollector struct {
	Source   string `json:"source"`
	Username string `json:"username"`
	FirstAt  int64  `json:"firstAt"`
	LastAt   int64  `json:"lastAt"`
	Calls    int64  `json:"calls"`
	Lost     int64  `json:"lost"`
	LostAt   int64  `json:"lostAt"`
	Silent   bool   `json:"silent"`
}

// flowsSamples says how the collection of samples goes, so that an operator
// finds what is missing: a switch that sends nothing, an address that belongs
// to no switch, a MAC address that nobody entered.
func (a *API) flowsSamples(w http.ResponseWriter, r *http.Request) error {
	ctx, now := r.Context(), platformNow()
	st, err := a.Traffic.FlowState(ctx, now)
	if err != nil {
		return err
	}
	var set struct{ FlowMacs string }
	if err := settings.Read(ctx, a.DB, "traffic", &set); err != nil {
		return err
	}
	out := struct {
		Since      int64            `json:"since"`
		LastAt     int64            `json:"lastAt"`
		Stale      bool             `json:"stale"`
		Placed     trafficNumber    `json:"placed"` // share of the bytes of the last day, null without any
		Collectors []FlowsCollector `json:"collectors"`
		Senders    []FlowsSender    `json:"senders"`
		Missing    []TrafficScope   `json:"missing"` // switches with member ports that sent nothing for a day
		Reasons    []FlowsReason    `json:"reasons"`
		Strangers  []FlowsStranger  `json:"strangers"`
		More       int              `json:"more"` // strangers that are not listed
		MACs       string           `json:"macs"` // which addresses are used, see traffic.flowMacs
		Address    string           `json:"address"`
		Now        int64            `json:"now"`
	}{Since: st.Since, LastAt: st.Last, Placed: trafficNumber(math.NaN()), Collectors: []FlowsCollector{}, Senders: []FlowsSender{}, Reasons: []FlowsReason{}, Strangers: []FlowsStranger{}, MACs: set.FlowMacs,
		Address: strings.TrimSuffix(a.BaseURL, "/") + "/admin/api/v4/sflow/traffic", Now: now.Unix()}
	quiet := now.Unix() - trafficStale
	out.Stale = st.Last > 0 && st.Last < quiet
	for _, c := range st.Sources {
		out.Collectors = append(out.Collectors, FlowsCollector{c.Source, c.Username, c.FirstAt, c.LastAt, c.Calls, c.Lost, c.LostAt, c.LastAt < quiet})
	}

	names := map[int64]string{}
	rs, err := a.DB.QueryContext(ctx, `SELECT id, name FROM switches`)
	if _, err = collect(rs, err, func(rs *sql.Rows, v *TrafficScope) error {
		err := rs.Scan(&v.ID, &v.Name)
		names[v.ID] = v.Name
		return err
	}); err != nil {
		return err
	}
	recent := map[int64]bool{}
	for _, s := range st.Senders {
		x := FlowsSender{Address: s.Address, SwitchID: s.Switch, Switch: names[s.Switch], Rate: s.Rate, FirstAt: s.FirstAt, LastAt: s.LastAt, Samples: s.Samples, Placed: trafficNumber(math.NaN()), Silent: s.LastAt < quiet}
		if s.Bytes > 0 {
			x.Placed = trafficNumber(float64(s.Placed) / float64(s.Bytes))
		}
		recent[s.Switch] = recent[s.Switch] || s.LastAt > now.Unix()-86400
		out.Senders = append(out.Senders, x)
	}
	slices.SortStableFunc(out.Senders, func(x, y FlowsSender) int {
		return cmp.Or(cmp.Compare(strings.ToLower(cmp.Or(x.Switch, "~")), strings.ToLower(cmp.Or(y.Switch, "~"))), strings.Compare(x.Address, y.Address))
	})
	rs, err = a.DB.QueryContext(ctx, `SELECT s.id, s.name, '' FROM switches s WHERE s.active = 1 AND EXISTS (SELECT 1 FROM switch_ports sp JOIN port_links l ON l.switch_port_id = sp.id JOIN port_vlans pv ON pv.port_id = l.port_id WHERE sp.switch_id = s.id AND l.state IN ('connected', 'quarantine')) ORDER BY s.name COLLATE NOCASE`)
	if out.Missing, err = collect(rs, err, func(rs *sql.Rows, v *TrafficScope) error { return rs.Scan(&v.ID, &v.Name, &v.Detail) }); err != nil {
		return err
	}
	out.Missing = slices.DeleteFunc(out.Missing, func(v TrafficScope) bool { return st.Since == 0 || recent[v.ID] })

	var bytes int64
	for _, c := range st.Reasons {
		bytes += c.Bytes
	}
	for reason, c := range st.Reasons {
		x := FlowsReason{Reason: reason, Samples: c.Samples, Bytes: c.Bytes}
		if bytes > 0 {
			x.Share = trafficNumber(float64(c.Bytes) / float64(bytes))
		}
		if reason == "" {
			out.Placed = x.Share
			continue
		}
		out.Reasons = append(out.Reasons, x)
	}
	if bytes > 0 && math.IsNaN(float64(out.Placed)) {
		out.Placed = 0
	}
	slices.SortFunc(out.Reasons, func(x, y FlowsReason) int {
		return cmp.Or(-cmp.Compare(x.Bytes, y.Bytes), strings.Compare(x.Reason, y.Reason))
	})

	// Addresses that somebody has entered since are no strangers any more.
	places, err := a.flowsPlaces(ctx, now)
	if err != nil {
		return err
	}
	for _, s := range st.Strangers {
		at := places.agents[s.Agent]
		if at[1] == 0 {
			at[1] = places.only
		}
		if slices.ContainsFunc(places.vlans[at[1]], func(v flowsVlan) bool { return (v.tag == s.Tag || s.Tag == 0) && places.macs[v.id][s.MAC] != 0 }) {
			continue
		}
		if len(out.Strangers) == 50 {
			out.More++
			continue
		}
		x := FlowsStranger{MAC: ixf.Colons(s.MAC), Tag: s.Tag, SwitchID: at[0], Switch: cmp.Or(names[at[0]], s.Agent), LastAt: s.LastAt, Samples: s.Samples, Bytes: s.Bytes}
		if err := a.DB.QueryRowContext(ctx, `SELECT coalesce((SELECT organisation FROM oui WHERE prefix = ?), '')`, s.MAC[:6]).Scan(&x.Vendor); err != nil {
			return err
		}
		if at[0] != 0 && s.Port != 0 {
			err := a.DB.QueryRowContext(ctx, `SELECT coalesce(max(sp.name), ''), coalesce(max(p.id), 0), coalesce(max(m.display_name), ''), coalesce(max(m.id), 0) FROM switch_ports sp LEFT JOIN port_links l ON l.switch_port_id = sp.id LEFT JOIN ports p ON p.id = l.port_id LEFT JOIN members m ON m.id = p.member_id
				WHERE sp.switch_id = ?1 AND (sp.if_index = ?2 OR sp.lag_if_index = ?2)`, at[0], s.Port).Scan(&x.Port, &x.PortID, &x.Member, &x.MemberID)
			if err != nil {
				return err
			}
		}
		out.Strangers = append(out.Strangers, x)
	}
	return httpx.JSON(w, 200, out)
}

// flowsHave says whether there is anything to show about traffic between
// members. A damaged file is reported elsewhere and hides nothing else.
func (a *API) flowsHave(ctx context.Context) bool {
	if a.Traffic == nil {
		return false
	}
	_, last, err := a.Traffic.FlowSpan(ctx, true)
	return err == nil && last > 0
}
