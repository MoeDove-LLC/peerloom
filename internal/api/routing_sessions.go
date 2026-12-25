package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/birdseye"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
)

// routingSession is one BGP session that a member should have with a router of
// the exchange, and what that router says about it now.
type routingSession struct {
	PortID   int64  `json:"portId"`
	Router   string `json:"router"`
	RouterID int64  `json:"routerId"`
	Kind     string `json:"kind"` // of the router: server, collector or as112
	Peer     string `json:"peer"` // the address of the router
	VLAN     string `json:"vlan"`
	Family   int    `json:"family"`
	Address  string `json:"address"` // the member's own
	// Why nothing is known: no_looking_glass, unreachable, bad_answer, or
	// no_session when the router answered but does not have the session.
	Code     string `json:"code"`
	Up       bool   `json:"up"`
	State    string `json:"state"`
	Since    string `json:"since"`
	Prefixes int64  `json:"prefixes"` // received, as the router counts them against the limit
	Limit    int64  `json:"limit"`    // 0 when there is none
	Filtered *int   `json:"filtered"` // kept back by a route server; null when unknown
	Managed  bool   `json:"managed"`  // the router takes its configuration from here
	Older    bool   `json:"older"`    // or will once it was moved: see routingOlder

	url                     string
	asn, server, attachment int64 // AS numbers of the member and the router, and the VLAN on the port
}

// routingExpected lists the sessions that the generated configurations hold for
// a member, by the rules of routerconf.Load: ports in service meet the routers
// of their VLANs, ports in quarantine those for quarantine.
var routingExpected = `SELECT pv.port_id, r.name, r.id, r.kind, r.peering_ip, v.name, r.family, ip.address, coalesce(r.looking_glass_url,''), m.asn, r.asn, pv.id, r.software IN ('bird2','bird3'), ` + routingOlder + `
	FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id JOIN vlans v ON v.id = pv.vlan_id JOIN routers r ON r.vlan_id = pv.vlan_id
	JOIN ip_addresses ip ON ip.id = CASE r.family WHEN 4 THEN pv.ipv4_id ELSE pv.ipv6_id END
	WHERE m.id = ?1 AND (?2 = 0 OR p.id = ?2) AND CASE r.family WHEN 4 THEN pv.ipv4_enabled ELSE pv.ipv6_enabled END = 1
		AND CASE r.kind WHEN 'server' THEN pv.rs_client WHEN 'as112' THEN pv.as112_client WHEN 'collector' THEN 1 ELSE 0 END = 1
		AND m.asn IS NOT NULL AND m.asn <> r.asn AND m.kind <> 'associate' AND m.status <> 'suspended' AND (m.joined_on IS NULL OR m.joined_on <= ` + settings.Today + `) AND (m.left_on IS NULL OR m.left_on >= ` + settings.Today + `)
		AND EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = CASE r.quarantine WHEN 1 THEN 'quarantine' ELSE 'connected' END)
	ORDER BY pv.port_id, v.name, v.id, CASE r.kind WHEN 'server' THEN 0 WHEN 'collector' THEN 1 ELSE 2 END, r.name, r.id, r.family, pv.id`

// routingSessions asks the routers about the sessions of one member, or of one
// of its ports. It is the first thing to look at when a member says that its
// session is down. A router that cannot be asked is named with the reason, so
// that silence never looks like a session that is down.
func (a *API) routingSessions(viewer chi.Router) {
	handle(viewer, "GET", "/members/{id}/bgp-sessions", func(w http.ResponseWriter, r *http.Request) error {
		m, err := a.routingMember(r)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
		defer cancel()
		rs, err := a.DB.QueryContext(ctx, routingExpected, m.ID, routingNumber(r, "port"))
		all, err := collect(rs, err, func(rs *sql.Rows, s *routingSession) error {
			return rs.Scan(&s.PortID, &s.Router, &s.RouterID, &s.Kind, &s.Peer, &s.VLAN, &s.Family, &s.Address, &s.url, &s.asn, &s.server, &s.attachment, &s.Managed, &s.Older)
		})
		if err != nil {
			return err
		}
		// A router that is only planned, or gave its address to another, has no
		// sessions to look at. The page of the port leaves it out as well.
		running, err := portRouters(ctx, a.DB, m.ID, routingNumber(r, "port"))
		if err != nil {
			return err
		}
		all = slices.DeleteFunc(all, func(s routingSession) bool {
			return !slices.ContainsFunc(running, func(x PortRouter) bool { return x.id == s.RouterID && x.attachment == s.attachment })
		})
		filtered, err := a.has(ctx, identity.From(ctx), fnFilteredRoutes)
		if err != nil {
			return err
		}
		// An overview does not show them for sessions that are well, and they
		// cost each router one more question for every session.
		filtered = filtered && r.URL.Query().Get("brief") != "1"
		fresh := routingFresh(r)
		var wg sync.WaitGroup
		for _, byRouter := range routingGroup(all) {
			wg.Go(func() { routingAskSessions(ctx, byRouter, fresh, filtered) })
		}
		wg.Wait()
		return httpx.JSON(w, 200, map[string]any{"items": all, "checkedAt": time.Now().UTC().Format(time.RFC3339)})
	})
}

// routingGroup collects the sessions of each router, which is asked only once.
func routingGroup(all []routingSession) map[int64][]*routingSession {
	out := map[int64][]*routingSession{}
	for i := range all {
		out[all[i].RouterID] = append(out[all[i].RouterID], &all[i])
	}
	return out
}

// routingAskSessions fills in what one router says about these sessions.
func routingAskSessions(ctx context.Context, list []*routingSession, fresh, filtered bool) {
	url, code := list[0].url, "no_looking_glass"
	var found []birdseye.Session
	if url != "" {
		var err error
		if found, _, err = routingLG.Sessions(ctx, url, fresh); err == nil {
			code = ""
		} else if e := (*birdseye.Error)(nil); errors.As(err, &e) {
			code = e.Code
		} else {
			code = "unreachable"
		}
	}
	var wg sync.WaitGroup
	for _, s := range list {
		if s.Code = code; code != "" {
			continue
		}
		name := routingProtocol(s.Kind, s.Family, s.attachment, s.asn)
		at := slices.IndexFunc(found, func(x birdseye.Session) bool { return x.Name == name })
		if at < 0 { // a router with a configuration of its own names them otherwise
			at = slices.IndexFunc(found, func(x birdseye.Session) bool { return x.Neighbour == s.Address && x.ASN == s.asn })
		}
		if at < 0 {
			s.Code = "no_session"
			continue
		}
		x := found[at]
		s.Up, s.State, s.Since, s.Prefixes, s.Limit = x.Up, x.State, x.Since, x.LimitUsed, x.Limit
		if !x.Up || !filtered || s.Kind != "server" || !s.Managed {
			continue // others do not mark what they keep back
		}
		wg.Go(func() {
			if routes, err := routingLG.Tagged(ctx, url, x.Name, s.server, 1101, fresh); err == nil {
				n := len(routes)
				s.Filtered = &n
			}
		})
	}
	wg.Wait()
}
