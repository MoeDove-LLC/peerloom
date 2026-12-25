package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"modernc.org/sqlite"

	"peerloom/internal/httpx"
	"peerloom/internal/settings"
)

// networkRoutes registers sites, vendors, switches and out-of-band equipment.
// Members may only open the port map; see network_portmap.go.
func (a *API) networkRoutes(operator, manager, viewer, public chi.Router) {
	networkCRUD(a, operator, networkInfrastructures)
	networkCRUD(a, operator, networkRacks)
	networkCRUD(a, operator, networkVendors)
	networkCRUD(a, operator, networkConsoleServers)
	networkCRUD(a, operator, networkConsoleConnections)
	networkCRUD(a, operator, networkEquipment)
	handle(operator, "GET", "/racks/{id}/contents", a.networkRackContents)
	handle(operator, "GET", "/network-options", a.networkOptions)
	a.networkSwitchRoutes(operator)
	a.networkPortRoutes(operator)
	a.networkOpticRoutes(operator)
	handle(viewer, "GET", "/port-map", a.networkPortMap)
	handle(viewer, "GET", "/port-map/options", a.networkPortMapOptions)
}

// networkResource describes a plain record: one table, one form. The shared
// handlers below give each the same behaviour as facilities.go.
type networkResource[T any] struct {
	path   string // "/racks"
	entity string // name in the audit log and in messages
	from   string // SELECT list and tables; the main table is "t"
	sorts  map[string]string
	sort   string
	search string            // condition using ?1
	filter map[string]string // query parameter to condition using one "?"
	scan   func(*sql.Rows, *T) error
	check  func(context.Context, *sql.Tx, *T, check) error
	save   func(ctx context.Context, tx *sql.Tx, id any, v *T) (int64, error)
	guard  func(ctx context.Context, tx *sql.Tx, old T) error // may refuse a deletion
	remove []string                                           // statements taking the id, run in order
	label  func(T) (name string, member int64)

	version func(*T) *int64 // where the record keeps it
}

func networkGet[T any](ctx context.Context, tx networkQuerier, res networkResource[T], id int64) (T, error) {
	rs, err := tx.QueryContext(ctx, res.from+` WHERE t.id = ?`, id)
	list, err := collect(rs, err, res.scan)
	if err == nil && len(list) == 0 {
		err = httpx.NotFound("Record")
	}
	if err != nil {
		var zero T
		return zero, err
	}
	return list[0], nil
}

type networkQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// networkWhere adds the filters present in the request to a condition.
func networkWhere(r *http.Request, base string, args []any, filter map[string]string) (string, []any) {
	for key, cond := range filter {
		if v := r.URL.Query().Get(key); v != "" {
			args = append(args, v)
			base += " AND " + strings.ReplaceAll(cond, "?", "?"+strconv.Itoa(len(args)))
		}
	}
	return base, args
}

func networkList[T any](ctx context.Context, q networkQuerier, from, where, order string, args []any, limit, offset int, scan func(*sql.Rows, *T) error) (Page[T], error) {
	page := Page[T]{}
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM (`+from+` WHERE `+where+`)`, args...).Scan(&page.Total); err != nil {
		return page, err
	}
	n := len(args)
	rs, err := q.QueryContext(ctx, fmt.Sprintf(`%s WHERE %s ORDER BY %s, t.id LIMIT ?%d OFFSET ?%d`, from, where, order, n+1, n+2), append(slices.Clone(args), limit, offset)...)
	page.Items, err = collect(rs, err, scan)
	return page, err
}

func networkCRUD[T any](a *API, r chi.Router, res networkResource[T]) {
	handle(r, "GET", res.path, func(w http.ResponseWriter, r *http.Request) error {
		q := parseList(r, res.sorts, res.sort)
		where, args := networkWhere(r, "("+res.search+")", []any{q.Search}, res.filter)
		page, err := networkList(r.Context(), a.DB, res.from, where, q.Order, args, q.Limit, q.Offset, res.scan)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, page)
	})
	handle(r, "GET", res.path+"/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		v, err := networkGet(r.Context(), a.DB, res, id)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, v)
	})
	put := func(w http.ResponseWriter, r *http.Request, id int64) error {
		var in, out T
		if err := httpx.Decode(w, r, &in); err != nil {
			return err
		}
		ctx := r.Context()
		err := a.tx(ctx, func(tx *sql.Tx) error {
			action, before, key := "create", any(nil), any(nil)
			c, known := check{}, check{}
			if id != 0 {
				old, err := networkGet(ctx, tx, res, id)
				if err != nil {
					return err
				}
				if err := fresh(ctx, tx, res.entity, id, *res.version(&in), *res.version(&old), old); err != nil {
					return err
				}
				action, before, key = "update", old, id
				if err := res.check(ctx, tx, &old, known); err != nil {
					return err
				}
			}
			if err := res.check(ctx, tx, &in, c); err != nil {
				return err
			}
			if err := c.keep(known, before, in); err != nil {
				return err
			}
			id, err := res.save(ctx, tx, key, &in)
			if err != nil {
				return err
			}
			if out, err = networkGet(ctx, tx, res, id); err != nil {
				return err
			}
			name, member := res.label(out)
			return audit(ctx, tx, action, res.entity, id, member, name, before, out)
		})
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, out)
	}
	handle(r, "POST", res.path, func(w http.ResponseWriter, r *http.Request) error { return put(w, r, 0) })
	handle(r, "PUT", res.path+"/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return put(w, r, id)
	})
	handle(r, "DELETE", res.path+"/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		ctx := r.Context()
		if err := a.tx(ctx, func(tx *sql.Tx) error {
			old, err := networkGet(ctx, tx, res, id)
			if err != nil {
				return err
			}
			if res.guard != nil {
				if err := res.guard(ctx, tx, old); err != nil {
					return err
				}
			}
			for _, q := range res.remove {
				if _, err := tx.ExecContext(ctx, q, id); err != nil {
					return err
				}
			}
			name, member := res.label(old)
			return audit(ctx, tx, "delete", res.entity, id, member, name, old, nil)
		}); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

// networkExists checks a chosen record, so a stale form names the field
// instead of failing on a foreign key.
func networkExists(ctx context.Context, tx *sql.Tx, c check, field, table string, id int64) error {
	if id == 0 {
		c[field] = "required"
		return nil
	}
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM `+table+` WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		c[field] = "gone"
		return nil
	}
	return err
}

func networkOneOf(c check, field, v string, required bool, allowed ...string) {
	switch {
	case v == "" && required:
		c[field] = "required"
	case v != "" && !slices.Contains(allowed, v):
		c[field] = "choice"
	}
}

func networkRange(c check, field string, v *int64, low, high int64) {
	if v != nil && (*v < low || *v > high) {
		c[field] = "range"
	}
}

var networkHostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// hostname accepts a DNS name or an address and stores the canonical form.
func networkHostname(c check, field string, v *string, required bool) {
	c.text(field, v, required, 253)
	if *v == "" || c[field] != "" {
		return
	}
	if ip, err := netip.ParseAddr(*v); err == nil && ip.Zone() == "" {
		*v = ip.Unmap().String()
		return
	}
	*v = strings.ToLower(strings.TrimSuffix(*v, "."))
	labels := strings.Split(*v, ".")
	for _, l := range labels {
		if !networkHostLabel.MatchString(l) {
			c[field] = "hostname"
		}
	}
	if last := labels[len(labels)-1]; strings.Trim(last, "0123456789") == "" {
		c[field] = "hostname" // a mistyped address such as 192.0.2.300
	}
}

func networkAddress(c check, field string, v *string, family int) {
	c.text(field, v, false, 64)
	if *v == "" {
		return
	}
	ip, err := netip.ParseAddr(*v)
	if err != nil || ip.Zone() != "" || ip.Is4() != (family == 4) || ip.Is4In6() || ip.IsUnspecified() || ip.IsMulticast() {
		c[field] = fmt.Sprintf("ipv%d", family)
		return
	}
	*v = ip.String()
}

func networkMAC(c check, field string, v *string) {
	c.text(field, v, false, 17)
	hex := strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(*v))
	if hex != "" && (len(hex) != 12 || strings.Trim(hex, "0123456789abcdef") != "") {
		c[field] = "mac"
		return
	}
	*v = hex
}

// networkNatural orders Ethernet2 before Ethernet10.
func networkNatural(a, b string) int {
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	run := func(s string) (string, string) {
		n := 0
		for n < len(s) && digit(s[n]) {
			n++
		}
		return s[:n], s[n:]
	}
	x, y := a, b
	for x != "" && y != "" {
		if digit(x[0]) && digit(y[0]) {
			var p, q string
			p, x = run(x)
			q, y = run(y)
			p, q = strings.TrimLeft(p, "0"), strings.TrimLeft(q, "0")
			if len(p) != len(q) {
				return len(p) - len(q)
			}
			if d := strings.Compare(p, q); d != 0 {
				return d
			}
			continue
		}
		p, q := strings.ToLower(x[:1]), strings.ToLower(y[:1])
		if p != q {
			return strings.Compare(p, q)
		}
		x, y = x[1:], y[1:]
	}
	if d := len(x) - len(y); d != 0 {
		return d
	}
	return strings.Compare(a, b)
}

func init() { sqlite.MustRegisterCollationUtf8("network_natural", networkNatural) }

// networkOptions fills the selection lists of this module's forms.
func (a *API) networkOptions(w http.ResponseWriter, r *http.Request) error {
	type option struct {
		ID    int64  `json:"id"`
		Label string `json:"label"`
		Group string `json:"group,omitempty"`
		// For members: what stands beside the name, and what else finds it.
		Detail string `json:"detail,omitempty"`
		Words  string `json:"words,omitempty"`
	}
	out := map[string]any{}
	for name, q := range map[string]string{
		"infrastructures": `SELECT id, name, '', '', '' FROM infrastructures ORDER BY is_primary DESC, name COLLATE NOCASE`,
		"facilities":      `SELECT id, name, '', '', '' FROM facilities ORDER BY name COLLATE NOCASE`,
		"racks":           `SELECT r.id, r.name, f.name, '', '' FROM racks r JOIN facilities f ON f.id = r.facility_id ORDER BY f.name COLLATE NOCASE, f.id, r.name COLLATE network_natural`,
		"vendors":         `SELECT id, name, '', '', '' FROM vendors ORDER BY name`,
		"consoleServers":  `SELECT id, name, '', '', '' FROM console_servers ORDER BY name COLLATE network_natural`,
		"members":         `SELECT id, display_name, '', coalesce('AS' || asn, ''), coalesce(short_name, '') FROM members ORDER BY display_name COLLATE NOCASE`,
	} {
		rs, err := a.DB.QueryContext(r.Context(), q)
		list, err := collect(rs, err, func(rs *sql.Rows, o *option) error { return rs.Scan(&o.ID, &o.Label, &o.Group, &o.Detail, &o.Words) })
		if err != nil {
			return err
		}
		out[name] = list
	}
	// Where the exchange is, or the only country it has a building in.
	at, err := settings.ReadExchange(r.Context(), a.DB)
	if err != nil {
		return err
	}
	if at.Country == "" {
		if err := a.DB.QueryRowContext(r.Context(), `SELECT CASE count(DISTINCT nullif(country,'')) WHEN 1 THEN max(country) ELSE '' END FROM facilities`).Scan(&at.Country); err != nil {
			return err
		}
	}
	out["country"] = at.Country
	return httpx.JSON(w, 200, out)
}
