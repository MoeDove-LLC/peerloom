package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/birdseye"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// routingProtocol is the name routerconf gives a member's BGP session.
func routingProtocol(kind string, family int, attachment, asn int64) string {
	if kind == "server" {
		return fmt.Sprintf("pb_%04d_as%d", attachment, asn)
	}
	return fmt.Sprintf("pb_as%d_vli%d_ipv%d", asn, attachment, family)
}

// routingGlass is what visitors may know about a router.
type routingGlass struct {
	Handle         string `json:"handle"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	Family         int    `json:"family"`
	ASN            int64  `json:"asn"`
	PeeringIP      string `json:"peeringIp"`
	VLAN           string `json:"vlan"`
	Infrastructure string `json:"infrastructure"`
	Access         string `json:"access"`
	Master         string `json:"master"` // name of the main table

	url        string
	quarantine bool
}

const routingGlassSelect = `SELECT r.handle, r.name, r.kind, r.family, r.asn, r.peering_ip, v.name, i.name, r.looking_glass_access, CASE r.software WHEN 'bird1' THEN 'master' ELSE 'master' || r.family END, r.looking_glass_url, r.quarantine
	FROM routers r JOIN vlans v ON v.id = r.vlan_id JOIN infrastructures i ON i.id = v.infrastructure_id WHERE r.looking_glass_url <> '' `

func (g *routingGlass) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&g.Handle, &g.Name, &g.Kind, &g.Family, &g.ASN, &g.PeeringIP, &g.VLAN, &g.Infrastructure, &g.Access, &g.Master, &g.url, &g.quarantine)
}

func (g *routingGlass) open(r *http.Request) bool {
	return g.Access == "public" || routingHas(r, identity.Role(g.Access))
}

// routingMayQuarantine lets operators and members under test see the
// quarantine routers.
func (a *API) routingMayQuarantine(r *http.Request) (bool, error) {
	if routingIsOperator(r) {
		return true, nil
	}
	if !routingHas(r, identity.Viewer) {
		return false, nil
	}
	var under bool
	err := a.DB.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM ports p JOIN port_links l ON l.port_id = p.id WHERE p.member_id = ? AND l.state = 'quarantine')`, identity.From(r.Context()).MemberID).Scan(&under)
	return under, err
}

// routingFindGlass checks access for every looking-glass request.
func (a *API) routingFindGlass(r *http.Request) (*routingGlass, error) {
	var g routingGlass
	err := g.scan(a.DB.QueryRowContext(r.Context(), routingGlassSelect+`AND r.handle = ?`, chi.URLParam(r, "handle")))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, httpx.NotFound("Router")
	}
	if err != nil {
		return nil, err
	}
	if g.quarantine {
		may, err := a.routingMayQuarantine(r)
		if err != nil {
			return nil, err
		}
		if !may {
			return nil, httpx.NotFound("Router")
		}
	}
	if !g.open(r) {
		if !routingHas(r, identity.Viewer) {
			return nil, identity.ErrSignedOut
		}
		return nil, routingFail(403, "forbidden", "You do not have permission to do that")
	}
	return &g, nil
}

// routingGlassError hides addresses of the management network from visitors.
func routingGlassError(r *http.Request, err error) error {
	var e *birdseye.Error
	if !errors.As(err, &e) {
		return err
	}
	out := &httpx.Error{Status: 502, Code: "lg_" + e.Code, Message: "The router did not give a usable answer"}
	switch e.Code {
	case "unknown":
		out.Status, out.Message = 404, "The router has no such table or session"
	case "too_many":
		out.Status, out.Message = 422, "There are too many routes to list. Search for one prefix instead"
	case "unreachable":
		out.Message = "The router cannot be reached"
	}
	if routingIsOperator(r) && e.Detail != "" {
		out.Details = map[string]string{"detail": e.Detail}
	}
	return out
}

func (a *API) routingLookingGlass(r chi.Router) {
	handle(r, "GET", "/looking-glass", func(w http.ResponseWriter, r *http.Request) error {
		may, err := a.routingMayQuarantine(r)
		if err != nil {
			return err
		}
		rs, err := a.DB.QueryContext(r.Context(), routingGlassSelect+`ORDER BY i.is_primary DESC, i.name, v.name, r.family, r.name`)
		all, err := collect(rs, err, func(rs *sql.Rows, g *routingGlass) error { return g.scan(rs) })
		if err != nil {
			return err
		}
		all = slices.DeleteFunc(all, func(g routingGlass) bool { return g.quarantine && !may || !g.open(r) })
		return httpx.JSON(w, 200, Page[routingGlass]{Items: all, Total: len(all)})
	})
	handle(r, "GET", "/looking-glass/{handle}", func(w http.ResponseWriter, r *http.Request) error {
		g, err := a.routingFindGlass(r)
		if err != nil {
			return err
		}
		fresh := routingFresh(r)
		st, err := routingLG.Status(r.Context(), g.url, fresh)
		if err != nil {
			return routingGlassError(r, err)
		}
		list, limit, err := routingLG.Sessions(r.Context(), g.url, fresh)
		if err != nil {
			return routingGlassError(r, err)
		}
		return httpx.JSON(w, 200, map[string]any{"router": g, "status": st, "sessions": list, "maxRoutes": limit})
	})
	handle(r, "GET", "/looking-glass/{handle}/tables", func(w http.ResponseWriter, r *http.Request) error {
		g, err := a.routingFindGlass(r)
		if err != nil {
			return err
		}
		names, err := routingLG.Tables(r.Context(), g.url)
		if err != nil {
			return routingGlassError(r, err)
		}
		return httpx.JSON(w, 200, map[string]any{"items": names})
	})
	handle(r, "GET", "/looking-glass/{handle}/routes", func(w http.ResponseWriter, r *http.Request) error {
		g, err := a.routingFindGlass(r)
		if err != nil {
			return err
		}
		v := r.URL.Query()
		scope, name, prefix := birdseye.Scope(v.Get("scope")), v.Get("name"), strings.TrimSpace(v.Get("prefix"))
		if name == "" && (scope == "" || scope == birdseye.Table) {
			scope, name = birdseye.Table, g.Master
		}
		c := check{}
		if !birdseye.ValidScope(scope) {
			c["scope"] = "choice"
		}
		if !birdseye.ValidName(name) {
			c["name"] = "table"
		}
		var p netip.Prefix
		if prefix != "" {
			if p, err = routingLookup(prefix, g.Family); err != nil {
				c["prefix"] = err.Error()
			}
		}
		if err := c.err(); err != nil {
			return err
		}
		var routes []birdseye.Route
		if prefix != "" {
			routes, err = routingLG.Lookup(r.Context(), g.url, p, scope, name, routingFresh(r))
		} else {
			routes, err = routingLG.Routes(r.Context(), g.url, scope, name, routingFresh(r))
		}
		if err != nil {
			return routingGlassError(r, err)
		}
		return httpx.JSON(w, 200, map[string]any{"router": g, "scope": scope, "name": name, "items": routes, "total": len(routes)})
	})
}

// routingFresh is for people who are signed in; visitors get the cached answer.
func routingFresh(r *http.Request) bool {
	return r.URL.Query().Get("fresh") == "1" && routingHas(r, identity.Viewer)
}

// routingLookup accepts a prefix or a single address. The error is a field code.
func routingLookup(s string, family int) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		a, aerr := netip.ParseAddr(s)
		if aerr != nil || a.Zone() != "" {
			return p, errors.New("prefix")
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if p.Addr().Is4() != (family == 4) {
		return p, errors.New("family")
	}
	return p.Masked(), nil
}

// routingFilteredRoute is one route that a route server refused, with every
// place it was seen.
type routingFilteredRoute struct {
	Prefix  string                `json:"prefix"`
	Reasons []int64               `json:"reasons"` // last number of the community (ASN, 1101, reason)
	Notes   []int64               `json:"notes"`   // the same for (ASN, 1001, note)
	Seen    []routingFilteredSeen `json:"seen"`
}

type routingFilteredSeen struct {
	Router  string   `json:"router"`
	VLAN    string   `json:"vlan"`
	Address string   `json:"address"` // the member's own address on that session
	Path    []string `json:"asPath"`
	NextHop string   `json:"nextHop"`
	Age     string   `json:"age"`
	Reasons []int64  `json:"reasons"`
}

type routingAsked struct {
	Router  string `json:"router"`
	VLAN    string `json:"vlan"`
	Family  int    `json:"family"`
	Address string `json:"address"`
	Code    string `json:"code"` // empty when the router answered
}

// routingFiltered shows a member the routes it announced that the route
// servers keep back. Routers that did not answer are named, so that an outage
// never looks like a clean result.
func (a *API) routingFiltered(viewer chi.Router) {
	handle(viewer, "GET", "/members/{id}/filtered-routes", func(w http.ResponseWriter, r *http.Request) error {
		m, err := a.routingMember(r)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
		defer cancel()
		at, err := routingAttachments(ctx, a.DB, m.ID)
		if err != nil {
			return err
		}
		type server struct {
			name, url, software string
			id, vlan, asn       int64
			family              int
		}
		rs, err := a.DB.QueryContext(ctx, `SELECT id, name, coalesce(looking_glass_url,''), software, vlan_id, asn, family FROM routers WHERE kind = 'server' AND quarantine = 0 ORDER BY name, id`)
		servers, err := collect(rs, err, func(rs *sql.Rows, s *server) error {
			return rs.Scan(&s.id, &s.name, &s.url, &s.software, &s.vlan, &s.asn, &s.family)
		})
		if err != nil {
			return err
		}
		// The same routers as on the page of the port: one that is only planned
		// has nothing to say, and must not make the answer look incomplete.
		running, err := portRouters(ctx, a.DB, m.ID, 0)
		if err != nil {
			return err
		}
		type answer struct {
			routingAsked
			routes []birdseye.Route
			asn    int64
		}
		var asked []*answer
		var wg sync.WaitGroup
		for _, x := range at {
			for _, s := range servers {
				if s.vlan != x.VLANID || s.family != x.Family || m.ASN == nil || !slices.ContainsFunc(running, func(o PortRouter) bool { return o.id == s.id && o.attachment == x.ID }) {
					continue
				}
				q := &answer{routingAsked: routingAsked{Router: s.name, VLAN: x.VLAN, Family: x.Family, Address: x.Address}, asn: s.asn}
				asked = append(asked, q)
				if s.software != "bird2" && s.software != "bird3" {
					q.Code = "not_managed" // its own configuration does not mark what it keeps back
					continue
				}
				if s.url == "" {
					q.Code = "no_looking_glass"
					continue
				}
				wg.Go(func() {
					var err error
					var e *birdseye.Error
					if q.routes, err = routingLG.Tagged(ctx, s.url, routingProtocol("server", x.Family, x.ID, *m.ASN), s.asn, 1101, false); errors.As(err, &e) {
						q.Code = e.Code
					} else if err != nil {
						q.Code = "unreachable"
					}
				})
			}
		}
		wg.Wait()
		found := map[string]*routingFilteredRoute{}
		out := struct {
			Member    routingMemberInfo       `json:"member"`
			Uses      bool                    `json:"usesRouteServers"`
			CheckedAt string                  `json:"checkedAt"`
			Asked     []routingAsked          `json:"asked"`
			Routes    []*routingFilteredRoute `json:"routes"`
		}{Member: m, Uses: len(at) > 0, CheckedAt: time.Now().UTC().Format(time.RFC3339), Asked: []routingAsked{}, Routes: []*routingFilteredRoute{}}
		for _, q := range asked {
			out.Asked = append(out.Asked, q.routingAsked)
			for _, route := range q.routes {
				seen := routingFilteredSeen{Router: q.Router, VLAN: q.VLAN, Address: q.Address, Path: route.ASPath, NextHop: route.NextHop, Age: route.Age, Reasons: []int64{}}
				var notes []int64
				for _, c := range route.LargeCommunities {
					if c[0] == q.asn && c[1] == 1101 {
						seen.Reasons = append(seen.Reasons, c[2])
					} else if c[0] == q.asn && c[1] == 1001 {
						notes = append(notes, c[2])
					}
				}
				seen.Reasons = routingJoin(seen.Reasons, nil)
				f := found[route.Network]
				if f == nil {
					f = &routingFilteredRoute{Prefix: route.Network, Reasons: []int64{}, Notes: []int64{}}
					found[route.Network] = f
					out.Routes = append(out.Routes, f)
				}
				f.Seen = append(f.Seen, seen)
				f.Reasons, f.Notes = routingJoin(f.Reasons, seen.Reasons), routingJoin(f.Notes, notes)
			}
		}
		slices.SortStableFunc(out.Routes, func(x, y *routingFilteredRoute) int {
			p, _ := netip.ParsePrefix(x.Prefix)
			q, _ := netip.ParsePrefix(y.Prefix)
			if c := p.Addr().Compare(q.Addr()); c != 0 {
				return c
			}
			return p.Bits() - q.Bits()
		})
		return httpx.JSON(w, 200, out)
	})
}

// routingJoin merges two lists of codes, sorted and without repeats.
func routingJoin(a, b []int64) []int64 {
	all := append(append([]int64{}, a...), b...)
	slices.Sort(all)
	return slices.Compact(all)
}
