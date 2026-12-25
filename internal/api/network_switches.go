package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/snmp"
)

// NetworkSwitch is a switch as lists and the detail page show it. The SNMP
// community never leaves the server; HasCommunity says that one is stored.
type NetworkSwitch struct {
	ID               int64            `json:"id"`
	Name             string           `json:"name"`
	Hostname         string           `json:"hostname"`
	SNMPPort         int64            `json:"snmpPort"`
	HasCommunity     bool             `json:"hasCommunity"`
	InfrastructureID int64            `json:"infrastructureId"`
	Infrastructure   string           `json:"infrastructure"`
	RackID           int64            `json:"rackId"`
	Rack             string           `json:"rack"`
	FacilityID       int64            `json:"facilityId"`
	Facility         string           `json:"facility"`
	VendorID         int64            `json:"vendorId"`
	Vendor           string           `json:"vendor"`
	IPv4             string           `json:"ipv4"`
	IPv6             string           `json:"ipv6"`
	MAC              string           `json:"mac"`
	Model            string           `json:"model"`
	Active           bool             `json:"active"` // false for a decommissioned switch
	Poll             bool             `json:"poll"`
	ASN              *int64           `json:"asn"`
	LoopbackIP       string           `json:"loopbackIp"`
	LoopbackName     string           `json:"loopbackName"`
	Notes            string           `json:"notes"`
	Version          int64            `json:"version"`          // see fresh
	Status           *networkPollInfo `json:"status,omitempty"` // left out of the audit log
}

// networkPollInfo is what polling found out. People cannot edit it.
type networkPollInfo struct {
	Serial        string   `json:"serial"`
	OS            string   `json:"os"`
	OSVersion     string   `json:"osVersion"`
	OSDate        string   `json:"osDate"`
	PolledAt      *string  `json:"polledAt"`  // last success
	AttemptAt     *string  `json:"attemptAt"` // last try
	Error         string   `json:"error"`     // code of the last failure, empty after a success
	ErrorDetail   string   `json:"errorDetail"`
	SupportsMAU   *bool    `json:"supportsMau"`
	UptimeSeconds *int64   `json:"uptimeSeconds"`
	Ports         int      `json:"ports"`
	PortsUsed     int      `json:"portsUsed"`
	PortsMissing  int      `json:"portsMissing"`
	Issues        []string `json:"issues"`

	uptimeTicks, engineTime *int64
	renumbered, steady      bool
}

const (
	networkStale        = 10 * time.Minute
	networkRebootWindow = time.Hour
)

const networkSwitchFrom = `SELECT t.id, t.name, t.hostname, t.snmp_port, coalesce(t.snmp_community_enc,'') <> '', t.infrastructure_id, i.name, t.rack_id, r.name, f.id, f.name, t.vendor_id, v.name,
	coalesce(t.mgmt_ipv4,''), coalesce(t.mgmt_ipv6,''), coalesce(t.mgmt_mac,''), coalesce(t.model,''), t.active, t.poll, t.asn, coalesce(t.loopback_ip,''), coalesce(t.loopback_name,''), coalesce(t.notes,''),
	coalesce(t.serial,''), coalesce(t.os,''), coalesce(t.os_version,''), coalesce(t.os_date,''), t.last_polled_at, t.last_attempt_at, coalesce(t.last_poll_error,''), t.supports_mau, t.uptime_ticks, t.engine_time, t.index_shift IS NOT NULL,
	(SELECT count(*) FROM switch_ports WHERE switch_id = t.id) AS port_count,
	(SELECT count(*) FROM switch_ports p JOIN port_links l ON l.switch_port_id = p.id WHERE p.switch_id = t.id) AS port_used,
	(SELECT count(*) FROM switch_ports WHERE switch_id = t.id AND missing = 1),
	EXISTS (SELECT 1 FROM switch_ports p JOIN port_links l ON l.switch_port_id = p.id WHERE p.switch_id = t.id AND p.active = 1 AND p.oper_state = 1 AND p.last_change_at < strftime('%Y-%m-%dT%H:%M:%SZ','now','-61 minutes')), t.version
	FROM switches t JOIN infrastructures i ON i.id = t.infrastructure_id JOIN racks r ON r.id = t.rack_id JOIN facilities f ON f.id = r.facility_id JOIN vendors v ON v.id = t.vendor_id`

func networkScanSwitch(rs *sql.Rows, s *NetworkSwitch) error {
	p := &networkPollInfo{}
	var failure string
	s.Status = p
	if err := rs.Scan(&s.ID, &s.Name, &s.Hostname, &s.SNMPPort, &s.HasCommunity, &s.InfrastructureID, &s.Infrastructure, &s.RackID, &s.Rack, &s.FacilityID, &s.Facility, &s.VendorID, &s.Vendor,
		&s.IPv4, &s.IPv6, &s.MAC, &s.Model, &s.Active, &s.Poll, &s.ASN, &s.LoopbackIP, &s.LoopbackName, &s.Notes,
		&p.Serial, &p.OS, &p.OSVersion, &p.OSDate, &p.PolledAt, &p.AttemptAt, &failure, &p.SupportsMAU, &p.uptimeTicks, &p.engineTime, &p.renumbered,
		&p.Ports, &p.PortsUsed, &p.PortsMissing, &p.steady, &s.Version); err != nil {
		return err
	}
	p.Error, p.ErrorDetail, _ = strings.Cut(failure, ": ")
	p.Issues = s.issues(time.Now())
	if s.Active && p.PolledAt != nil {
		p.UptimeSeconds = networkUptime(p, time.Now())
	}
	return nil
}

// networkUptime prefers the engine clock: sysUpTime starts again from zero
// after 497 days.
func networkUptime(p *networkPollInfo, now time.Time) *int64 {
	at, err := time.Parse(time.RFC3339, *p.PolledAt)
	if err != nil || (p.uptimeTicks == nil && p.engineTime == nil) {
		return nil
	}
	var up int64
	if p.uptimeTicks != nil {
		up = *p.uptimeTicks / 100
	}
	if p.engineTime != nil {
		up = max(up, *p.engineTime)
	}
	up += int64(now.Sub(at).Seconds())
	return &up
}

// issues lists what needs attention, as codes.
func (s *NetworkSwitch) issues(now time.Time) []string {
	p, out := s.Status, []string{}
	if !s.Active {
		return out
	}
	if p.renumbered {
		out = append(out, "renumbered")
	}
	if !s.Poll {
		return out
	}
	if !s.HasCommunity {
		out = append(out, "no_community")
	}
	if p.Error != "" {
		out = append(out, "poll_failed")
	}
	if p.PolledAt == nil {
		return append(out, "never_polled")
	}
	if at, err := time.Parse(time.RFC3339, *p.PolledAt); err != nil || now.Sub(at) > networkStale {
		out = append(out, "stale")
	}
	if up := networkUptime(p, now); up != nil && *up < int64(networkRebootWindow.Seconds()) && !p.steady {
		out = append(out, "rebooted") // no port has been up for longer than that either
	}
	return out
}

// networkAttention selects what issues() reports, except recent reboots.
const networkAttention = `t.active = 1 AND (t.index_shift IS NOT NULL OR (t.poll = 1 AND (coalesce(t.snmp_community_enc,'') = '' OR t.last_poll_error IS NOT NULL
	OR t.last_polled_at IS NULL OR t.last_polled_at < strftime('%Y-%m-%dT%H:%M:%SZ','now','-10 minutes'))))`

func networkGetSwitch(ctx context.Context, q networkQuerier, id int64) (NetworkSwitch, error) {
	return networkGet(ctx, q, networkResource[NetworkSwitch]{from: networkSwitchFrom, scan: networkScanSwitch}, id)
}

func (a *API) networkPoller() *snmp.Poller { return &snmp.Poller{DB: a.DB, Box: a.Box} }

func (a *API) networkSwitchRoutes(r chi.Router) {
	handle(r, "GET", "/switches", a.networkListSwitches)
	handle(r, "POST", "/switches", func(w http.ResponseWriter, r *http.Request) error { return a.networkSaveSwitch(w, r, 0) })
	handle(r, "POST", "/switches/probe", a.networkProbe)
	handle(r, "GET", "/switches/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		s, err := networkGetSwitch(r.Context(), a.DB, id)
		if err != nil {
			return err
		}
		shift, err := snmp.PendingShift(r.Context(), a.DB, id)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, struct {
			NetworkSwitch
			Shift *snmp.Shift `json:"shift"`
		}{s, shift})
	})
	handle(r, "PUT", "/switches/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.networkSaveSwitch(w, r, id)
	})
	handle(r, "DELETE", "/switches/{id}", a.networkDeleteSwitch)
	handle(r, "POST", "/switches/{id}/poll", a.networkPollNow)
	handle(r, "POST", "/switches/{id}/remap", a.networkRemap)
}

func (a *API) networkListSwitches(w http.ResponseWriter, r *http.Request) error {
	q := parseList(r, map[string]string{
		"name": "t.name COLLATE network_natural", "place": "f.name COLLATE NOCASE, r.name COLLATE network_natural", "model": "t.model", "polled": "t.last_polled_at", "ports": "port_count",
	}, "name")
	where, args := networkWhere(r, `(t.name LIKE ?1 ESCAPE '\' OR t.hostname LIKE ?1 ESCAPE '\' OR t.model LIKE ?1 ESCAPE '\' OR t.serial LIKE ?1 ESCAPE '\' OR t.mgmt_ipv4 LIKE ?1 ESCAPE '\' OR t.mgmt_ipv6 LIKE ?1 ESCAPE '\')`,
		[]any{q.Search}, map[string]string{"infrastructure": "t.infrastructure_id = ?", "facility": "f.id = ?", "vendor": "t.vendor_id = ?"})
	switch r.URL.Query().Get("state") {
	case "active":
		where += " AND t.active = 1"
	case "inactive":
		where += " AND t.active = 0"
	case "attention":
		where += " AND " + networkAttention
	}
	page, err := networkList(r.Context(), a.DB, networkSwitchFrom, where, q.Order, args, q.Limit, q.Offset, networkScanSwitch)
	if err != nil {
		return err
	}
	var attention int
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM switches t WHERE `+networkAttention).Scan(&attention); err != nil {
		return err
	}
	return httpx.JSON(w, 200, struct {
		Page[NetworkSwitch]
		Attention int `json:"attention"`
	}{page, attention})
}

// networkSwitchInput is the form. Probe carries the sealed result of a
// connection test; host, port, community and all port data then come from it.
type networkSwitchInput struct {
	Name             string  `json:"name"`
	Hostname         string  `json:"hostname"`
	SNMPPort         int64   `json:"snmpPort"`
	Community        *string `json:"community"` // left out keeps the stored one, empty removes it
	InfrastructureID int64   `json:"infrastructureId"`
	RackID           int64   `json:"rackId"`
	VendorID         int64   `json:"vendorId"`
	IPv4             string  `json:"ipv4"`
	IPv6             string  `json:"ipv6"`
	MAC              string  `json:"mac"`
	Model            string  `json:"model"`
	Active           bool    `json:"active"`
	Poll             bool    `json:"poll"`
	ASN              *int64  `json:"asn"`
	LoopbackIP       string  `json:"loopbackIp"`
	LoopbackName     string  `json:"loopbackName"`
	Notes            string  `json:"notes"`
	Version          int64   `json:"version"` // see fresh
	Confirm          bool    `json:"confirm"` // save although there are warnings
	Probe            string  `json:"probe"`
	Roles            []struct {
		IfIndex int64  `json:"ifIndex"`
		Role    string `json:"role"`
	} `json:"roles"`
}

// The configuration feeds address switches by name and accept only these.
var networkSwitchName = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)

func (in *networkSwitchInput) check(c check, oldName string) {
	c.line("name", &in.Name, true, 255)
	if c["name"] == "" && in.Name != oldName && !networkSwitchName.MatchString(in.Name) {
		c["name"] = "switch_name"
	}
	networkHostname(c, "hostname", &in.Hostname, true)
	if in.SNMPPort == 0 {
		in.SNMPPort = 161
	}
	networkRange(c, "snmpPort", &in.SNMPPort, 1, 65535)
	if in.Community != nil {
		networkCommunity(c, in.Community)
	}
	networkAddress(c, "ipv4", &in.IPv4, 4)
	networkAddress(c, "ipv6", &in.IPv6, 6)
	networkAddress(c, "loopbackIp", &in.LoopbackIP, 4)
	networkMAC(c, "mac", &in.MAC)
	networkRange(c, "asn", in.ASN, 1, 4294967295)
	c.line("model", &in.Model, false, 255)
	c.line("loopbackName", &in.LoopbackName, false, 255)
	c.text("notes", &in.Notes, false, 65535)
	for _, p := range in.Roles {
		networkOneOf(c, "roles", p.Role, true, networkRoles...)
	}
}

// form is what an unchanged form of the switch would send.
func (s *NetworkSwitch) form() networkSwitchInput {
	return networkSwitchInput{Name: s.Name, Hostname: s.Hostname, SNMPPort: s.SNMPPort, InfrastructureID: s.InfrastructureID, RackID: s.RackID, VendorID: s.VendorID, IPv4: s.IPv4, IPv6: s.IPv6, MAC: s.MAC, Model: s.Model,
		Active: s.Active, Poll: s.Poll, ASN: s.ASN, LoopbackIP: s.LoopbackIP, LoopbackName: s.LoopbackName, Notes: s.Notes}
}

// networkCommunity does not trim: a space is a legal part of a community.
func networkCommunity(c check, v *string) {
	if len(*v) > 255 {
		c["community"] = "too_long"
	} else if strings.ContainsFunc(*v, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		c["community"] = "characters"
	}
}

type networkWarning struct {
	Code   string   `json:"code"`
	Labels []string `json:"labels"`
}

func networkConfirm(warn []networkWarning) error {
	if len(warn) == 0 {
		return nil
	}
	return &httpx.Error{Status: 409, Code: "network_confirm", Message: "Check the effects of this change and confirm it", Details: warn}
}

// networkSwitchWarnings names effects that are allowed but rarely intended.
func networkSwitchWarnings(ctx context.Context, tx *sql.Tx, id int64, in *networkSwitchInput, old *NetworkSwitch) ([]networkWarning, error) {
	out := []networkWarning{}
	add := func(code, q string, args ...any) error {
		rs, err := tx.QueryContext(ctx, q+" LIMIT 20", args...)
		labels, err := collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) })
		if len(labels) > 0 {
			out = append(out, networkWarning{code, labels})
		}
		return err
	}
	if in.ASN != nil && (old == nil || old.ASN == nil || *old.ASN != *in.ASN) {
		if err := add("asn_shared", `SELECT name FROM switches WHERE asn = ? AND id <> ? ORDER BY name`, *in.ASN, id); err != nil {
			return nil, err
		}
	}
	if old == nil {
		return out, nil
	}
	if old.InfrastructureID != in.InfrastructureID {
		if err := add("vlans_left_behind", `SELECT DISTINCT m.display_name || ' (' || v.name || ')' FROM switch_ports p JOIN port_links l ON l.switch_port_id = p.id JOIN ports o ON o.id = l.port_id JOIN members m ON m.id = o.member_id
			JOIN port_vlans pv ON pv.port_id = o.id JOIN vlans v ON v.id = pv.vlan_id WHERE p.switch_id = ? AND v.infrastructure_id = ? ORDER BY 1`, id, old.InfrastructureID); err != nil {
			return nil, err
		}
	}
	if old.Active && !in.Active {
		if err := add("members_connected", `SELECT DISTINCT m.display_name FROM switch_ports p JOIN port_links l ON l.switch_port_id = p.id JOIN ports o ON o.id = l.port_id JOIN members m ON m.id = o.member_id WHERE p.switch_id = ? ORDER BY 1`, id); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (a *API) networkSaveSwitch(w http.ResponseWriter, r *http.Request, id int64) error {
	var in networkSwitchInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var probe *networkProbed
	if in.Probe != "" && id == 0 {
		p, err := a.networkOpenProbe(in.Probe)
		if err != nil {
			return httpx.Invalid(map[string]string{"probe": "probe_expired"})
		}
		probe, in.Hostname, in.SNMPPort, in.Community = p, p.Host, int64(p.Port), &p.Community
	}
	ctx := r.Context()
	var out NetworkSwitch
	err := a.tx(ctx, func(tx *sql.Tx) error {
		action, before, key := "create", any(nil), any(nil)
		var old *NetworkSwitch
		c, known, was := check{}, check{}, networkSwitchInput{}
		if id != 0 {
			s, err := networkGetSwitch(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "switch", id, in.Version, s.Version, s); err != nil {
				return err
			}
			action, old, key = "update", &s, id
			before = networkAuditSwitch{NetworkSwitch: s}
			in.check(c, s.Name)
			was = s.form()
			was.check(known, s.Name)
			if err := networkHostTaken(ctx, tx, known, was.Hostname, was.SNMPPort, id); err != nil {
				return err
			}
		} else {
			in.check(c, "")
		}
		for field, ref := range map[string]struct {
			table string
			id    int64
		}{"infrastructureId": {"infrastructures", in.InfrastructureID}, "rackId": {"racks", in.RackID}, "vendorId": {"vendors", in.VendorID}} {
			if err := networkExists(ctx, tx, c, field, ref.table, ref.id); err != nil {
				return err
			}
		}
		if err := networkHostTaken(ctx, tx, c, in.Hostname, in.SNMPPort, id); err != nil {
			return err
		}
		if err := c.keep(known, was, in); err != nil {
			return err
		}
		if !in.Confirm {
			warn, err := networkSwitchWarnings(ctx, tx, id, &in, old)
			if err != nil {
				return err
			}
			if err := networkConfirm(warn); err != nil {
				return err
			}
		}
		var saved int64
		err := tx.QueryRowContext(ctx, `INSERT INTO switches (id, infrastructure_id, rack_id, vendor_id, name, hostname, snmp_port, mgmt_ipv4, mgmt_ipv6, mgmt_mac, model, active, poll, asn, loopback_ip, loopback_name, notes)
			VALUES (?1,?2,?3,?4,?5,?6,?7,nullif(?8,''),nullif(?9,''),nullif(?10,''),nullif(?11,''),?12,?13,?14,nullif(?15,''),nullif(?16,''),nullif(?17,''))
			ON CONFLICT (id) DO UPDATE SET infrastructure_id=?2, rack_id=?3, vendor_id=?4, name=?5, hostname=?6, snmp_port=?7, mgmt_ipv4=nullif(?8,''), mgmt_ipv6=nullif(?9,''), mgmt_mac=nullif(?10,''), model=nullif(?11,''),
			active=?12, poll=?13, asn=?14, loopback_ip=nullif(?15,''), loopback_name=nullif(?16,''), notes=nullif(?17,'') RETURNING id`,
			key, in.InfrastructureID, in.RackID, in.VendorID, in.Name, in.Hostname, in.SNMPPort, in.IPv4, in.IPv6, in.MAC, in.Model, in.Active, in.Poll, in.ASN, in.LoopbackIP, in.LoopbackName, in.Notes).Scan(&saved)
		if err != nil {
			return taken(taken(err, "switches.name", "name"), "switches.loopback_ip", "loopbackIp")
		}
		if in.Community != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE switches SET snmp_community_enc = nullif(?,'') WHERE id = ?`, a.Box.Seal(snmp.CommunityPlace(saved), *in.Community), saved); err != nil {
				return err
			}
		}
		if old != nil && (in.Community != nil || old.Hostname != in.Hostname || old.SNMPPort != in.SNMPPort) {
			// The stored failure and any proposed remap describe the old target.
			if _, err := tx.ExecContext(ctx, `UPDATE switches SET last_poll_error = NULL, index_shift = NULL WHERE id = ?`, saved); err != nil {
				return err
			}
		}
		if probe != nil {
			if err := networkStoreProbe(ctx, tx, saved, probe, &in); err != nil {
				return err
			}
		}
		if out, err = networkGetSwitch(ctx, tx, saved); err != nil {
			return err
		}
		after := networkAuditSwitch{NetworkSwitch: out, PortsAdded: 0}
		if in.Community != nil && *in.Community != "" {
			after.Community = "changed"
		}
		if old == nil {
			after.PortsAdded = out.Status.Ports
		}
		return audit(ctx, tx, action, "switch", saved, 0, out.Name, before, after)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// networkAuditSwitch is what the audit log keeps: the fields people edit, and
// that the community was replaced, but never its value.
type networkAuditSwitch struct {
	NetworkSwitch
	Status     *struct{} `json:"status,omitempty"` // hides the polled data
	Community  string    `json:"community,omitempty"`
	PortsAdded int       `json:"portsAdded,omitempty"`
}

// networkHostTaken runs inside the write transaction, which SQLite allows
// only one of at a time, so no other request can slip in between.
func networkHostTaken(ctx context.Context, q networkQuerier, c check, host string, port, except int64) error {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM switches WHERE hostname = ? COLLATE NOCASE AND snmp_port = ? AND id <> ?`, host, port, except).Scan(&n)
	if n > 0 {
		c["hostname"] = "taken"
	}
	return err
}

// networkProbed is the outcome of a connection test. It travels through the
// browser sealed, so saving uses exactly what was tested and nothing has to
// be kept on the server while somebody fills in the form.
type networkProbed struct {
	Host      string
	Port      uint16
	Community string
	Reading   *snmp.Reading
}

const (
	networkProbePlace = "switch:new:probe"
	networkProbeLife  = time.Hour
)

func (a *API) networkSealProbe(p networkProbed) (string, error) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if err := json.NewEncoder(z).Encode(p); err != nil {
		return "", err
	}
	if err := z.Close(); err != nil {
		return "", err
	}
	return a.Box.Seal(networkProbePlace, b.String()), nil
}

func (a *API) networkOpenProbe(token string) (*networkProbed, error) {
	plain, err := a.Box.Open(networkProbePlace, token)
	if err != nil {
		return nil, err
	}
	z, err := gzip.NewReader(strings.NewReader(plain))
	if err != nil {
		return nil, err
	}
	p := &networkProbed{}
	if err := json.NewDecoder(io.LimitReader(z, 64<<20)).Decode(p); err != nil {
		return nil, err
	}
	if p.Reading == nil || time.Since(p.Reading.At) > networkProbeLife {
		return nil, errors.New("probe has expired")
	}
	return p, nil
}

func networkStoreProbe(ctx context.Context, tx *sql.Tx, id int64, p *networkProbed, in *networkSwitchInput) error {
	if err := snmp.Store(ctx, tx, id, p.Reading, &snmp.Result{}); err != nil {
		return err
	}
	if in.Model != "" { // the operator corrected the detected model
		if _, err := tx.ExecContext(ctx, `UPDATE switches SET model = ? WHERE id = ?`, in.Model, id); err != nil {
			return err
		}
	}
	for _, port := range in.Roles {
		if _, err := tx.ExecContext(ctx, `UPDATE switch_ports SET role = ? WHERE switch_id = ? AND if_index = ?`, port.Role, id, port.IfIndex); err != nil {
			return err
		}
	}
	return nil
}

// networkProbe tests a connection and returns everything the review step of
// the wizard shows. Nothing is stored.
func (a *API) networkProbe(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Hostname  string `json:"hostname"`
		SNMPPort  int64  `json:"snmpPort"`
		Community string `json:"community"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.SNMPPort == 0 {
		in.SNMPPort = 161
	}
	c := check{}
	networkHostname(c, "hostname", &in.Hostname, true)
	networkRange(c, "snmpPort", &in.SNMPPort, 1, 65535)
	if networkCommunity(c, &in.Community); in.Community == "" {
		c["community"] = "required"
	}
	if err := networkHostTaken(r.Context(), a.DB, c, in.Hostname, in.SNMPPort, 0); err != nil {
		return err
	}
	if err := c.err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	types, err := snmp.InterfaceTypes(ctx, a.DB)
	if err != nil {
		return err
	}
	reading, err := snmp.Read(ctx, snmp.Target{Host: in.Hostname, Port: uint16(in.SNMPPort), Community: in.Community, Timeout: 2 * time.Second, Retries: 1, Types: types})
	if err != nil {
		return networkSNMPError(err)
	}
	token, err := a.networkSealProbe(networkProbed{in.Hostname, uint16(in.SNMPPort), in.Community, reading})
	if err != nil {
		return err
	}
	type port struct {
		IfIndex   int64  `json:"ifIndex"`
		Name      string `json:"name"`
		Alias     string `json:"alias"`
		SpeedMbps int64  `json:"speedMbps"`
		Up        bool   `json:"up"`
		Optic     string `json:"optic"`
		Role      string `json:"role"` // a suggestion
	}
	out := struct {
		Token    string      `json:"token"`
		Device   snmp.Device `json:"device"`
		Name     string      `json:"name"`
		VendorID int64       `json:"vendorId"` // 0 when the vendor is not in the list
		IPv4     string      `json:"ipv4"`
		IPv6     string      `json:"ipv6"`
		Ports    []port      `json:"ports"`
	}{Token: token, Device: reading.Device, Ports: []port{}}
	if addrs, err := snmp.Resolve(ctx, in.Hostname); err == nil {
		for _, ip := range addrs {
			if ip.Is4() && out.IPv4 == "" {
				out.IPv4 = ip.String()
			} else if ip.Is6() && out.IPv6 == "" {
				out.IPv6 = ip.String()
			}
		}
	}
	if out.IPv4 != in.Hostname && out.IPv6 != in.Hostname {
		out.Name, _, _ = strings.Cut(in.Hostname, ".")
	}
	err = a.DB.QueryRowContext(ctx, `SELECT id FROM vendors WHERE name = ?1 COLLATE NOCASE OR short_name = ?1 COLLATE NOCASE ORDER BY name = ?1 COLLATE NOCASE DESC LIMIT 1`, reading.Device.Vendor).Scan(&out.VendorID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	for _, p := range reading.Ports {
		q := port{IfIndex: p.Index, Name: p.Name, Alias: p.Alias, SpeedMbps: p.SpeedMbps, Up: p.Oper == 1, Role: "unset"}
		if p.IfName != "" {
			q.Name = p.IfName
		}
		if p.MAU != nil {
			q.Optic = p.MAU.Type
		}
		if networkManagementPort.MatchString(q.Name) {
			q.Role = "management"
		}
		out.Ports = append(out.Ports, q)
	}
	return httpx.JSON(w, 200, out)
}

var networkManagementPort = regexp.MustCompile(`(?i)^(ma|mgmt|management|fxp|em|me|oob)[a-z]*[-/ ]?[0-9/.]*$`)

// networkSNMPError keeps the reason a device could not be read, so the
// interface can say what to check.
func networkSNMPError(err error) error {
	var e *snmp.Error
	switch {
	case errors.As(err, &e):
		return &httpx.Error{Status: 502, Code: "network_snmp_" + e.Code, Message: "The switch could not be read"}
	case errors.Is(err, snmp.ErrBusy):
		return &httpx.Error{Status: 409, Code: "network_poll_running", Message: "This switch is being polled right now"}
	case errors.Is(err, snmp.ErrNoCommunity):
		return &httpx.Error{Status: 409, Code: "network_no_community", Message: "Enter an SNMP community for this switch first"}
	case errors.Is(err, snmp.ErrInactive):
		return &httpx.Error{Status: 409, Code: "network_inactive", Message: "This switch is not active"}
	case errors.Is(err, snmp.ErrChanged):
		return &httpx.Error{Status: 409, Code: "network_switch_changed", Message: "The switch was edited while it was being polled"}
	case errors.Is(err, sql.ErrNoRows):
		return httpx.NotFound("Switch")
	}
	return err
}

func (a *API) networkPollNow(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	res, err := a.networkPoller().Poll(ctx, id)
	if err != nil {
		return networkSNMPError(err)
	}
	return httpx.JSON(w, 200, res)
}

// networkRemap applies a decision about renumbered interfaces. The token must
// name the proposal the operator looked at.
func (a *API) networkRemap(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Token  string      `json:"token"`
		Follow snmp.Follow `json:"follow"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	networkOneOf(c, "follow", string(in.Follow), true, string(snmp.Names), string(snmp.Numbers))
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		s, err := networkGetSwitch(ctx, tx, id)
		if err != nil {
			return err
		}
		shift, err := snmp.PendingShift(ctx, tx, id)
		if err != nil {
			return err
		}
		if shift == nil || shift.Token != in.Token {
			return &httpx.Error{Status: 409, Code: "network_shift_changed", Message: "The proposed change is no longer current. Look at it again"}
		}
		if err := shift.Resolve(ctx, tx, id, in.Follow); err != nil {
			return err
		}
		return audit(ctx, tx, "remap", "switch", id, 0, s.Name, nil, map[string]any{"follow": in.Follow, "changes": shift.Changes})
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// networkPortUsers names the members and cross-connects on the ports of a
// switch. The condition takes the id.
const (
	networkLinkUsers  = `SELECT 'switch_port', p.id, p.name || ' – ' || m.display_name FROM switch_ports p JOIN port_links l ON l.switch_port_id = p.id JOIN ports o ON o.id = l.port_id JOIN members m ON m.id = o.member_id WHERE `
	networkPatchUsers = `SELECT 'patch_port', x.id, p.name || ' – ' || pp.name || ' ' || pp.port_prefix || x.number FROM switch_ports p JOIN patch_ports x ON x.switch_port_id = p.id JOIN patch_panels pp ON pp.id = x.panel_id WHERE `
)

func (a *API) networkDeleteSwitch(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		old, err := networkGetSwitch(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := refuseIfUsed(ctx, tx, id, networkLinkUsers+`p.switch_id = ?`, networkPatchUsers+`p.switch_id = ?`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM switches WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "switch", id, 0, old.Name, struct {
			networkAuditSwitch
			PortsRemoved int `json:"portsRemoved"`
		}{networkAuditSwitch{NetworkSwitch: old}, old.Status.Ports}, nil)
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// NetworkMonitorRoutes serves GET /switch/{id}/status, which monitoring
// systems call below /admin/api/v4 and /api/v4. The path and keys are fixed.
func (a *API) NetworkMonitorRoutes(r chi.Router) {
	handle(r, "GET", "/switch/{id}/status", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		s, err := networkGetSwitch(r.Context(), a.DB, id)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, networkMonitor(s))
	})
}

type networkMonitorStatus struct {
	Name     string   `json:"name"`
	Status   bool     `json:"status"`
	Messages []string `json:"msgs"`
}

func networkMonitor(s NetworkSwitch) networkMonitorStatus {
	out := networkMonitorStatus{Name: s.Name, Status: true, Messages: []string{}}
	if !s.Active {
		out.Messages = append(out.Messages, "Not checked: the switch is marked inactive.")
		return out
	}
	for _, code := range s.issues(time.Now()) {
		switch code {
		case "renumbered":
			out.Status, out.Messages = false, append(out.Messages, "WARNING: interface numbers changed and wait for a decision.")
		case "no_community":
			out.Status, out.Messages = false, append(out.Messages, "WARNING: no SNMP community is configured.")
		case "poll_failed":
			out.Status, out.Messages = false, append(out.Messages, "WARNING: the last poll failed ("+s.Status.Error+").")
		case "never_polled":
			out.Status, out.Messages = false, append(out.Messages, "WARNING: never polled.")
		case "stale":
			out.Status, out.Messages = false, append(out.Messages, "WARNING: last polled at "+*s.Status.PolledAt+".")
		case "rebooted":
			out.Status, out.Messages = false, append(out.Messages, "CRITICAL: rebooted within the last hour, as far as SNMP can tell.")
		}
	}
	if s.Status.PolledAt != nil && s.Status.uptimeTicks == nil && s.Status.engineTime == nil {
		out.Messages = append(out.Messages, "The switch does not report its uptime, so reboots go unnoticed.")
	}
	if len(out.Messages) == 0 {
		out.Messages = append(out.Messages, "OK")
	}
	return out
}
