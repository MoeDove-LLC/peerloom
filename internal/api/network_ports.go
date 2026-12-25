package api

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/snmp"
)

// networkRoles are the uses of a switch port. The port and core link flows
// set peering, reseller, fanout and core themselves.
var networkRoles = []string{"unset", "peering", "monitor", "core", "other", "management", "fanout", "reseller"}

// NetworkPort is one socket of a switch with whoever is connected to it.
type NetworkPort struct {
	ID           int64            `json:"id"`
	SwitchID     int64            `json:"switchId"`
	Switch       string           `json:"switch"`
	Name         string           `json:"name"`
	Description  string           `json:"description"` // the device's long name when it differs
	Alias        string           `json:"alias"`       // text configured on the device
	IfIndex      *int64           `json:"ifIndex"`     // null for a port added by hand
	Role         string           `json:"role"`
	Active       bool             `json:"active"`
	Missing      bool             `json:"missing"` // the device no longer lists it
	SpeedMbps    *int64           `json:"speedMbps"`
	MTU          *int64           `json:"mtu"`
	MAC          string           `json:"mac"`
	Admin        string           `json:"admin"`
	Oper         string           `json:"oper"`
	LastChangeAt *string          `json:"lastChangeAt"`
	PolledAt     *string          `json:"polledAt"`
	LAG          bool             `json:"lag"` // part of an aggregate on the device
	Optic        snmp.MAU         `json:"optic"`
	HasOptic     bool             `json:"hasOptic"` // false when the device does not say
	Link         *networkPortLink `json:"link"`
	PatchPort    string           `json:"patchPort"` // cross-connect ending here
	Version      int64            `json:"version"`   // see fresh
}

type networkPortLink struct {
	PortID        int64  `json:"portId"`
	MemberID      int64  `json:"memberId"`
	Member        string `json:"member"`
	ASN           *int64 `json:"asn"`
	State         string `json:"state"`
	SpeedMbps     *int64 `json:"speedMbps"`
	Duplex        string `json:"duplex"`
	SpeedMismatch bool   `json:"speedMismatch"` // the port runs at another speed than agreed
}

const networkMismatch = `l.state IN ('connected','quarantine') AND t.oper_state = 1 AND t.speed_mbps IS NOT NULL AND l.speed_mbps IS NOT NULL AND t.speed_mbps <> l.speed_mbps`

const networkPortFrom = `SELECT t.id, t.switch_id, s.name, coalesce(t.if_name, t.name), t.name, coalesce(t.if_alias,''), t.if_index, t.role, t.active, t.missing, t.speed_mbps, t.mtu, coalesce(t.mac,''),
	coalesce(t.admin_state,0), coalesce(t.oper_state,0), t.last_change_at, t.last_polled_at, t.lag_if_index IS NOT NULL, t.mau,
	coalesce(o.id,0), coalesce(m.id,0), coalesce(m.display_name,''), m.asn, coalesce(l.state,''), l.speed_mbps, coalesce(l.duplex,''), coalesce(` + networkMismatch + `, 0), coalesce(pp.name || ' ' || pp.port_prefix || x.number, ''), t.version
	FROM switch_ports t JOIN switches s ON s.id = t.switch_id LEFT JOIN port_links l ON l.switch_port_id = t.id LEFT JOIN ports o ON o.id = l.port_id LEFT JOIN members m ON m.id = o.member_id
	LEFT JOIN patch_ports x ON x.switch_port_id = t.id LEFT JOIN patch_panels pp ON pp.id = x.panel_id`

func networkScanPort(rs *sql.Rows, p *NetworkPort) error {
	var admin, oper int
	var mau []byte
	var l networkPortLink
	if err := rs.Scan(&p.ID, &p.SwitchID, &p.Switch, &p.Name, &p.Description, &p.Alias, &p.IfIndex, &p.Role, &p.Active, &p.Missing, &p.SpeedMbps, &p.MTU, &p.MAC, &admin, &oper, &p.LastChangeAt, &p.PolledAt, &p.LAG, &mau,
		&l.PortID, &l.MemberID, &l.Member, &l.ASN, &l.State, &l.SpeedMbps, &l.Duplex, &l.SpeedMismatch, &p.PatchPort, &p.Version); err != nil {
		return err
	}
	if p.Description == p.Name {
		p.Description = ""
	}
	if l.PortID != 0 {
		p.Link = &l
	}
	name := func(names []string, n int) string {
		if n > 0 && n < len(names) {
			return names[n]
		}
		return ""
	}
	p.Admin, p.Oper, p.HasOptic = name(snmp.AdminStates, admin), name(snmp.OperStates, oper), len(mau) > 2
	return json.Unmarshal(mau, &p.Optic)
}

const networkPortSearch = `(t.name LIKE ?1 ESCAPE '\' OR t.if_name LIKE ?1 ESCAPE '\' OR t.if_alias LIKE ?1 ESCAPE '\' OR m.display_name LIKE ?1 ESCAPE '\')`

var networkPortSorts = map[string]string{
	"name": "coalesce(t.if_name, t.name) COLLATE network_natural", "ifIndex": "t.if_index", "role": "t.role, coalesce(t.if_name, t.name) COLLATE network_natural",
	"speed": "t.speed_mbps", "member": "m.display_name IS NULL, m.display_name COLLATE NOCASE", "change": "t.last_change_at", "switch": "s.name COLLATE network_natural, t.name COLLATE network_natural",
}

// networkPortWhere applies the filters every port list understands.
func networkPortWhere(r *http.Request, where string, args []any) (string, []any) {
	where, args = networkWhere(r, where, args, map[string]string{"role": "t.role = ?"})
	for key, conditions := range map[string]map[string]string{
		"link":  {"up": "t.oper_state = 1", "down": "coalesce(t.oper_state,0) <> 1"},
		"use":   {"used": "l.id IS NOT NULL", "free": "l.id IS NULL AND x.id IS NULL AND t.active = 1 AND t.missing = 0"},
		"issue": {"missing": "t.missing = 1", "speed": networkMismatch, "inactive": "t.active = 0"},
	} {
		if c := conditions[r.URL.Query().Get(key)]; c != "" {
			where += " AND " + c
		}
	}
	return where, args
}

func (a *API) networkPortRoutes(r chi.Router) {
	handle(r, "GET", "/switches/{id}/ports", a.networkListPorts)
	handle(r, "GET", "/switches/{id}/ports.csv", a.networkPortReport)
	handle(r, "POST", "/switches/{id}/ports", a.networkAddPorts)
	handle(r, "POST", "/switches/{id}/ports/change", a.networkChangePorts)
	handle(r, "POST", "/switches/{id}/ports/delete", a.networkDeletePorts)
	handle(r, "PUT", "/switch-ports/{id}", a.networkSavePort)
}

func (a *API) networkListPorts(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if _, err := networkGetSwitch(r.Context(), a.DB, id); err != nil {
		return err
	}
	q := parseList(r, networkPortSorts, "name")
	where, args := networkPortWhere(r, networkPortSearch+` AND t.switch_id = ?2`, []any{q.Search, id})
	page, err := networkList(r.Context(), a.DB, networkPortFrom, where, q.Order, args, q.Limit, q.Offset, networkScanPort)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

// networkPortReport lists every port of a switch as CSV, with the member.
func (a *API) networkPortReport(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	s, err := networkGetSwitch(r.Context(), a.DB, id)
	if err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), networkPortFrom+` WHERE t.switch_id = ? ORDER BY `+networkPortSorts["name"]+`, t.id`, id)
	ports, err := collect(rs, err, networkScanPort)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-ports.csv"`, networkFileName(s.Name)))
	out := csv.NewWriter(w)
	_ = out.Write([]string{"switch", "port", "alias", "role", "active", "on_device", "admin", "oper", "speed_mbps", "optic", "member", "asn", "state", "agreed_speed_mbps", "duplex", "patch_port"})
	num := func(n *int64) string {
		if n == nil {
			return ""
		}
		return strconv.FormatInt(*n, 10)
	}
	yes := map[bool]string{true: "yes", false: "no"}
	for _, p := range ports {
		l := networkPortLink{}
		if p.Link != nil {
			l = *p.Link
		}
		row := []string{p.Switch, p.Name, p.Alias, p.Role, yes[p.Active], yes[!p.Missing], p.Admin, p.Oper, num(p.SpeedMbps), p.Optic.Type, l.Member, num(l.ASN), l.State, num(l.SpeedMbps), l.Duplex, p.PatchPort}
		for i, v := range row {
			if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
				row[i] = "'" + v // a spreadsheet would run it as a formula
			}
		}
		_ = out.Write(row)
	}
	out.Flush()
	return nil // the status line is out already; a broken connection has nobody to tell
}

func networkFileName(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-", r) {
			return r
		}
		return '_'
	}, s)
}

const networkMaxNewPorts = 256

// networkAddPorts records ports by hand, for a device without SNMP. Polling
// later adopts a port with the same name instead of adding it again.
func (a *API) networkAddPorts(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Ports []struct {
			Name string `json:"name"`
			Role string `json:"role"`
		} `json:"ports"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	if len(in.Ports) == 0 {
		c["ports"] = "required"
	} else if len(in.Ports) > networkMaxNewPorts {
		c["ports"] = "too_many"
	}
	ctx := r.Context()
	names := []string{}
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		s, err := networkGetSwitch(ctx, tx, id)
		if err != nil {
			return err
		}
		have, err := networkPortNames(ctx, tx, id)
		if err != nil {
			return err
		}
		for i := range in.Ports {
			p, field := &in.Ports[i], fmt.Sprintf("ports.%d", i)
			if p.Role == "" {
				p.Role = "unset"
			}
			c.line(field, &p.Name, true, 255)
			networkOneOf(c, field+".role", p.Role, true, networkRoles...)
			if key := strings.ToLower(p.Name); c[field] == "" && have[key] {
				c[field] = "taken"
			} else {
				have[key] = true
			}
			names = append(names, p.Name)
		}
		if err := c.err(); err != nil {
			return err
		}
		for _, p := range in.Ports {
			if _, err := tx.ExecContext(ctx, `INSERT INTO switch_ports (switch_id, name, role) VALUES (?,?,?)`, id, p.Name, p.Role); err != nil {
				return err
			}
		}
		return audit(ctx, tx, "create", "switch_port", id, 0, fmt.Sprintf("%s: %d ports added", s.Name, len(names)), nil, map[string]any{"count": len(names), "names": names})
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]int{"added": len(names)})
}

func networkPortNames(ctx context.Context, tx *sql.Tx, switchID int64) (map[string]bool, error) {
	rs, err := tx.QueryContext(ctx, `SELECT lower(name) FROM switch_ports WHERE switch_id = ?1 UNION SELECT lower(if_name) FROM switch_ports WHERE switch_id = ?1 AND if_name IS NOT NULL`, switchID)
	list, err := collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) })
	out := map[string]bool{}
	for _, n := range list {
		out[n] = true
	}
	return out, err
}

func networkGetPort(ctx context.Context, q networkQuerier, id int64) (NetworkPort, error) {
	return networkGet(ctx, q, networkResource[NetworkPort]{from: networkPortFrom, scan: networkScanPort}, id)
}

// networkSavePort edits what belongs to people. The rest follows the device.
func (a *API) networkSavePort(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Name    string `json:"name"`
		Role    string `json:"role"`
		Active  bool   `json:"active"`
		Confirm bool   `json:"confirm"`
		Version int64  `json:"version"` // see fresh
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var out NetworkPort
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		old, err := networkGetPort(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := fresh(ctx, tx, "switch_port", id, in.Version, old.Version, old); err != nil {
			return err
		}
		c := check{}
		if in.Name = strings.TrimSpace(in.Name); in.Name != old.Name {
			c.line("name", &in.Name, true, 255)
		}
		networkOneOf(c, "role", in.Role, true, networkRoles...)
		if c["name"] == "" && in.Name != old.Name {
			if old.IfIndex != nil {
				c["name"] = "from_device" // the next poll would put it back
			} else if have, err := networkPortNames(ctx, tx, old.SwitchID); err != nil {
				return err
			} else if have[strings.ToLower(in.Name)] && !strings.EqualFold(in.Name, old.Name) {
				c["name"] = "taken"
			}
		}
		if err := c.err(); err != nil {
			return err
		}
		if !in.Confirm {
			if err := networkPortWarnings(ctx, tx, []int64{id}, in.Role, &in.Active); err != nil {
				return err
			}
		}
		if old.IfIndex == nil && in.Name != old.Name {
			if _, err := tx.ExecContext(ctx, `UPDATE switch_ports SET name = ?, if_name = NULL WHERE id = ?`, in.Name, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE switch_ports SET role = ?, active = ? WHERE id = ?`, in.Role, in.Active, id); err != nil {
			return err
		}
		if out, err = networkGetPort(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "switch_port", id, 0, out.Switch+" "+out.Name, old, out)
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// networkChosen reads the ports named in a bulk request. Every one must be on
// the switch in the path, so a stale page cannot change another switch.
func networkChosen(ctx context.Context, tx *sql.Tx, switchID int64, ids []int64) error {
	c := check{}
	slices.Sort(ids)
	if len(ids) == 0 {
		c["ids"] = "required"
	} else if len(ids) > 5000 || len(slices.Compact(slices.Clone(ids))) != len(ids) {
		c["ids"] = "choice"
	}
	if err := c.err(); err != nil {
		return err
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM switch_ports WHERE switch_id = ? AND id IN (SELECT value FROM json_each(?))`, switchID, string(list)).Scan(&n); err != nil {
		return err
	}
	if n != len(ids) {
		return httpx.NotFound("Port")
	}
	return nil
}

// networkPortWarnings asks for confirmation before ports in use get a role that
// does not fit their link, or are taken out of service: the member or the core
// link then vanishes from the switch configuration and from exports.
func networkPortWarnings(ctx context.Context, tx *sql.Tx, ids []int64, role string, active *bool) error {
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	const from = ` FROM switch_ports p JOIN port_links l ON l.switch_port_id = p.id JOIN ports o ON o.id = l.port_id JOIN members m ON m.id = o.member_id
		LEFT JOIN core_links c ON c.link_a_id = l.id OR c.link_b_id = l.id LEFT JOIN core_bundles b ON b.id = c.bundle_id WHERE p.id IN (SELECT value FROM json_each(?1)) AND (?3 = 0 AND p.active = 1 OR ?2 <> '' AND ?2 <> p.role AND `
	warn := []networkWarning{}
	for _, w := range []struct{ code, query string }{
		{"members_connected", `SELECT DISTINCT m.display_name || ' (' || coalesce(p.if_name, p.name) || ')'` + from + `(?2 NOT IN ('peering','reseller','fanout') OR p.role IN ('peering','reseller','fanout'))) AND c.id IS NULL ORDER BY 1 LIMIT 20`},
		{"core_links", `SELECT DISTINCT b.description` + from + `?2 <> 'core') AND c.id IS NOT NULL ORDER BY 1 LIMIT 20`},
	} {
		rs, err := tx.QueryContext(ctx, w.query, string(list), role, active)
		labels, err := collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) })
		if err != nil {
			return err
		}
		if len(labels) > 0 {
			warn = append(warn, networkWarning{w.code, labels})
		}
	}
	return networkConfirm(warn)
}

// networkChangePorts sets the role or the active flag of many ports.
func (a *API) networkChangePorts(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		IDs     []int64 `json:"ids"`
		Role    string  `json:"role"`
		Active  *bool   `json:"active"`
		Confirm bool    `json:"confirm"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	networkOneOf(c, "role", in.Role, in.Active == nil, networkRoles...)
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		s, err := networkGetSwitch(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := networkChosen(ctx, tx, id, in.IDs); err != nil {
			return err
		}
		if !in.Confirm {
			if err := networkPortWarnings(ctx, tx, in.IDs, in.Role, in.Active); err != nil {
				return err
			}
		}
		// The entry keeps what each port was, so a mistake can be put right.
		before, after := map[string]any{}, map[string]any{"count": len(in.IDs), "ids": in.IDs}
		for _, port := range in.IDs {
			old, err := networkGetPort(ctx, tx, port)
			if err != nil {
				return err
			}
			if in.Role != "" {
				before[old.Name+" role"], after[old.Name+" role"] = old.Role, in.Role
			}
			if in.Active != nil {
				before[old.Name+" active"], after[old.Name+" active"] = old.Active, *in.Active
			}
			if _, err := tx.ExecContext(ctx, `UPDATE switch_ports SET role = coalesce(nullif(?,''), role), active = coalesce(?, active) WHERE id = ?`, in.Role, in.Active, port); err != nil {
				return err
			}
		}
		return audit(ctx, tx, "update", "switch_port", id, 0, fmt.Sprintf("%s: %d ports changed", s.Name, len(in.IDs)), before, after)
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]int{"changed": len(in.IDs)})
}

// networkDeletePorts removes the ports nothing depends on and says which ones
// it kept and why.
func (a *API) networkDeletePorts(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	kept, names := []Blocker{}, []string{}
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		s, err := networkGetSwitch(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := networkChosen(ctx, tx, id, in.IDs); err != nil {
			return err
		}
		for _, port := range in.IDs {
			var b Blocker
			rs, err := tx.QueryContext(ctx, networkLinkUsers+`p.id = ?1 UNION ALL `+networkPatchUsers+`p.id = ?1 LIMIT 1`, port)
			found, err := collect(rs, err, func(rs *sql.Rows, b *Blocker) error { return rs.Scan(&b.Kind, &b.ID, &b.Label) })
			if err != nil {
				return err
			}
			if len(found) > 0 {
				b = found[0]
				b.ID = port
				kept = append(kept, b)
				continue
			}
			var name string
			if err := tx.QueryRowContext(ctx, `DELETE FROM switch_ports WHERE id = ? RETURNING name`, port).Scan(&name); err != nil {
				return err
			}
			names = append(names, name)
		}
		if len(names) == 0 {
			return nil
		}
		return audit(ctx, tx, "delete", "switch_port", id, 0, fmt.Sprintf("%s: %d ports deleted", s.Name, len(names)), map[string]any{"count": len(names), "names": names}, nil)
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"deleted": len(names), "kept": kept})
}
