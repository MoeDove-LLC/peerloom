package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/logo"
)

// PublicMember is everything a stranger learns about a member from the list.
// Contact details, AS-SETs, notes and tags stay out of this type on purpose.
type PublicMember struct {
	Name          string      `json:"name"`
	ShortName     string      `json:"shortName"`
	ASN           *int64      `json:"asn"`
	Kind          string      `json:"kind"`
	Website       string      `json:"website"`
	PeeringPolicy string      `json:"peeringPolicy"`
	JoinedOn      string      `json:"joinedOn"`
	InMANRS       bool        `json:"inManrs"`
	InPeeringDB   bool        `json:"inPeeringdb"`
	MANRSChecked  string      `json:"manrsCheckedAt"` // when that was last confirmed, empty when it only comes from the older system
	Logo          *logo.Shown `json:"logo"`
}

type PublicMemberDetail struct {
	PublicMember
	Connections []PublicConnection `json:"connections"`
}

type PublicConnection struct {
	Infrastructure string             `json:"infrastructure"`
	Facility       string             `json:"facility"`
	City           string             `json:"city"`
	SpeedMbps      int64              `json:"speedMbps"`
	VLANs          []PublicAttachment `json:"vlans"`
}

type PublicAttachment struct {
	Name        string `json:"name"`
	IPv4        string `json:"ipv4"`
	IPv6        string `json:"ipv6"`
	RouteServer bool   `json:"routeServer"`
	AS112       bool   `json:"as112"`
}

const membersPublicColumns = `m.name, m.short_name, m.asn, m.kind, coalesce(m.website,''), m.peering_policy, coalesce(m.joined_on,''), m.in_manrs, m.in_peeringdb, coalesce(m.manrs_checked_at,''), ` + logoShown

// membersListed is the condition for appearing in the directory: a present
// member that is not suspended.
var membersListed = `m.status <> 'suspended' AND ` + membersState("m") + ` IN ('current','leaving')`

func (m *PublicMember) scan(row interface{ Scan(...any) error }) error {
	err := row.Scan(&m.Name, &m.ShortName, &m.ASN, &m.Kind, &m.Website, &m.PeeringPolicy, &m.JoinedOn, &m.InMANRS, &m.InPeeringDB, &m.MANRSChecked, scanLogo(&m.Logo))
	if m.Kind == "associate" {
		m.PeeringPolicy = "" // associates do not peer
	}
	return err
}

// membersDirectoryOpen asks visitors to sign in when the exchange keeps its
// directory private.
func (a *API) membersDirectoryOpen(r *http.Request) error {
	if p := identity.From(r.Context()); p.Settled() {
		return nil
	}
	set, err := membersSettings(r.Context(), a.DB)
	if err == nil && !set.PublicDirectory {
		return identity.ErrSignedOut
	}
	return err
}

func (a *API) membersDirectory(w http.ResponseWriter, r *http.Request) error {
	if err := a.membersDirectoryOpen(r); err != nil {
		return err
	}
	q := parseList(r, map[string]string{"name": "m.name COLLATE NOCASE", "asn": "m.asn", "joinedOn": "m.joined_on"}, "name")
	kind := map[string]string{"associate": `m.kind = 'associate'`, "all": `1 = 1`}[r.URL.Query().Get("kind")]
	if kind == "" {
		kind = `m.kind <> 'associate'`
	}
	asn := int64(-1)
	if m := membersASNQuery.FindStringSubmatch(r.URL.Query().Get("q")); m != nil {
		asn, _ = strconv.ParseInt(m[1], 10, 64)
	}
	where := ` FROM members m WHERE ` + membersListed + ` AND ` + kind + ` AND (m.name LIKE ?1 ESCAPE '\' OR m.display_name LIKE ?1 ESCAPE '\' OR m.asn = ?2)`
	page := Page[PublicMember]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+where, q.Search, asn).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT `+membersPublicColumns+where+` ORDER BY `+q.Order+`, m.id LIMIT ?3 OFFSET ?4`, q.Search, asn, q.Limit, q.Offset)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, m *PublicMember) error { return m.scan(rs) }); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

func membersFindListed(ctx context.Context, q membersQuerier, shortName string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT m.id FROM members m WHERE m.short_name = ? AND `+membersListed, shortName).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Member")
	}
	return id, err
}

func (a *API) membersDirectoryEntry(w http.ResponseWriter, r *http.Request) error {
	if err := a.membersDirectoryOpen(r); err != nil {
		return err
	}
	ctx := r.Context()
	id, err := membersFindListed(ctx, a.DB, chi.URLParam(r, "shortName"))
	if err != nil {
		return err
	}
	var out PublicMemberDetail
	if err := out.scan(a.DB.QueryRowContext(ctx, `SELECT `+membersPublicColumns+` FROM members m WHERE m.id = ?`, id)); err != nil {
		return err
	}
	// Only links that are in service count, and only VLANs that are not private.
	rs, err := a.DB.QueryContext(ctx, `SELECT i.name, f.name, coalesce(f.city,''), sum(coalesce(l.rate_limit_mbps, l.speed_mbps, sp.speed_mbps, 0)),
			(SELECT json_group_array(json_object('name', v.name, 'ipv4', iif(pv.ipv4_enabled, coalesce(a4.address,''), ''), 'ipv6', iif(pv.ipv6_enabled, coalesce(a6.address,''), ''),
				'routeServer', json(iif(pv.rs_client, 'true', 'false')), 'as112', json(iif(pv.as112_client, 'true', 'false'))) ORDER BY v.name, pv.id)
				FROM port_vlans pv JOIN vlans v ON v.id = pv.vlan_id AND v.private = 0 LEFT JOIN ip_addresses a4 ON a4.id = pv.ipv4_id LEFT JOIN ip_addresses a6 ON a6.id = pv.ipv6_id WHERE pv.port_id = p.id)
		FROM ports p JOIN port_links l ON l.port_id = p.id AND l.state = 'connected' JOIN switch_ports sp ON sp.id = l.switch_port_id AND sp.role IN ('peering','unset') JOIN switches s ON s.id = sp.switch_id
		JOIN infrastructures i ON i.id = s.infrastructure_id JOIN racks k ON k.id = s.rack_id JOIN facilities f ON f.id = k.facility_id
		WHERE p.member_id = ? GROUP BY p.id ORDER BY i.name, f.name, p.id`, id)
	out.Connections, err = collect(rs, err, func(rs *sql.Rows, c *PublicConnection) error {
		var vlans string
		if err := rs.Scan(&c.Infrastructure, &c.Facility, &c.City, &c.SpeedMbps, &vlans); err != nil {
			return err
		}
		return json.Unmarshal([]byte(vlans), &c.VLANs)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// membersDirectoryContact gives signed-in members what they need to arrange a
// session. It is a separate call, so the public one has a single shape.
func (a *API) membersDirectoryContact(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id, err := membersFindListed(ctx, a.DB, chi.URLParam(r, "shortName"))
	if err != nil {
		return err
	}
	var out struct {
		PeeringEmail string `json:"peeringEmail"`
		NOCEmail     string `json:"nocEmail"`
		NOCPhone     string `json:"nocPhone"`
		NOCPhone24h  string `json:"nocPhone24h"`
		NOCHours     string `json:"nocHours"`
		NOCURL       string `json:"nocUrl"`
		AsSetV4      string `json:"asSetV4"`
		AsSetV6      string `json:"asSetV6"`
	}
	err = a.DB.QueryRowContext(ctx, `SELECT coalesce(peering_email,''), coalesce(noc_email,''), coalesce(noc_phone,''), coalesce(noc_phone_24h,''), coalesce(noc_hours,''), coalesce(noc_url,''), coalesce(as_set_v4,''), coalesce(as_set_v6,'')
		FROM members WHERE id = ? AND kind <> 'associate'`, id).Scan(&out.PeeringEmail, &out.NOCEmail, &out.NOCPhone, &out.NOCPhone24h, &out.NOCHours, &out.NOCURL, &out.AsSetV4, &out.AsSetV6)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.NotFound("Member")
	}
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// MemberRedirects keeps addresses alive that other sites link to. It belongs
// on the root router, outside /api. All are temporary, as in OldPages.
func (a *API) MemberRedirects(r chi.Router) {
	to := func(target string) httpx.Handler {
		return func(w http.ResponseWriter, r *http.Request) error {
			http.Redirect(w, r, target, http.StatusFound)
			return nil
		}
	}
	handle(r, "GET", "/customer/details", to("/directory"))
	handle(r, "GET", "/customer/associates", to("/directory?kind=associate"))
	handle(r, "GET", "/customer/detail/{id}", func(w http.ResponseWriter, r *http.Request) error {
		// In a private directory a visitor could read the members off the
		// addresses, so every number leads to the same place.
		if err := a.membersDirectoryOpen(r); err == identity.ErrSignedOut {
			http.Redirect(w, r, "/directory", http.StatusFound)
			return nil
		} else if err != nil {
			return err
		}
		id, err := idParam(r)
		if err != nil {
			return err
		}
		var name string
		err = a.DB.QueryRowContext(r.Context(), `SELECT m.short_name FROM members m WHERE m.id = ? AND `+membersListed, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			http.Redirect(w, r, "/directory", http.StatusFound)
			return nil
		}
		if err != nil {
			return err
		}
		return to("/directory/"+url.PathEscape(name))(w, r)
	})
}
