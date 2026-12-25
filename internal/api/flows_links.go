package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// flowsBackend names where values from samples come from, in the answers of
// /grapher. It is the word that they have always used.
const flowsBackend = "sflow"

// flowsEnds finds the two ends of /grapher/p2p (port VLANs, svli and dvli) and
// /grapher/multip2p (members, scid and dcid). In is what the first one received
// from the second. The first one decides who may see it; the other side asks
// with both numbers swapped.
func (a *API) flowsEnds(r *http.Request, graph string, family int) (*trafficTarget, map[string]int64, error) {
	ctx, p := r.Context(), platformUser(r)
	keys := [2]string{"scid", "dcid"}
	if graph == "p2p" {
		keys = [2]string{"svli", "dvli"}
	}
	numbers := map[string]int64{}
	for _, key := range keys {
		numbers[key], _ = strconv.ParseInt(r.URL.Query().Get(key), 10, 64)
	}
	ends := [2]flowsAt{{member: numbers[keys[0]]}, {member: numbers[keys[1]]}}
	if graph == "p2p" {
		var err error
		if ends, err = a.flowsPorts(ctx, p, numbers[keys[0]], numbers[keys[1]]); err != nil {
			return nil, nil, err
		}
	}
	who, err := a.flowsWho(ctx, p, ends[0].member)
	if err != nil {
		return nil, nil, err // the same for a number that is not in use, unless everything is open
	}
	t, err := a.flowsTarget(ctx, who, ends[1].member, family, 0)
	if err != nil {
		return nil, nil, err
	}
	if graph == "p2p" {
		if ends[0].private && !who.own {
			return nil, nil, errTrafficHidden
		}
		t.flows.view.Port, t.flows.view.Other = numbers["svli"], numbers["dvli"]
	}
	return t, numbers, nil
}

// flowsAt is a port VLAN with whose it is. Everything is zero for a number that
// is not in use.
type flowsAt struct {
	member, vlan int64
	private      bool
}

// flowsPorts finds two port VLANs. The second one may be on a private VLAN that
// the first one has no part in. Its number then says no more than one that is
// not in use, except to operators.
func (a *API) flowsPorts(ctx context.Context, p *identity.Principal, from, to int64) (ends [2]flowsAt, err error) {
	for i, id := range []int64{from, to} {
		x := &ends[i]
		err := a.DB.QueryRowContext(ctx, `SELECT p.member_id, v.id, v.private FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN vlans v ON v.id = pv.vlan_id WHERE pv.id = ?`, id).Scan(&x.member, &x.vlan, &x.private)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ends, err
		}
	}
	if ends[1].private && ends[1].vlan != ends[0].vlan && (p == nil || p.Role != identity.Operator) {
		ends[1] = flowsAt{}
	}
	return ends, nil
}

// FlowsPages leads from the older pages about traffic between two members to the
// present ones, with their day, period, protocol and category. That about a VLAN
// showed one IP version, which there is here as soon as samples arrive.
func (a *API) FlowsPages(r chi.Router) {
	h := httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		to, err := a.flowsOldPage(r)
		if err != nil {
			return err
		}
		http.Redirect(w, r, to, http.StatusFound)
		return nil
	})
	for _, path := range []string{"/statistics/p2p-table", "/statistics/p2p-totals/*", "/statistics/p2p-per-vlan/*", "/statistics/p2ps", "/statistics/p2ps/*", "/statistics/p2p/*", "/statistics/vlan/*"} {
		handle(r, "GET", path, h)
	}
}

func (a *API) flowsOldPage(r *http.Request) (string, error) {
	ctx, q, parts := r.Context(), r.URL.Query(), strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	number := func(s string) string {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
			return strconv.FormatInt(n, 10)
		}
		return ""
	}
	part := func(n int) string {
		if n < len(parts) {
			return number(parts[n])
		}
		return ""
	}
	out := url.Values{}
	if p := q.Get("protocol"); p == "ipv4" || p == "ipv6" {
		out.Set("protocol", p)
	}
	if q.Get("category") == "pkts" {
		out.Set("category", "packets")
	}
	if p := q.Get("period"); p == "week" || p == "month" || p == "year" {
		out.Set("period", p)
	}
	page := "/traffic/partners"
	switch parts[1] {
	case "vlan":
		page = oldPage(r.URL.Path)
		if len(parts) < 4 || parts[3] != "ipv4" && parts[3] != "ipv6" || !strings.Contains(page, "?") || !a.flowsHave(ctx) {
			return page, nil
		}
		page += "&protocol=" + parts[3]
		if len(parts) > 4 && parts[4] == "pkts" {
			page += "&category=packets"
		}
		return page, nil
	case "p2p-table":
		if id := number(q.Get("custid")); id != "" {
			page += "/" + id
		}
		out = url.Values{}
		// The older days began at midnight there, these do in UTC.
		if day, err := time.Parse(time.DateOnly, q.Get("day")); err == nil {
			out.Set("start", strconv.FormatInt(day.Unix(), 10))
			out.Set("end", strconv.FormatInt(day.Unix()+86400, 10))
		}
	case "p2ps":
		if id := part(2); id != "" {
			page += "/" + id
		}
		out.Del("protocol") // the list has a column for each
	case "p2p-totals", "p2p-per-vlan":
		if a, b := part(2), part(3); a != "" && b != "" {
			page += "/" + a + "/" + b
		}
	case "p2p":
		// Two port VLANs. Whose they are is told only to who may see the page.
		p := platformUser(r)
		from, _ := strconv.ParseInt(part(2), 10, 64)
		to, _ := strconv.ParseInt(part(3), 10, 64)
		ends, err := a.flowsPorts(ctx, p, from, to)
		if err != nil {
			return "", err
		}
		if who, err := a.flowsWho(ctx, p, ends[0].member); err != nil || ends[1].member == 0 || ends[0].private && !who.own {
			return page, nil
		}
		page += "/" + strconv.FormatInt(ends[0].member, 10) + "/" + strconv.FormatInt(ends[1].member, 10)
		if ends[0].vlan == ends[1].vlan {
			out.Set("vlan", strconv.FormatInt(ends[0].vlan, 10))
		}
	}
	if len(out) > 0 {
		page += "?" + out.Encode()
	}
	return page, nil
}
