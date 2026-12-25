package api

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/birdseye"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// routingRoutes registers routers, routing settings, IRR data, route-server
// rules and the looking glass. Handlers below viewer also check CanSee, and
// those below public check the access level of the router they show.
func (a *API) routingRoutes(operator, manager, viewer, public chi.Router) {
	a.routingRouters(operator)
	a.routingSettingsRoutes(operator)
	a.routingSources(operator)
	a.routingIRR(operator, viewer)
	a.routingRules(operator, manager, viewer)
	a.routingSessions(viewer)
	a.routingLookingGlass(public.With(a.needs(fnLookingGlass)))
	a.routingFiltered(viewer.With(a.needs(fnFilteredRoutes)))
}

// routingLG is shared so that its cache is too.
var routingLG = birdseye.New()

const routingStamp = "2006-01-02T15:04:05.000Z"

type routingQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func routingFail(status int, code, message string) error {
	return &httpx.Error{Status: status, Code: code, Message: message}
}

func routingNumber(r *http.Request, name string) int64 {
	n, err := strconv.ParseInt(r.URL.Query().Get(name), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

type routingMemberInfo struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	ASN  *int64 `json:"asn"`
}

// routingMember reads the member named in the path and refuses anybody who may
// not see its data. Somebody else's member looks the same as a missing one.
func (a *API) routingMember(r *http.Request) (m routingMemberInfo, err error) {
	id, err := idParam(r)
	if err != nil {
		return m, err
	}
	if !identity.From(r.Context()).CanSee(id) {
		return m, routingFail(403, "forbidden", "You do not have permission to do that")
	}
	err = a.DB.QueryRowContext(r.Context(), `SELECT id, display_name, asn FROM members WHERE id = ?`, id).Scan(&m.ID, &m.Name, &m.ASN)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Member")
	}
	return m, err
}

func routingHas(r *http.Request, role identity.Role) bool {
	p := identity.From(r.Context())
	return p.Settled() && p.Role.AtLeast(role)
}

func routingIsOperator(r *http.Request) bool { return routingHas(r, identity.Operator) }
func routingCanManage(r *http.Request) bool  { return routingHas(r, identity.Manager) }

// routingAttachment is one VLAN on which a member uses the route servers.
type routingAttachment struct {
	ID      int64
	VLANID  int64
	VLAN    string
	Family  int
	Address string
}

// routingAttachments lists where a member has route-server sessions, one entry
// per address family.
func routingAttachments(ctx context.Context, q routingQuerier, member int64) ([]routingAttachment, error) {
	rs, err := q.QueryContext(ctx, `SELECT pv.id, v.id, v.name, f.family, ip.address FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN vlans v ON v.id = pv.vlan_id
		JOIN (SELECT 4 AS family UNION ALL SELECT 6) f ON (f.family = 4 AND pv.ipv4_enabled = 1) OR (f.family = 6 AND pv.ipv6_enabled = 1)
		JOIN ip_addresses ip ON ip.id = CASE f.family WHEN 4 THEN pv.ipv4_id ELSE pv.ipv6_id END
		WHERE p.member_id = ? AND pv.rs_client = 1 AND v.private = 0 ORDER BY v.name, v.id, f.family, pv.id`, member)
	return collect(rs, err, func(rs *sql.Rows, x *routingAttachment) error {
		return rs.Scan(&x.ID, &x.VLANID, &x.VLAN, &x.Family, &x.Address)
	})
}

// routingAddress stores addresses in canonical form and checks the family.
func routingAddress(c check, field string, v *string, family int) {
	c.text(field, v, true, 64)
	if c[field] != "" {
		return
	}
	a, err := netip.ParseAddr(*v)
	if err != nil || a.Zone() != "" || a.Is4In6() || a.IsUnspecified() || a.IsMulticast() {
		c[field] = "address"
	} else if a.Is4() != (family == 4) {
		c[field] = "family"
	} else {
		*v = a.String()
	}
}

func routingOneOf(c check, field, v string, allowed ...string) {
	for _, x := range allowed {
		if v == x {
			return
		}
	}
	c[field] = "choice"
}

func routingAgo(d time.Duration) string { return time.Now().UTC().Add(-d).Format(routingStamp) }

func routingKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}
