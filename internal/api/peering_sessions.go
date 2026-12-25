package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/jobs"
)

// PeeringSample is one report of BGP packets between two addresses. The keys
// are fixed: collectors on other machines send them.
type PeeringSample struct {
	Src    string `json:"src"`
	Dst    string `json:"dst"`
	Proto  int    `json:"proto"`   // 4 or 6; may be left out
	VLAN   int    `json:"vlan"`    // the 802.1Q tag on the sample, or 0
	Agent  string `json:"agent"`   // the switch that took the sample
	SeenAt string `json:"seen_at"` // RFC 3339; now when left out
	Count  int64  `json:"count"`   // samples this report stands for; 1 when left out
}

const (
	peeringBatch    = 5000
	peeringLate     = 24 * time.Hour   // older reports may be about a previous holder of an address
	peeringTooEarly = 10 * time.Minute // tolerated between two clocks
)

// Why a sample is not counted. The words are part of the answer to collectors.
const (
	peeringInvalid    = "invalid"
	peeringTime       = "time"
	peeringUnknown    = "unknown_address"
	peeringUnassigned = "unassigned_address"
	peeringRouter     = "router"
	peeringApart      = "different_vlans"
	peeringMoved      = "former_holder"
	peeringAmbiguous  = "ambiguous"
	peeringUnfollowed = "vlan_not_followed"
	peeringItself     = "same_member"
)

// peeringKnown is one place where an address exists.
type peeringKnown struct {
	id, vlan int64
	tag      int
	followed bool
	member   int64 // 0 when no port holds it
	router   bool
	since    string // when the present holder got it; "" when that was never recorded
}

// peeringReport takes a batch from a collector. A sample that makes no sense
// is counted and left out; it never stops the others.
func (a *API) peeringReport(w http.ResponseWriter, r *http.Request) error {
	var in []PeeringSample
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if len(in) > peeringBatch {
		return peeringFail(413, "too_large", fmt.Sprintf("At most %d entries fit into one call", peeringBatch), nil)
	}
	ctx, now := r.Context(), platformNow()
	type session struct {
		low, high, vlan int64
		first, last     string
		samples         int64
		agent           string
	}
	found, reasons, accepted, unknown := map[[2]int64]*session{}, map[string]int{}, 0, ""
	err := a.tx(ctx, func(tx *sql.Tx) error {
		known, err := peeringKnownAddresses(ctx, tx, in)
		if err != nil {
			return err
		}
		for _, s := range in {
			src, dst, at, reason := s.read(now)
			var x, y peeringKnown
			if reason == "" {
				x, y, reason = peeringMatch(known[src], known[dst], s.VLAN)
			}
			// A report can arrive hours after the packets.
			if moved := func(k peeringKnown) bool { return at < k.since && k.since <= platformStamp(now) }; reason == "" && (moved(x) || moved(y)) {
				reason = peeringMoved
			}
			if reason != "" {
				reasons[reason]++
				if reason == peeringUnknown {
					if unknown = src; len(known[src]) > 0 {
						unknown = dst
					}
				}
				continue
			}
			accepted++
			key := [2]int64{min(x.id, y.id), max(x.id, y.id)}
			f := found[key]
			if f == nil {
				f = &session{low: key[0], high: key[1], vlan: x.vlan, first: at, last: at}
				found[key] = f
			}
			f.samples += max(s.Count, 1)
			f.first = min(f.first, at)
			if at >= f.last {
				f.last, f.agent = at, s.Agent
			}
		}
		for _, f := range found {
			if _, err := tx.ExecContext(ctx, `INSERT INTO bgp_sessions (vlan_id, low_id, high_id, first_seen, last_seen, samples, agent) VALUES (?,?,?,?,?,?,?)
				ON CONFLICT (low_id, high_id) DO UPDATE SET first_seen = min(first_seen, excluded.first_seen), samples = samples + excluded.samples,
				agent = iif(excluded.last_seen >= last_seen AND excluded.agent <> '', excluded.agent, agent), last_seen = max(last_seen, excluded.last_seen)`, f.vlan, f.low, f.high, f.first, f.last, f.samples, f.agent); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO bgp_collectors (source, username, first_call_at, last_call_at, last_accepted_at, calls, accepted, ignored, last_ignored, last_unknown) VALUES (?1,?2,?3,?3,iif(?4 > 0, ?3, NULL),1,?4,?5,?6,?7)
			ON CONFLICT (source) DO UPDATE SET username = ?2, last_call_at = ?3, last_accepted_at = iif(?4 > 0, ?3, last_accepted_at), calls = calls + 1, accepted = accepted + ?4, ignored = ignored + ?5, last_ignored = ?6, last_unknown = coalesce(nullif(?7, ''), last_unknown)`,
			a.ID.ClientIP(r), identity.From(ctx).Username, platformStamp(now), accepted, len(in)-accepted, peeringJSON(reasons), unknown)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"accepted": accepted, "ignored": len(in) - accepted, "reasons": reasons})
}

func peeringAddress(s string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	return a.Unmap(), err == nil && a.Zone() == ""
}

// read checks a sample and returns its addresses in the stored form.
func (s *PeeringSample) read(now time.Time) (src, dst, at, reason string) {
	x, ok := peeringAddress(s.Src)
	y, also := peeringAddress(s.Dst)
	if s.Agent = strings.TrimSpace(s.Agent); !ok || !also || x == y || x.Is4() != y.Is4() || s.Proto != 0 && s.Proto != 4 && s.Proto != 6 || s.Proto != 0 && x.Is4() != (s.Proto == 4) ||
		s.Count < 0 || s.Count > 1_000_000_000 || s.VLAN < 0 || s.VLAN > 4095 || len(s.Agent) > 64 {
		return "", "", "", peeringInvalid
	}
	seen := now
	if s.SeenAt != "" {
		t, err := time.Parse(time.RFC3339, s.SeenAt)
		if err != nil {
			return "", "", "", peeringInvalid
		}
		if t.Before(now.Add(-peeringLate)) || t.After(now.Add(peeringTooEarly)) {
			return "", "", "", peeringTime
		}
		if t.Before(now) {
			seen = t
		}
	}
	return x.String(), y.String(), platformStamp(seen), ""
}

// peeringKnownAddresses finds the places of every address in the batch.
func peeringKnownAddresses(ctx context.Context, q peeringQuerier, in []PeeringSample) (map[string][]peeringKnown, error) {
	var ask []string
	for _, s := range in {
		for _, v := range []string{s.Src, s.Dst} {
			if x, ok := peeringAddress(v); ok {
				ask = append(ask, x.String())
			}
		}
	}
	slices.Sort(ask)
	type row struct {
		address string
		peeringKnown
	}
	rs, err := q.QueryContext(ctx, `SELECT ip.address, ip.id, ip.vlan_id, v.tag, v.in_matrix OR v.in_peering_tool,
			coalesce((SELECT p.member_id FROM port_vlans pv JOIN ports p ON p.id = pv.port_id WHERE pv.ipv4_id = ip.id), (SELECT p.member_id FROM port_vlans pv JOIN ports p ON p.id = pv.port_id WHERE pv.ipv6_id = ip.id), 0),
			EXISTS (SELECT 1 FROM routers r WHERE r.vlan_id = ip.vlan_id AND r.peering_ip = ip.address), coalesce(ip.held_since, '')
		FROM ip_addresses ip JOIN vlans v ON v.id = ip.vlan_id WHERE ip.address IN (SELECT value FROM json_each(?))`, peeringJSON(slices.Compact(ask)))
	all, err := collect(rs, err, func(rs *sql.Rows, x *row) error {
		return rs.Scan(&x.address, &x.id, &x.vlan, &x.tag, &x.followed, &x.member, &x.router, &x.since)
	})
	if err != nil {
		return nil, err
	}
	out := map[string][]peeringKnown{}
	for _, x := range all {
		out[x.address] = append(out[x.address], x.peeringKnown)
	}
	// Route servers may have an address that is not in the address list.
	rs, err = q.QueryContext(ctx, `SELECT r.peering_ip, 0, r.vlan_id, v.tag, 1, 0, 1, '' FROM routers r JOIN vlans v ON v.id = r.vlan_id WHERE r.peering_ip IN (SELECT value FROM json_each(?))
		AND NOT EXISTS (SELECT 1 FROM ip_addresses ip WHERE ip.vlan_id = r.vlan_id AND ip.address = r.peering_ip)`, peeringJSON(ask))
	all, err = collect(rs, err, func(rs *sql.Rows, x *row) error {
		return rs.Scan(&x.address, &x.id, &x.vlan, &x.tag, &x.followed, &x.member, &x.router, &x.since)
	})
	for _, x := range all {
		out[x.address] = append(out[x.address], x.peeringKnown)
	}
	return out, err
}

// peeringMatch finds the one VLAN on which both addresses are held by members.
// The tag only helps to choose: it may be missing, rewritten by a switch, or
// used again on another infrastructure. But where it names a VLAN that has both
// addresses, the sample is not about any other one, followed or not.
func peeringMatch(src, dst []peeringKnown, tag int) (x, y peeringKnown, reason string) {
	if len(src) == 0 || len(dst) == 0 {
		return x, y, peeringUnknown
	}
	type pair struct{ x, y peeringKnown }
	var same []pair
	for _, a := range src {
		for _, b := range dst {
			if a.vlan == b.vlan {
				same = append(same, pair{a, b})
			}
		}
	}
	if len(same) == 0 {
		return x, y, peeringApart
	}
	if tagged := slices.DeleteFunc(slices.Clone(same), func(p pair) bool { return p.x.tag != tag }); len(tagged) > 0 {
		same = tagged
	}
	// The best explanation decides which reason is reported.
	reason = ""
	var good []pair
	for _, p := range same {
		why := ""
		switch {
		case !p.x.followed:
			why = peeringUnfollowed
		case p.x.router && p.x.member == 0 || p.y.router && p.y.member == 0:
			why = peeringRouter
		case p.x.member == 0 || p.y.member == 0:
			why = peeringUnassigned
		case p.x.member == p.y.member:
			why = peeringItself
		default:
			good = append(good, p)
			continue
		}
		reason = cmp.Or(reason, why)
	}
	switch len(good) {
	case 0:
		return x, y, reason
	case 1:
		return good[0].x, good[0].y, ""
	}
	return x, y, peeringAmbiguous
}

// PeeringCollector is one machine that reports sessions.
type PeeringCollector struct {
	Source         string         `json:"source"`
	Username       string         `json:"username"`
	FirstCallAt    string         `json:"firstCallAt"`
	LastCallAt     string         `json:"lastCallAt"`
	LastAcceptedAt string         `json:"lastAcceptedAt"`
	Calls          int64          `json:"calls"`
	Accepted       int64          `json:"accepted"`
	Ignored        int64          `json:"ignored"`
	LastIgnored    map[string]int `json:"lastIgnored"` // reasons in the last call
	LastUnknown    string         `json:"lastUnknown"` // the last address nobody knows
	Silent         bool           `json:"silent"`
}

func (a *API) peeringCollectors(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	set, err := peeringLoadSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	type network struct {
		VLANID   int64  `json:"vlanId"`
		VLAN     string `json:"vlan"`
		Family   int    `json:"family"`
		Sessions int    `json:"sessions"`
		LastSeen string `json:"lastSeen"`
	}
	out := struct {
		Collectors []PeeringCollector `json:"collectors"`
		Networks   []network          `json:"networks"`
		Source     peeringSource      `json:"source"`
		Address    string             `json:"address"` // where collectors send to
	}{Address: strings.TrimSuffix(a.BaseURL, "/") + "/admin/api/v4/sflow/bgp-sessions"}
	if out.Source, err = peeringLoadSource(ctx, a.DB, set); err != nil {
		return err
	}
	silent := platformStamp(platformNow().Add(-peeringSilence))
	rs, err := a.DB.QueryContext(ctx, `SELECT source, username, first_call_at, last_call_at, coalesce(last_accepted_at,''), calls, accepted, ignored, last_ignored, last_unknown FROM bgp_collectors ORDER BY last_call_at DESC, source`)
	out.Collectors, err = collect(rs, err, func(rs *sql.Rows, c *PeeringCollector) error {
		var reasons string
		if err := rs.Scan(&c.Source, &c.Username, &c.FirstCallAt, &c.LastCallAt, &c.LastAcceptedAt, &c.Calls, &c.Accepted, &c.Ignored, &reasons, &c.LastUnknown); err != nil {
			return err
		}
		c.Silent = c.LastCallAt < silent
		return json.Unmarshal([]byte(reasons), &c.LastIgnored)
	})
	if err != nil {
		return err
	}
	rs, err = a.DB.QueryContext(ctx, `SELECT v.id, v.name, f.family, count(s.low_id), coalesce(max(s.last_seen),'') FROM vlans v CROSS JOIN (SELECT 4 AS family UNION ALL SELECT 6) f
		LEFT JOIN (SELECT b.vlan_id, b.low_id, b.last_seen, ip.family FROM bgp_sessions b JOIN ip_addresses ip ON ip.id = b.low_id WHERE b.last_seen >= ?) s ON s.vlan_id = v.id AND s.family = f.family
		WHERE v.in_matrix = 1 OR v.in_peering_tool = 1 GROUP BY v.id, f.family ORDER BY v.name COLLATE network_natural, v.id, f.family`, peeringSince(set))
	out.Networks, err = collect(rs, err, func(rs *sql.Rows, n *network) error {
		return rs.Scan(&n.VLANID, &n.VLAN, &n.Family, &n.Sessions, &n.LastSeen)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// PeeringJobs returns the background work of this module.
func (a *API) PeeringJobs() []jobs.Job {
	return []jobs.Job{{Name: "bgp-sessions", When: jobs.Daily(3, 40), Run: a.peeringPrune}}
}

const peeringKeepDays = 60

// peeringPrune forgets sessions long after they left the look-back window, so
// that a longer window finds something when somebody sets one. Times in the
// future were written while the clock was wrong. They would never grow old, so
// they count as seen now.
func (a *API) peeringPrune(ctx context.Context) (string, error) {
	set, err := peeringLoadSettings(ctx, a.DB)
	if err != nil {
		return "", err
	}
	now := platformNow()
	for _, q := range []string{`UPDATE bgp_sessions SET last_seen = ?1, first_seen = min(first_seen, ?1) WHERE last_seen > ?2`, `UPDATE bgp_collectors SET last_call_at = ?1, first_call_at = min(first_call_at, ?1) WHERE last_call_at > ?2`} {
		if _, err := a.DB.ExecContext(ctx, q, platformStamp(now), platformStamp(now.Add(peeringTooEarly))); err != nil {
			return "", err
		}
	}
	before := platformStamp(now.AddDate(0, 0, -max(2*set.LookbackDays, peeringKeepDays)))
	var gone [2]int64
	for i, q := range []string{`DELETE FROM bgp_sessions WHERE last_seen < ?`, `DELETE FROM bgp_collectors WHERE last_call_at < ?`} {
		res, err := a.DB.ExecContext(ctx, q, before)
		if err != nil {
			return "", err
		}
		gone[i], _ = res.RowsAffected()
	}
	if gone == [2]int64{} {
		return jobs.Say("nothing_to_remove"), nil
	}
	return jobs.Say("old_sessions", "sessions", gone[0], "collectors", gone[1], "days", max(2*set.LookbackDays, peeringKeepDays)), nil
}
