package api

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/oui"
)

// portsMACHolder finds who uses a MAC address on a VLAN.
func portsMACHolder(ctx context.Context, q portsQuerier, vlan int64, mac string) (b Blocker, found bool, err error) {
	b.Kind = "port"
	err = q.QueryRowContext(ctx, `SELECT p.id, m.display_name FROM port_macs pm JOIN port_vlans pv ON pv.id = pm.port_vlan_id JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id WHERE pm.vlan_id = ? AND pm.mac = ?`, vlan, mac).Scan(&b.ID, &b.Label)
	if errors.Is(err, sql.ErrNoRows) {
		return b, false, nil
	}
	return b, err == nil, err
}

// portsMACChange checks who may touch the MAC addresses of one attachment and
// runs fn. Members need the setting; the limits bind only them.
func (a *API) portsMACChange(ctx context.Context, port, attachment int64, fn func(tx *sql.Tx, v *PortVLAN, set PortSettings, member bool) error) (Port, error) {
	var out Port
	who := identity.From(ctx)
	err := a.tx(ctx, func(tx *sql.Tx) error {
		set, err := portsSettings(ctx, tx)
		if err != nil {
			return err
		}
		member := who.Role != identity.Operator
		if member && set.MemberMACs == "off" {
			return &httpx.Error{Status: 404, Code: "macs_off", Message: "The exchange does not let members change MAC addresses"}
		}
		if member && !set.memberMACs(who.Role) {
			return errPortsForbidden
		}
		if _, err := portsOwn(ctx, tx, port); err != nil {
			return err
		}
		before, err := portsLoad(ctx, tx, port)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(before.VLANs, func(v PortVLAN) bool { return v.ID == attachment })
		if i < 0 {
			return httpx.NotFound("VLAN on this port")
		}
		if err := fn(tx, &before.VLANs[i], set, member); err != nil {
			return err
		}
		if out, err = portsLoad(ctx, tx, port); err != nil {
			return err
		}
		if err := portsLog(ctx, tx, "update", &before, &out, nil); err != nil {
			return err
		}
		if err := a.postMACs(ctx, tx, before, out); err != nil {
			return err
		}
		portsHide(&out, who, set)
		return nil
	})
	if err == nil {
		a.post().Soon()
	}
	return out, err
}

func (a *API) portsAddMAC(ctx context.Context, port, attachment int64, text string) (Port, string, error) {
	mac, code := portsMAC(text)
	if strings.TrimSpace(text) == "" {
		code = "required"
	}
	if code != "" {
		return Port{}, "", portsField("mac", code)
	}
	out, err := a.portsMACChange(ctx, port, attachment, func(tx *sql.Tx, v *PortVLAN, set PortSettings, member bool) error {
		holder, held, err := portsMACHolder(ctx, tx, v.VLANID, mac)
		if err != nil {
			return err
		}
		if held {
			if member && holder.ID != port {
				return portsField("mac", "taken") // do not say who, that is not theirs to know
			}
			return portsField("mac", "taken", holder)
		}
		if member && len(v.MACs) >= set.MaxMACs {
			return portsRefuse("mac_limit", "This port has the most MAC addresses it may have")
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO port_macs (port_vlan_id, vlan_id, mac) VALUES (?,?,?)`, v.ID, v.VLANID, mac)
		return err
	})
	return out, mac, err
}

func (a *API) portsDropMAC(ctx context.Context, port, attachment, id int64) (Port, error) {
	return a.portsMACChange(ctx, port, attachment, func(tx *sql.Tx, v *PortVLAN, set PortSettings, member bool) error {
		if !slices.ContainsFunc(v.MACs, func(m PortMAC) bool { return m.ID == id }) {
			return httpx.NotFound("MAC address")
		}
		if member && len(v.MACs) <= set.MinMACs {
			return portsRefuse("mac_minimum", "Add the new MAC address before you remove this one")
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM port_macs WHERE id = ?`, id)
		return err
	})
}

func (a *API) portsMACAdd(w http.ResponseWriter, r *http.Request) error {
	port, err := idParam(r)
	if err != nil {
		return err
	}
	sub, err := portsParam(r, "sub")
	if err != nil {
		return err
	}
	var in struct {
		MAC string `json:"mac"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	out, _, err := a.portsAddMAC(r.Context(), port, sub, in.MAC)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) portsMACRemove(w http.ResponseWriter, r *http.Request) error {
	var ids [3]int64
	for i, name := range []string{"id", "sub", "mac"} {
		var err error
		if ids[i], err = portsParam(r, name); err != nil {
			return err
		}
	}
	out, err := a.portsDropMAC(r.Context(), ids[0], ids[1], ids[2])
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// portsReveal shows a stored MD5 key once. It is a write, because it leaves an
// audit entry saying who looked.
func (a *API) portsReveal(w http.ResponseWriter, r *http.Request) error {
	port, err := idParam(r)
	if err != nil {
		return err
	}
	sub, err := portsParam(r, "sub")
	if err != nil {
		return err
	}
	var in struct {
		Family int `json:"family"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Family != 4 && in.Family != 6 {
		return portsField("family", "choice")
	}
	ctx := r.Context()
	var key string
	err = a.tx(ctx, func(tx *sql.Tx) error {
		member, err := portsOwn(ctx, tx, port)
		if err != nil {
			return err
		}
		var sealed sql.NullString
		var name string
		err = tx.QueryRowContext(ctx, `SELECT CASE ? WHEN 4 THEN pv.ipv4_md5_enc ELSE pv.ipv6_md5_enc END, m.display_name || ': ' || v.name FROM port_vlans pv JOIN vlans v ON v.id = pv.vlan_id JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id WHERE pv.id = ? AND pv.port_id = ?`, in.Family, sub, port).Scan(&sealed, &name)
		if errors.Is(err, sql.ErrNoRows) {
			return httpx.NotFound("VLAN on this port")
		}
		if err != nil {
			return err
		}
		if key, err = a.Box.Open(portsMD5Place(sub, in.Family), sealed.String); err != nil {
			return err
		}
		return audit(ctx, tx, "reveal", "port", port, member, name+" IPv"+strconv.Itoa(in.Family), nil, nil)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]string{"md5": key})
}

// MACRow is one MAC address seen or configured somewhere on the exchange.
type MACRow struct {
	ID         int64  `json:"id"` // row number, stable within one reply
	MAC        string `json:"mac"`
	Vendor     string `json:"vendor"`
	Configured bool   `json:"configured"`
	Seen       bool   `json:"seen"`
	FirstSeen  string `json:"firstSeen"`
	LastSeen   string `json:"lastSeen"`
	PortID     int64  `json:"portId"`
	MemberID   int64  `json:"memberId"`
	Member     string `json:"member"`
	Links      string `json:"links"`
	SwitchID   int64  `json:"switchId"` // of the first link, 0 without one
	VLANID     int64  `json:"vlanId"`
	VLAN       string `json:"vlan"`
	IPv4       string `json:"ipv4"`
	IPv6       string `json:"ipv6"`
}

// portsMACList puts configured and learned addresses in one table, so that a
// difference between them is visible.
func (a *API) portsMACList(w http.ResponseWriter, r *http.Request) error {
	list := parseList(r, map[string]string{"mac": "x.mac", "member": "m.display_name COLLATE NOCASE", "seen": "x.last_seen", "vlan": "v.tag"}, "mac")
	const all = `(SELECT port_id, vlan_id, mac, max(conf) AS conf, max(seen) AS seen, max(first_seen) AS first_seen, max(last_seen) AS last_seen, max(attachment) AS attachment FROM (
			SELECT pv.port_id, pm.vlan_id, pm.mac, 1 AS conf, 0 AS seen, '' AS first_seen, '' AS last_seen, pv.id AS attachment FROM port_macs pm JOIN port_vlans pv ON pv.id = pm.port_vlan_id
			UNION ALL SELECT port_id, vlan_id, mac, 0, 1, first_seen, last_seen, NULL FROM learned_macs) GROUP BY port_id, vlan_id, mac)`
	where := ` WHERE 1 = 1`
	var args []any
	switch r.URL.Query().Get("source") {
	case "configured":
		where += ` AND x.conf = 1`
	case "learned":
		where += ` AND x.seen = 1`
	case "unexpected":
		where += ` AND x.seen = 1 AND x.conf = 0`
	case "unseen":
		where += ` AND x.seen = 0`
	}
	if id := portsInt(r, "vlan"); id > 0 {
		where += ` AND x.vlan_id = ?`
		args = append(args, id)
	}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		mac := portsHex(q)
		if mac == "" {
			mac = "none" // cannot match a stored address
		}
		where += ` AND (x.mac LIKE ? OR m.display_name LIKE ? ESCAPE '\' OR EXISTS (SELECT 1 FROM oui o WHERE o.prefix = substr(x.mac,1,6) AND o.organisation LIKE ? ESCAPE '\'))`
		args = append(args, "%"+mac+"%", list.Search, list.Search)
	}
	from := ` FROM ` + all + ` x JOIN ports p ON p.id = x.port_id JOIN members m ON m.id = p.member_id JOIN vlans v ON v.id = x.vlan_id` + where
	page := Page[MACRow]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+from, args...).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT x.mac, `+portsVendor("x.mac")+`, x.conf, x.seen, x.first_seen, x.last_seen, p.id, m.id, m.display_name, v.id, v.name,
		coalesce((SELECT sp.switch_id FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id WHERE l.port_id = p.id ORDER BY l.id LIMIT 1),0),
		coalesce((SELECT group_concat(s.name || ' ' || coalesce(nullif(sp.if_name,''), sp.name), ', ' ORDER BY l.id) FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.port_id = p.id),''),
		coalesce((SELECT a.address FROM port_vlans pv JOIN ip_addresses a ON a.id = pv.ipv4_id WHERE pv.port_id = p.id AND pv.vlan_id = v.id ORDER BY pv.id = x.attachment DESC LIMIT 1),''),
		coalesce((SELECT a.address FROM port_vlans pv JOIN ip_addresses a ON a.id = pv.ipv6_id WHERE pv.port_id = p.id AND pv.vlan_id = v.id ORDER BY pv.id = x.attachment DESC LIMIT 1),'')`+from+
		` ORDER BY `+list.Order+`, x.mac, x.port_id, x.vlan_id LIMIT ? OFFSET ?`, append(args, list.Limit, list.Offset)...)
	page.Items, err = collect(rs, err, func(rs *sql.Rows, m *MACRow) error {
		return rs.Scan(&m.MAC, &m.Vendor, &m.Configured, &m.Seen, &m.FirstSeen, &m.LastSeen, &m.PortID, &m.MemberID, &m.Member, &m.VLANID, &m.VLAN, &m.SwitchID, &m.Links, &m.IPv4, &m.IPv6)
	})
	if err != nil {
		return err
	}
	for i := range page.Items {
		page.Items[i].ID = int64(list.Offset + i + 1)
	}
	return httpx.JSON(w, 200, page)
}

// portsOUISource is where a refresh downloads the vendor list.
var portsOUISource = oui.Source

type portsOUIInfo struct {
	Prefixes  int    `json:"prefixes"`
	UpdatedAt string `json:"updatedAt"`
	Download  bool   `json:"download"` // whether the port rules let this server fetch it
}

func portsOUIInfoOf(ctx context.Context, q portsQuerier) (i portsOUIInfo, err error) {
	err = q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM oui), coalesce((SELECT json_extract(value, '$') FROM settings WHERE key = 'oui.updated'),'')`).Scan(&i.Prefixes, &i.UpdatedAt)
	if err != nil {
		return i, err
	}
	set, err := portsSettings(ctx, q)
	i.Download = set.VendorDownload
	return i, err
}

func (a *API) portsOUIStatus(w http.ResponseWriter, r *http.Request) error {
	i, err := portsOUIInfoOf(r.Context(), a.DB)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, i)
}

func (a *API) portsStoreOUI(w http.ResponseWriter, r *http.Request, list map[string]string) error {
	ctx := r.Context()
	var out portsOUIInfo
	err := a.tx(ctx, func(tx *sql.Tx) error {
		before, err := portsOUIInfoOf(ctx, tx)
		if err != nil {
			return err
		}
		if err := oui.Save(ctx, tx, list, r.URL.Query().Get("replace") == "1"); err != nil {
			return err
		}
		if out, err = portsOUIInfoOf(ctx, tx); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "oui", 0, 0, strconv.Itoa(len(list)), before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) portsOUIUpload(w http.ResponseWriter, r *http.Request) error {
	list, err := oui.Parse(http.MaxBytesReader(w, r.Body, oui.MaxSize))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return &httpx.Error{Status: 413, Code: "too_large", Message: "Request body is too large"}
	}
	if err != nil {
		return &httpx.Error{Status: 422, Code: "bad_oui_file", Message: "This is not a vendor list from the IEEE"}
	}
	return a.portsStoreOUI(w, r, list)
}

func (a *API) portsOUIRefresh(w http.ResponseWriter, r *http.Request) error {
	_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, 1024))
	// The same rule as for the weekly job. Uploading a file always works.
	if s, err := portsSettings(r.Context(), a.DB); err != nil {
		return err
	} else if !s.VendorDownload {
		return &httpx.Error{Status: 409, Code: "oui_off", Message: "The port rules do not allow this server to download the vendor list"}
	}
	list, err := oui.Fetch(r.Context(), portsOUISource)
	if err != nil {
		return &httpx.Error{Status: 502, Code: "oui_unreachable", Message: "The vendor list could not be downloaded. The stored list is unchanged"}
	}
	return a.portsStoreOUI(w, r, list)
}

func (a *API) portsOUILookup(w http.ResponseWriter, r *http.Request) error {
	mac := portsHex(chi.URLParam(r, "mac"))
	if len(mac) < 6 || len(mac) > 12 {
		return portsField("mac", "mac")
	}
	var vendor string
	if err := a.DB.QueryRowContext(r.Context(), `SELECT `+portsVendor("x.mac")+` FROM (SELECT ? AS mac) x`, mac).Scan(&vendor); err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"mac": mac, "vendor": vendor, "multicast": strings.IndexByte("13579bdf", mac[1]) >= 0})
}

func portsSflow(ctx context.Context, q portsQuerier, where string, args ...any) ([]SflowTarget, error) {
	rs, err := q.QueryContext(ctx, `SELECT t.id, t.port_id, m.display_name, t.ip, t.udp_port FROM sflow_targets t JOIN ports p ON p.id = t.port_id JOIN members m ON m.id = p.member_id `+where+` ORDER BY m.display_name COLLATE NOCASE, t.id`, args...)
	return collect(rs, err, func(rs *sql.Rows, t *SflowTarget) error {
		return rs.Scan(&t.ID, &t.PortID, &t.Member, &t.IP, &t.UDPPort)
	})
}

func (a *API) portsListSflow(w http.ResponseWriter, r *http.Request) error {
	list := parseList(r, map[string]string{"member": "m.display_name"}, "member")
	all, err := portsSflow(r.Context(), a.DB, `WHERE m.display_name LIKE ?1 ESCAPE '\' OR t.ip LIKE ?1 ESCAPE '\'`, list.Search)
	if err != nil {
		return err
	}
	page := Page[SflowTarget]{Total: len(all)}
	page.Items = all[min(list.Offset, len(all)):min(list.Offset+list.Limit, len(all))]
	return httpx.JSON(w, 200, page)
}

func (a *API) portsSaveSflow(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		IP      string `json:"ip"`
		UDPPort int    `json:"udpPort"`
		Version int64  `json:"version"` // of the port, when a target is changed
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var sub int64
	if chi.URLParam(r, "sub") != "" {
		var err error
		if sub, err = portsParam(r, "sub"); err != nil {
			return err
		}
	}
	ctx, prob := r.Context(), &portsProblems{check: check{}}
	addr, err := portsUnicast(in.IP)
	if err != nil {
		prob.add("ip", "ip")
	}
	if in.UDPPort < 1 || in.UDPPort > 65535 {
		prob.add("udpPort", "range")
	}
	if err := prob.err(); err != nil {
		return err
	}
	return a.portsChange(w, r, false, func(tx *sql.Tx, before *Port) (map[string]any, error) {
		if sub != 0 {
			if err := fresh(ctx, tx, "port", before.ID, in.Version, before.Version, before); err != nil {
				return nil, err
			}
		}
		for _, t := range before.Sflow {
			if t.ID != sub && t.IP == addr && t.UDPPort == in.UDPPort {
				return nil, portsField("ip", "taken")
			}
		}
		if sub == 0 {
			_, err := tx.ExecContext(ctx, `INSERT INTO sflow_targets (port_id, ip, udp_port) VALUES (?,?,?)`, before.ID, addr, in.UDPPort)
			return nil, err
		}
		res, err := tx.ExecContext(ctx, `UPDATE sflow_targets SET ip = ?, udp_port = ? WHERE id = ? AND port_id = ?`, addr, in.UDPPort, sub, before.ID)
		return nil, portsOneRow(res, err, "sFlow target")
	})
}

func (a *API) portsDeleteSflow(w http.ResponseWriter, r *http.Request) error {
	sub, err := portsParam(r, "sub")
	if err != nil {
		return err
	}
	return a.portsChange(w, r, false, func(tx *sql.Tx, before *Port) (map[string]any, error) {
		res, err := tx.ExecContext(r.Context(), `DELETE FROM sflow_targets WHERE id = ? AND port_id = ?`, sub, before.ID)
		return nil, portsOneRow(res, err, "sFlow target")
	})
}

func portsOneRow(res sql.Result, err error, what string) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.NotFound(what)
	}
	return nil
}
