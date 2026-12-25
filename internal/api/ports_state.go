package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"peerloom/internal/birdseye"
	"peerloom/internal/httpx"
	"peerloom/internal/settings"
)

// PortEffect is one consequence of a state change, worked out from the same
// conditions that the generators use.
type PortEffect struct {
	Kind    string `json:"kind"`    // switch, server, collector, quarantine, as112, ixf, graphs
	Subject string `json:"subject"` // the router or VLAN concerned
	Family  int    `json:"family,omitempty"`
	Before  bool   `json:"before"`
	After   bool   `json:"after"`
	// Elsewhere: the router does not take its configuration from here, so
	// somebody has to do it there.
	Elsewhere bool `json:"elsewhere,omitempty"`
}

func portsLinkStates(links []PortLink) []string {
	out := make([]string, len(links))
	for i, l := range links {
		out[i] = l.State
	}
	return out
}

// portsEffects compares what is running with the links in the states before
// and after. nil stands for a port that does not exist.
func portsEffects(ctx context.Context, q portsQuerier, p *Port, before, after []string) ([]PortEffect, error) {
	has := func(states []string, want ...string) bool {
		return slices.ContainsFunc(states, func(s string) bool { return slices.Contains(want, s) })
	}
	effect := func(kind, subject string, family int, want ...string) PortEffect {
		return PortEffect{Kind: kind, Subject: subject, Family: family, Before: has(before, want...), After: has(after, want...)}
	}
	// A switch gets the interface enabled for either state.
	out := []PortEffect{effect("switch", "", 0, portsConnected, portsQuarantine)}
	if p.CoreBundle != nil {
		return out, nil
	}
	// Keep these conditions equal to the session query in routerconf.Load.
	rs, err := q.QueryContext(ctx, `SELECT DISTINCT r.name, r.kind, r.quarantine, r.family, `+routingElsewhere+` FROM port_vlans pv JOIN routers r ON r.vlan_id = pv.vlan_id JOIN members m ON m.id = ?2
		WHERE pv.port_id = ?1 AND CASE r.family WHEN 4 THEN pv.ipv4_enabled AND pv.ipv4_id IS NOT NULL ELSE pv.ipv6_enabled AND pv.ipv6_id IS NOT NULL END AND m.asn IS NOT NULL AND m.asn <> r.asn AND m.kind <> 'associate' AND m.status <> 'suspended'
			AND (m.joined_on IS NULL OR m.joined_on <= `+settings.Today+`) AND (m.left_on IS NULL OR m.left_on >= `+settings.Today+`)
			AND ((r.kind = 'server' AND pv.rs_client = 1) OR (r.kind = 'as112' AND pv.as112_client = 1) OR r.kind = 'collector') ORDER BY r.quarantine, r.kind DESC, r.name`, p.ID, p.MemberID)
	type router struct {
		name, kind string
		quarantine bool
		family     int
		elsewhere  bool
	}
	routers, err := collect(rs, err, func(rs *sql.Rows, r *router) error {
		return rs.Scan(&r.name, &r.kind, &r.quarantine, &r.family, &r.elsewhere)
	})
	if err != nil {
		return nil, err
	}
	for _, r := range routers {
		if r.quarantine {
			out = append(out, effect("quarantine", r.name, r.family, portsQuarantine))
		} else {
			out = append(out, effect(r.kind, r.name, r.family, portsConnected))
		}
		out[len(out)-1].Elsewhere = r.elsewhere
	}
	rs, err = q.QueryContext(ctx, `SELECT DISTINCT v.name FROM port_vlans pv JOIN vlans v ON v.id = pv.vlan_id WHERE pv.port_id = ? AND v.export_ixf = 1 ORDER BY v.name`, p.ID)
	exported, err := collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) })
	if err != nil {
		return nil, err
	}
	for _, name := range exported {
		out = append(out, effect("ixf", name, 0, portsConnected))
	}
	return append(out, effect("graphs", "", 0, portsConnected, portsQuarantine)), nil
}

// PortCheck is one line of the checklist for leaving quarantine.
type PortCheck struct {
	Key    string            `json:"key"`
	Result string            `json:"result"` // pass, fail, unknown or confirmed
	Blocks bool              `json:"blocks"`
	Manual bool              `json:"manual"` // a person may confirm it
	Detail map[string]string `json:"detail,omitempty"`
}

const portsFresh = 15 * time.Minute

// portsReadiness looks at a port in quarantine. What cannot be seen is
// reported as unknown, never as passed.
func portsReadiness(ctx context.Context, q portsQuerier, p *Port, links []PortLink) ([]PortCheck, error) {
	out := []PortCheck{}
	add := func(key, result string, detail ...string) *PortCheck {
		c := PortCheck{Key: key, Result: result}
		for i := 0; i+1 < len(detail); i += 2 {
			if detail[i+1] != "" {
				if c.Detail == nil {
					c.Detail = map[string]string{}
				}
				c.Detail[detail[i]] = detail[i+1]
			}
		}
		out = append(out, c)
		return &out[len(out)-1]
	}

	missing := []string{}
	for _, v := range p.VLANs {
		if !v.Private && !v.IPv4.Enabled && !v.IPv6.Enabled {
			missing = append(missing, v.VLAN)
		}
	}
	result := "pass"
	if len(p.VLANs) == 0 || len(missing) > 0 {
		result = "fail"
	}
	add("addresses", result, "vlans", strings.Join(missing, ", ")).Blocks = true

	// Link and speed come from the last poll, which must be recent.
	up, speed := "pass", "pass"
	var down, wrong []string
	for _, l := range links {
		name := strings.TrimSpace(l.Switch + " " + l.Name)
		at, err := time.Parse(time.RFC3339, portsOr(l.PolledAt, ""))
		fresh := err == nil && time.Since(at) < portsFresh
		switch {
		case !fresh || l.Up == nil:
			up = portsWorse(up, "unknown")
			speed = portsWorse(speed, "unknown")
			continue
		case !*l.Up:
			up, down = "fail", append(down, name)
		}
		switch {
		case l.DetectedMbps == nil || l.SpeedMbps == nil || !*l.Up:
			speed = portsWorse(speed, "unknown")
		case *l.DetectedMbps != *l.SpeedMbps:
			speed, wrong = "fail", append(wrong, fmt.Sprintf("%s: %d / %d Mbit/s", name, *l.DetectedMbps, *l.SpeedMbps))
		}
	}
	add("link", up, "links", strings.Join(down, ", "))
	add("speed", speed, "links", strings.Join(wrong, ", "))

	var extra, unseen []string
	learned := 0
	for _, v := range p.VLANs {
		for _, m := range v.Learned {
			at, err := time.Parse(time.RFC3339, m.LastSeen)
			if err != nil || time.Since(at) > 24*time.Hour {
				continue
			}
			learned++
			if !m.Configured {
				extra = append(extra, m.MAC)
			}
		}
		for _, m := range v.MACs {
			if !m.Seen {
				unseen = append(unseen, m.MAC)
			}
		}
	}
	switch {
	case learned == 0:
		add("macs", "unknown")
	case len(extra)+len(unseen) > 0:
		add("macs", "fail", "unexpected", strings.Join(extra, ", "), "unseen", strings.Join(unseen, ", "))
	default:
		add("macs", "pass")
	}

	var no []string
	filtered := false
	for _, v := range p.VLANs {
		for i, f := range []PortAddress{v.IPv4, v.IPv6} {
			if !f.Enabled || !v.RSClient || !v.IRRFilter {
				continue
			}
			filtered = true
			var n int
			if err := q.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM irr_prefixes WHERE member_id = ? AND family = ? LIMIT 1)`, p.MemberID, 4+2*i).Scan(&n); err != nil {
				return nil, err
			}
			if name := "IPv" + strconv.Itoa(4+2*i); n == 0 && !slices.Contains(no, name) {
				no = append(no, name)
			}
		}
	}
	if filtered && len(no) > 0 {
		add("irr", "fail", "families", strings.Join(no, ", "))
	} else if filtered {
		add("irr", "pass")
	}

	// Exchanges that keep no patch panels here are not asked about them.
	var panels int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM patch_panels LIMIT 1)`).Scan(&panels); err != nil {
		return nil, err
	}
	if panels > 0 {
		result, open := "pass", []string{}
		for _, l := range links {
			if l.Cross == nil {
				result = portsWorse(result, "unknown")
			} else if l.Cross.State != "connected" {
				result, open = "fail", append(open, l.Cross.Panel+" "+l.Cross.Name)
			}
		}
		add("cross_connect", result, "ports", strings.Join(open, ", "))
	}

	sessions, err := portsSessions(ctx, q, p)
	if err != nil {
		return nil, err
	}
	out = append(out, sessions...)
	add("ping", "unknown").Manual = true
	add("traffic", "unknown").Manual = true
	return out, nil
}

func portsWorse(a, b string) string {
	if a == "fail" || b == "fail" {
		return "fail"
	}
	if a == "unknown" || b == "unknown" {
		return "unknown"
	}
	return a
}

// portsSessions asks the quarantine collectors whether the member's sessions
// are up.
func portsSessions(ctx context.Context, q portsQuerier, p *Port) ([]PortCheck, error) {
	type ask struct {
		name, api, address string
		family             int
		elsewhere          bool
	}
	rs, err := q.QueryContext(ctx, `SELECT r.name, coalesce(r.looking_glass_url,''), a.address, r.family, `+routingElsewhere+` FROM routers r JOIN port_vlans pv ON pv.vlan_id = r.vlan_id
		JOIN ip_addresses a ON a.id = CASE r.family WHEN 4 THEN pv.ipv4_id ELSE pv.ipv6_id END
		WHERE pv.port_id = ? AND r.quarantine = 1 AND CASE r.family WHEN 4 THEN pv.ipv4_enabled ELSE pv.ipv6_enabled END = 1 ORDER BY r.family, r.name, a.address`, p.ID)
	list, err := collect(rs, err, func(rs *sql.Rows, x *ask) error { return rs.Scan(&x.name, &x.api, &x.address, &x.family, &x.elsewhere) })
	if err != nil {
		return nil, err
	}
	out := make([]PortCheck, len(list))
	var wg sync.WaitGroup
	for i, x := range list {
		wg.Go(func() {
			c := PortCheck{Key: "bgp", Result: "unknown", Detail: map[string]string{"router": x.name, "address": x.address}}
			if x.api != "" {
				state, err := portsSessionState(ctx, x.api, x.address)
				switch e := (*birdseye.Error)(nil); {
				case errors.As(err, &e):
					c.Detail["error"] = e.Code
				case err != nil:
					c.Detail["error"] = err.Error()
				case strings.EqualFold(state, "established"):
					c.Result = "pass"
				case state == "not configured" && x.elsewhere:
					c.Result, c.Detail["state"] = "fail", "configured elsewhere"
				default:
					c.Result, c.Detail["state"] = "fail", state
				}
			}
			out[i] = c
		})
	}
	wg.Wait()
	return out, nil
}

// portsSessionState asks a router for the state of its session with one
// neighbour, now and not from memory: somebody who waits for a session to come
// up presses the button again.
func portsSessionState(ctx context.Context, api, address string) (string, error) {
	want, err := netip.ParseAddr(address)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	list, _, err := routingLG.Sessions(ctx, api, true)
	if err != nil {
		return "", err
	}
	for _, s := range list {
		if got, err := netip.ParseAddr(s.Neighbour); err == nil && got.WithZone("") == want {
			if s.Up {
				return "Established", nil
			}
			return s.State, nil
		}
	}
	return "not configured", nil
}

type portsStateInput struct {
	State          string   `json:"state"`
	Links          []int64  `json:"links"` // default: all links of the port
	Reason         string   `json:"reason"`
	Confirmed      []string `json:"confirmed"`      // checks a person did by hand
	AcceptWarnings bool     `json:"acceptWarnings"` // go on although checks are open
}

// PortStatePlan is shown before a state change.
type PortStatePlan struct {
	From    string       `json:"from"`
	To      string       `json:"to"`
	Usual   bool         `json:"usual"` // the expected next step, which needs no reason
	Effects []PortEffect `json:"effects"`
	Checks  []PortCheck  `json:"checks"`
	Blocked bool         `json:"blocked"`
	Open    int          `json:"open"` // checks that failed or are unknown
}

// portsPlanState works out what changing the chosen links would mean.
func portsPlanState(ctx context.Context, q portsQuerier, p *Port, in *portsStateInput) (plan PortStatePlan, chosen []PortLink, err error) {
	if !slices.Contains(portsStates, in.State) {
		return plan, nil, portsField("state", "choice")
	}
	for _, l := range p.Links {
		if len(in.Links) == 0 || slices.Contains(in.Links, l.ID) {
			chosen = append(chosen, l)
		}
	}
	if len(in.Links) > 0 && len(chosen) != len(in.Links) {
		return plan, nil, portsField("links", "missing")
	}
	if len(chosen) == 0 {
		return plan, nil, portsRefuse("no_links", "This port has no link yet")
	}
	for _, l := range chosen {
		if l.FanoutFor != nil {
			return plan, nil, portsRefuse("fanout_side", "This link follows the port of a resold member. Change it there", Blocker{"port", *l.FanoutFor, portsLabel(p)})
		}
	}
	after := slices.Clone(p.Links)
	for i := range after {
		if slices.ContainsFunc(chosen, func(l PortLink) bool { return l.ID == after[i].ID }) {
			after[i].State = in.State
		}
	}
	plan = PortStatePlan{From: portsState(chosen), To: in.State, Checks: []PortCheck{}}
	plan.Usual = p.NextState == in.State && len(chosen) == len(p.Links)
	if plan.Effects, err = portsEffects(ctx, q, p, portsLinkStates(p.Links), portsLinkStates(after)); err != nil {
		return plan, nil, err
	}
	leaving := in.State == portsConnected && slices.ContainsFunc(chosen, func(l PortLink) bool { return l.State == portsQuarantine })
	if leaving && p.CoreBundle == nil {
		if plan.Checks, err = portsReadiness(ctx, q, p, chosen); err != nil {
			return plan, nil, err
		}
		for i := range plan.Checks {
			c := &plan.Checks[i]
			if c.Manual && slices.Contains(in.Confirmed, c.Key) {
				c.Result = "confirmed"
			}
			if c.Result == "fail" || c.Result == "unknown" {
				plan.Open++
				plan.Blocked = plan.Blocked || c.Blocks
			}
		}
	}
	return plan, chosen, nil
}

func (a *API) portsStatePreview(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	in := portsStateInput{State: r.URL.Query().Get("to")}
	for _, s := range strings.Split(r.URL.Query().Get("links"), ",") {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			in.Links = append(in.Links, n)
		}
	}
	p, err := portsLoad(r.Context(), a.DB, id)
	if err != nil {
		return err
	}
	plan, _, err := portsPlanState(r.Context(), a.DB, &p, &in)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, plan)
}

func (a *API) portsStateChange(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in portsStateInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	c.text("reason", &in.Reason, false, 1000)
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	// The checks ask other systems, so they run before the write lock is taken.
	p, err := portsLoad(ctx, a.DB, id)
	if err != nil {
		return err
	}
	plan, _, err := portsPlanState(ctx, a.DB, &p, &in)
	if err != nil {
		return err
	}
	open := &httpx.Error{Status: 409, Code: "checks_open", Message: "Some checks are open. Confirm to continue", Details: plan.Checks}
	if plan.Blocked { // the interface stops here; a script may still insist
		open.Code, open.Message = "not_ready", "This port is not ready for service yet"
	}
	if plan.Open > 0 && !in.AcceptWarnings {
		return open
	}
	var out Port
	err = a.tx(ctx, func(tx *sql.Tx) error {
		before, err := portsLoad(ctx, tx, id)
		if err != nil {
			return err
		}
		if !slices.EqualFunc(before.Links, p.Links, func(x, y PortLink) bool {
			return x.ID == y.ID && x.State == y.State && (x.FanoutFor == nil) == (y.FanoutFor == nil)
		}) {
			return portsRefuse("changed", "Someone else changed this port just now. Look again before you continue")
		}
		for _, l := range before.Links {
			if len(in.Links) > 0 && !slices.Contains(in.Links, l.ID) {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE port_links SET state = ? WHERE id = ?`, in.State, l.ID); err != nil {
				return err
			}
			if err := portsBeside(ctx, tx, l.ID, nil, func() error { return portsMirror(ctx, tx, l.ID) }); err != nil {
				return err
			}
		}
		if out, err = portsLoad(ctx, tx, id); err != nil {
			return err
		}
		extra := map[string]any{"state": in.State, "reason": in.Reason}
		if len(plan.Checks) > 0 {
			extra["checks"] = plan.Checks
		}
		return portsLog(ctx, tx, "state", &before, &out, extra)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}
