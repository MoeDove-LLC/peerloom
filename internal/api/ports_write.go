package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/ipam"
	"peerloom/internal/settings"
)

type portsLinkInput struct {
	SwitchPortID  int64  `json:"switchPortId"`
	State         string `json:"state"` // only when a link is added
	SpeedMbps     int64  `json:"speedMbps"`
	RateLimitMbps *int64 `json:"rateLimitMbps"`
	Duplex        string `json:"duplex"`
	Autoneg       *bool  `json:"autoneg"`
	Notes         string `json:"notes"`
	// Left out it stays as it is; null removes the handover to the reseller.
	FanoutSwitchPortID portsOptional `json:"fanoutSwitchPortId"`
}

// portsOptional tells a field that was left out from one that is null.
type portsOptional struct {
	set bool
	id  *int64
}

func (o *portsOptional) UnmarshalJSON(b []byte) error {
	o.set = true
	return json.Unmarshal(b, &o.id)
}

type portsAddressInput struct {
	Enabled     bool    `json:"enabled"`
	Address     string  `json:"address"`
	Hostname    string  `json:"hostname"`
	MD5         *string `json:"md5"` // absent keeps the stored key, "" removes it
	MaxPrefixes *int    `json:"maxPrefixes"`
	Ping        *bool   `json:"ping"`
	MonitorBGP  *bool   `json:"monitorBgp"`
}

type portsVLANInput struct {
	VLANID             int64             `json:"vlanId"` // fixed once the VLAN is on the port
	IPv4               portsAddressInput `json:"ipv4"`
	IPv6               portsAddressInput `json:"ipv6"`
	RSClient           bool              `json:"rsClient"`
	IRRFilter          *bool             `json:"irrFilter"`
	AllowMoreSpecifics bool              `json:"allowMoreSpecifics"`
	AS112Client        bool              `json:"as112Client"`
	Multicast          bool              `json:"multicast"`
	BusyHost           bool              `json:"busyHost"`
	Notes              string            `json:"notes"`
	MACs               []string          `json:"macs"` // only when the VLAN is added
}

type portsPortInput struct {
	Description string  `json:"description"`
	Tagged      bool    `json:"tagged"`
	MTU         *int    `json:"mtu"`
	LAG         *bool   `json:"lag"`     // default: on with two links or more
	LAGName     *string `json:"lagName"` // default: what the switch vendor uses
	LAGNumber   *int    `json:"lagNumber"`
	LACPFast    bool    `json:"lacpFast"`
}

type portsTurnUpInput struct {
	MemberID int64 `json:"memberId"`
	portsPortInput
	State string            `json:"state"`
	Links []portsTurnUpLink `json:"links"`
	VLANs []portsVLANInput  `json:"vlans"`
}

type portsTurnUpLink struct {
	portsLinkInput
	CrossConnect *portsCrossInput `json:"crossConnect"` // absent: nothing is recorded yet
}

// portsCrossInput takes a free patch panel port for the cable of a link.
type portsCrossInput struct {
	PatchPortID int64  `json:"patchPortId"`
	PartnerID   *int64 `json:"partnerId"` // the second strand, when the two are not joined yet
}

var portsStates = []string{portsConnected, portsDisabled, portsIdle, portsAwaiting, portsQuarantine}

const portsMaxSpeed = 10_000_000 // Mbps

// portsHex strips the separators people type in a MAC address. It returns ""
// when anything but hexadecimal digits is left.
func portsHex(text string) string {
	s := strings.ToLower(strings.NewReplacer(":", "", ".", "", "-", "", " ", "").Replace(text))
	if strings.Trim(s, "0123456789abcdef") != "" {
		return ""
	}
	return s
}

// portsMAC normalises a MAC address or returns the code of what is wrong.
func portsMAC(text string) (mac, code string) {
	mac = portsHex(text)
	switch {
	case len(mac) != 12:
		return "", "mac"
	case mac == "000000000000":
		return "", "mac_zero"
	case strings.IndexByte("13579bdf", mac[1]) >= 0:
		return "", "mac_multicast"
	}
	return mac, ""
}

// portsHostname accepts names with letters of any script.
func portsHostname(s string) bool {
	if utf8.RuneCountInString(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || utf8.RuneCountInString(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' ||
			strings.ContainsFunc(label, func(c rune) bool {
				return c != '-' && !unicode.IsLetter(c) && !unicode.IsDigit(c) && !unicode.IsMark(c)
			}) {
			return false
		}
	}
	return true
}

// portsMD5 is what routers accept as a TCP MD5 key without quoting trouble.
func portsMD5(s string) bool {
	return len(s) <= 80 && !strings.ContainsFunc(s, func(c rune) bool { return c <= ' ' || c > '~' || strings.ContainsRune("\"'`\\", c) })
}

func portsOr[T any](v *T, fallback T) T {
	if v == nil {
		return fallback
	}
	return *v
}

func portsNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func portsTurnUpResult(p Port, effects []PortEffect) map[string]any {
	return map[string]any{"port": p, "effects": effects}
}

// portsTurnUp creates the whole port in one transaction. With plan it does the
// same and then undoes it, so the review shows exactly what would happen.
func (a *API) portsTurnUp(w http.ResponseWriter, r *http.Request, plan bool) error {
	var in portsTurnUpInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var out Port
	var effects []PortEffect
	err := a.portsTry(ctx, plan, func(tx *sql.Tx) error {
		prob := &portsProblems{check: check{}}
		if in.State == "" {
			in.State = portsAwaiting
		}
		if !slices.Contains(portsStates, in.State) {
			prob.add("state", "choice")
			in.State = portsAwaiting
		}
		if len(in.Links) == 0 {
			prob.add("links", "required")
		}
		var usable bool
		err := tx.QueryRowContext(ctx, `SELECT kind <> 'associate' AND (left_on IS NULL OR left_on >= `+settings.Today+`) FROM members WHERE id = ?`, in.MemberID).Scan(&usable)
		switch {
		case errors.Is(err, sql.ErrNoRows) && in.MemberID == 0:
			prob.add("memberId", "required")
		case errors.Is(err, sql.ErrNoRows):
			prob.add("memberId", "missing")
		case err != nil:
			return err
		case !usable:
			prob.add("memberId", "member_not_connected")
		}
		if len(prob.check) > 0 {
			// Without a member nothing can be stored, but the rest is still
			// checked, so that all problems appear together.
			if _, ok := prob.check["memberId"]; ok {
				in.MemberID = identity.From(ctx).MemberID
			}
		}
		if in.LAG == nil {
			lag := len(in.Links) > 1
			in.LAG = &lag
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO ports (member_id) VALUES (?) RETURNING id`, in.MemberID).Scan(&id); err != nil {
			return err
		}
		for i := range in.Links {
			at, l := fmt.Sprintf("links.%d.", i), &in.Links[i]
			l.State = in.State
			if err := a.portsPutLink(ctx, tx, id, 0, &l.portsLinkInput, prob, at); err != nil {
				return err
			}
			if l.CrossConnect != nil {
				if err := a.portsPutCross(ctx, tx, in.MemberID, l.SwitchPortID, l.CrossConnect, prob, at+"crossConnect."); err != nil {
					return err
				}
			}
		}
		if err := portsPutPort(ctx, tx, id, &in.portsPortInput, prob); err != nil {
			return err
		}
		for i := range in.VLANs {
			if _, err := a.portsPutVLAN(ctx, tx, id, 0, &in.VLANs[i], prob, fmt.Sprintf("vlans.%d.", i)); err != nil {
				return err
			}
		}
		if err := prob.err(); err != nil {
			return err
		}
		if out, err = portsLoad(ctx, tx, id); err != nil {
			return err
		}
		if effects, err = portsEffects(ctx, tx, &out, nil, portsLinkStates(out.Links)); err != nil {
			return err
		}
		return portsLog(ctx, tx, "create", nil, &out, nil)
	})
	if err != nil {
		return err
	}
	status := 201
	if plan {
		status = 200
	}
	return httpx.JSON(w, status, portsTurnUpResult(out, effects))
}

// portsPutCross gives the member a free panel port that is cabled to the switch
// port. It takes the same step as the page of the cross-connect, so both leave
// the same trace.
func (a *API) portsPutCross(ctx context.Context, tx *sql.Tx, member, switchPort int64, in *portsCrossInput, prob *portsProblems, at string) error {
	if in.PatchPortID == 0 {
		prob.add(at+"patchPortId", "required")
		return nil
	}
	for field := range prob.check {
		if field == "memberId" || strings.HasPrefix(field, strings.TrimSuffix(at, "crossConnect.")) {
			return nil // it cannot be checked before that is right
		}
	}
	step := map[string]any{"action": "allocate", "memberId": member, "switchPortId": switchPort}
	if in.PartnerID != nil {
		step["partnerId"] = *in.PartnerID
	}
	raw, err := json.Marshal(step)
	if err != nil {
		return err
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sent); err != nil {
		return err
	}
	p, err := getPatchPort(ctx, tx, in.PatchPortID)
	if err == nil && p.State != patchAvailable && (p.State != patchPrewired || portsOr(p.SwitchPortID, 0) != switchPort) {
		// Only the page of the cross-connect shows what a port is kept for, so
		// only there one that is set aside or cabled elsewhere can be given away.
		prob.add(at+"patchPortId", "not_free")
		return nil
	}
	if err == nil {
		err = a.patchAct(ctx, tx, in.PatchPortID, sent)
	}
	var refused *httpx.Error
	if !errors.As(err, &refused) {
		return err
	}
	switch {
	case refused.Status == http.StatusNotFound:
		prob.add(at+"patchPortId", "gone")
	case refused.Status == http.StatusConflict:
		prob.add(at+"patchPortId", refused.Code)
	case refused.Fields["partnerId"] != "":
		prob.add(at+"partnerId", refused.Fields["partnerId"])
	case len(refused.Fields) > 0:
		for _, code := range refused.Fields {
			prob.add(at+"patchPortId", code)
		}
	default:
		return err
	}
	return nil
}

// portsLog writes one audit entry for a port. What switches report is left out,
// because nobody changed it, and a new MD5 key is recorded only as changed.
func portsLog(ctx context.Context, tx *sql.Tx, action string, before, after *Port, extra map[string]any) error {
	trim := func(p *Port) any {
		if p == nil {
			return nil
		}
		type link struct {
			SwitchPort, State, Duplex, Notes, Fanout string
			SpeedMbps, RateLimitMbps                 *int64
			Autoneg                                  bool
		}
		type vlan struct {
			PortVLAN
			MACs    []string `json:"macs"`
			Learned any      `json:"learnedMacs,omitempty"`
			Routers any      `json:"routers,omitempty"` // not of the port
		}
		m := map[string]any{"member": p.Member, "description": p.Description, "tagged": p.Tagged, "mtu": p.MTU, "lag": p.LAG, "lagName": p.LAGName, "lagNumber": p.LAGNumber, "lacpFast": p.LACPFast, "sflowTargets": p.Sflow, "version": p.Version}
		links, vlans := []link{}, []vlan{}
		for _, l := range p.Links {
			links = append(links, link{strings.TrimSpace(l.Switch + " " + l.Name), l.State, l.Duplex, l.Notes, l.Fanout, l.SpeedMbps, l.RateLimitMbps, l.Autoneg})
		}
		for _, v := range p.VLANs {
			macs := []string{}
			for _, x := range v.MACs {
				macs = append(macs, x.MAC)
			}
			vlans = append(vlans, vlan{PortVLAN: v, MACs: macs})
		}
		m["links"], m["vlans"] = links, vlans
		return m
	}
	b, n := trim(before), trim(after)
	if m, ok := n.(map[string]any); ok {
		for k, v := range extra {
			m[k] = v
		}
	}
	p := after
	if p == nil {
		p = before
	}
	return audit(ctx, tx, action, "port", p.ID, p.MemberID, portsLabel(p), b, n)
}

// portsLabel names a port the way people do: who, and on which switch ports.
func portsLabel(p *Port) string {
	var on []string
	for _, l := range p.Links {
		if l.Name != "" {
			on = append(on, l.Switch+" "+l.Name)
		}
	}
	if len(on) == 0 {
		return p.Member
	}
	return p.Member + ": " + strings.Join(on, ", ")
}

// portsChange loads a port, lets fn change it, and records the difference. It
// answers with the port as it is afterwards.
func (a *API) portsChange(w http.ResponseWriter, r *http.Request, allowCore bool, fn func(tx *sql.Tx, before *Port) (map[string]any, error)) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out Port
	err = a.tx(ctx, func(tx *sql.Tx) error {
		before, err := portsLoad(ctx, tx, id)
		if err != nil {
			return err
		}
		if before.CoreBundle != nil && !allowCore {
			return portsRefuse("core_port", "This port is one side of a core link. Change it there", *before.CoreBundle)
		}
		extra, err := fn(tx, &before)
		if err != nil {
			return err
		}
		if out, err = portsLoad(ctx, tx, id); err != nil {
			return err
		}
		return portsLog(ctx, tx, "update", &before, &out, extra)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) portsUpdate(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		portsPortInput
		Version int64 `json:"version"` // see fresh
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	return a.portsChange(w, r, true, func(tx *sql.Tx, before *Port) (map[string]any, error) {
		if err := fresh(r.Context(), tx, "port", before.ID, in.Version, before.Version, before); err != nil {
			return nil, err
		}
		if in.LAG == nil {
			in.LAG = &before.LAG
		}
		prob := &portsProblems{check: check{}}
		if err := portsPutPort(r.Context(), tx, before.ID, &in.portsPortInput, prob); err != nil {
			return nil, err
		}
		prob.keepLAG(before, in.LAGNumber)
		return nil, prob.err()
	})
}

// portsPutPort stores the settings of the port itself and settles its LAG.
func portsPutPort(ctx context.Context, tx *sql.Tx, id int64, in *portsPortInput, prob *portsProblems) error {
	prob.line("description", &in.Description, false, 255)
	if prob.check["description"] == "one_line" {
		var before string
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(description,'') FROM ports WHERE id = ?`, id).Scan(&before); err != nil {
			return err
		}
		if strings.TrimSpace(before) == in.Description { // from the time before this was refused
			delete(prob.check, "description")
		}
	}
	if in.MTU != nil && (*in.MTU < 64 || *in.MTU > 64000) {
		prob.add("mtu", "range")
	}
	name := portsOr(in.LAGName, "")
	if len(name) > 64 || strings.ContainsFunc(name, unicode.IsControl) {
		prob.add("lagName", "too_long")
	}
	if in.LAGNumber != nil && (*in.LAGNumber < 1 || *in.LAGNumber > 65535) {
		prob.add("lagNumber", "range")
	}
	if len(prob.check) > 0 {
		return nil
	}
	lag := portsOr(in.LAG, false)
	number := in.LAGNumber
	if !lag {
		name, number = "", nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE ports SET description = ?, tagged = ?, mtu = ?, lag = ?, name = ?, lag_number = ?, lacp_fast = ? WHERE id = ?`,
		portsNull(in.Description), in.Tagged, in.MTU, lag, portsNull(name), number, lag && in.LACPFast, id); err != nil {
		return err
	}
	return portsSettleLAG(ctx, tx, id, prob)
}

// keepLAG forgives a number that two LAGs have shared since before this change:
// it must not stand in the way of changing something else.
func (p *portsProblems) keepLAG(before *Port, number *int) {
	if p.check["lagNumber"] == "taken" && before.LAG && before.LAGNumber != nil && number != nil && *before.LAGNumber == *number {
		delete(p.check, "lagNumber")
	}
}

// portsSettleLAG gives a LAG the name and number it still lacks, and refuses a
// number that another LAG on the same switch uses. A port without links has
// nothing to aggregate, so the LAG settings go with the last link.
func portsSettleLAG(ctx context.Context, tx *sql.Tx, id int64, prob *portsProblems) error {
	var lag bool
	var name, prefix sql.NullString
	var number sql.NullInt64
	var links int
	if err := tx.QueryRowContext(ctx, `SELECT lag, name, lag_number, (SELECT count(*) FROM port_links WHERE port_id = p.id),
		(SELECT v.lag_prefix FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id JOIN vendors v ON v.id = s.vendor_id WHERE l.port_id = p.id ORDER BY l.id LIMIT 1)
		FROM ports p WHERE id = ?`, id).Scan(&lag, &name, &number, &links, &prefix); err != nil {
		return err
	}
	if !lag {
		return nil
	}
	if links == 0 {
		_, err := tx.ExecContext(ctx, `UPDATE ports SET lag = 0, name = NULL, lag_number = NULL, lacp_fast = 0 WHERE id = ?`, id)
		return err
	}
	const others = ` FROM ports p WHERE p.id <> ?1 AND p.lag_number IS NOT NULL AND EXISTS (SELECT 1 FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id WHERE l.port_id = p.id
		AND sp.switch_id IN (SELECT sp2.switch_id FROM port_links l2 JOIN switch_ports sp2 ON sp2.id = l2.switch_port_id WHERE l2.port_id = ?1))`
	if number.Valid {
		var holder Blocker
		err := tx.QueryRowContext(ctx, `SELECT 'port', p.id, (SELECT display_name FROM members WHERE id = p.member_id)`+others+` AND p.lag_number = ?2 LIMIT 1`, id, number.Int64).Scan(&holder.Kind, &holder.ID, &holder.Label)
		if err == nil {
			prob.add("lagNumber", "taken", holder)
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	} else {
		set, err := portsSettings(ctx, tx)
		if err != nil {
			return err
		}
		rs, err := tx.QueryContext(ctx, `SELECT p.lag_number`+others, id)
		used, err := collect(rs, err, func(rs *sql.Rows, n *int) error { return rs.Scan(n) })
		if err != nil {
			return err
		}
		n := set.LAGFirst
		for slices.Contains(used, n) {
			n++
		}
		if n > set.LAGLast {
			prob.add("lagNumber", "lag_range_full")
			return nil
		}
		number = sql.NullInt64{Int64: int64(n), Valid: true}
	}
	if name.String == "" {
		name = prefix
	}
	_, err := tx.ExecContext(ctx, `UPDATE ports SET name = ?, lag_number = ? WHERE id = ?`, portsNull(name.String), number, id)
	return err
}

type portsSwitchPort struct {
	id, switchID, infrastructure int64
	role, label                  string
	active                       bool
	link                         sql.NullInt64
	holder                       Blocker
}

func portsFindSwitchPort(ctx context.Context, q portsQuerier, id int64) (sp portsSwitchPort, err error) {
	sp.id = id
	var port sql.NullInt64
	var member sql.NullString
	err = q.QueryRowContext(ctx, `SELECT sp.switch_id, s.infrastructure_id, sp.role, s.name || ' ' || coalesce(nullif(sp.if_name,''), sp.name), sp.active = 1 AND s.active = 1, l.id, l.port_id, m.display_name
		FROM switch_ports sp JOIN switches s ON s.id = sp.switch_id LEFT JOIN port_links l ON l.switch_port_id = sp.id LEFT JOIN ports p ON p.id = l.port_id LEFT JOIN members m ON m.id = p.member_id WHERE sp.id = ?`, id).
		Scan(&sp.switchID, &sp.infrastructure, &sp.role, &sp.label, &sp.active, &sp.link, &port, &member)
	sp.holder = Blocker{"port", port.Int64, member.String}
	return sp, err
}

// portsEligible checks that a switch port may take a link of the given kind.
func portsEligible(ctx context.Context, tx *sql.Tx, id int64, roles []string, prob *portsProblems, field string) (portsSwitchPort, bool, error) {
	if id == 0 {
		prob.add(field, "required")
		return portsSwitchPort{}, false, nil
	}
	sp, err := portsFindSwitchPort(ctx, tx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		prob.add(field, "missing")
	case err != nil:
		return sp, false, err
	case sp.link.Valid:
		prob.add(field, "taken", sp.holder)
	case !sp.active:
		prob.add(field, "inactive")
	case !slices.Contains(roles, sp.role):
		prob.add(field, "role")
	default:
		return sp, true, nil
	}
	return sp, false, nil
}

var portsMemberRoles = []string{"unset", "peering", "reseller"}

// portsPutLink adds a link (link is 0) or changes one.
func (a *API) portsPutLink(ctx context.Context, tx *sql.Tx, port, link int64, in *portsLinkInput, prob *portsProblems, at string) error {
	links, err := portsLinks(ctx, tx, port)
	if err != nil {
		return err
	}
	var old *PortLink
	for i := range links {
		if links[i].ID == link {
			old = &links[i]
		}
	}
	if link != 0 && old == nil {
		return httpx.NotFound("Link")
	}
	if old != nil && old.FanoutFor != nil {
		return portsRefuse("fanout_side", "This link follows the port of a resold member. Change it there", Blocker{"port", *old.FanoutFor, old.Fanout})
	}
	before := len(prob.check)
	// Imported links can lack their speed or their switch port. That must not
	// stand in the way of changing something else.
	noSpeed := old != nil && old.SpeedMbps == nil && in.SpeedMbps == 0
	noSwitchPort := old != nil && old.SwitchPortID == nil && in.SwitchPortID == 0
	if !noSpeed {
		prob.speed(at+"speedMbps", in.SpeedMbps)
	}
	if in.RateLimitMbps != nil && *in.RateLimitMbps == 0 {
		in.RateLimitMbps = nil
	}
	if in.RateLimitMbps != nil && (*in.RateLimitMbps < 1 || *in.RateLimitMbps >= in.SpeedMbps) &&
		!(old != nil && old.RateLimitMbps != nil && *old.RateLimitMbps == *in.RateLimitMbps && portsOr(old.SpeedMbps, 0) == in.SpeedMbps) {
		prob.add(at+"rateLimitMbps", "rate_limit")
	}
	if in.Duplex == "" {
		in.Duplex = "full"
	}
	if in.Duplex != "full" && in.Duplex != "half" {
		prob.add(at+"duplex", "choice")
	}
	prob.text(at+"notes", &in.Notes, false, 65535)

	role := ""
	if old == nil || !noSwitchPort && (old.SwitchPortID == nil || *old.SwitchPortID != in.SwitchPortID) {
		field := at + "switchPortId"
		sp, ok, err := portsEligible(ctx, tx, in.SwitchPortID, portsMemberRoles, prob, field)
		if err != nil {
			return err
		}
		if ok {
			// The first link decides whether this is a reseller's uplink.
			role = "peering"
			if sp.role == "reseller" {
				role = "reseller"
			}
			for _, l := range links {
				if l.ID == link {
					continue
				}
				if l.SwitchID != nil && *l.SwitchID != sp.switchID {
					prob.add(field, "other_switch")
				}
				if l.role == "reseller" {
					role = "reseller"
				}
			}
			var vlan sql.NullString
			if err := tx.QueryRowContext(ctx, `SELECT min(v.name) FROM port_vlans pv JOIN vlans v ON v.id = pv.vlan_id WHERE pv.port_id = ? AND v.infrastructure_id <> ?`, port, sp.infrastructure).Scan(&vlan); err != nil {
				return err
			}
			if vlan.Valid {
				prob.add(field, "other_infrastructure", Blocker{"vlan", 0, vlan.String})
			}
		}
	}
	state := in.State
	if old != nil {
		state = old.State
	} else if state == "" {
		// A link added to a running LAG starts unpatched, not in service.
		state = portsAwaiting
	}
	if !slices.Contains(portsStates, state) {
		prob.add(at+"state", "choice")
	}
	if len(prob.check) > before {
		return nil
	}
	if role != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE switch_ports SET role = ? WHERE id = ?`, role, in.SwitchPortID); err != nil {
			return err
		}
	}
	id := any(nil)
	if link != 0 {
		id = link
	}
	if err := tx.QueryRowContext(ctx, `INSERT INTO port_links (id, port_id, switch_port_id, state, speed_mbps, rate_limit_mbps, duplex, autoneg, notes) VALUES (?1,?2,nullif(?3,0),?4,nullif(?5,0),?6,?7,?8,?9)
		ON CONFLICT (id) DO UPDATE SET switch_port_id = nullif(?3,0), speed_mbps = nullif(?5,0), rate_limit_mbps = ?6, duplex = ?7, autoneg = ?8, notes = ?9 RETURNING id`,
		id, port, in.SwitchPortID, state, in.SpeedMbps, in.RateLimitMbps, in.Duplex, portsOr(in.Autoneg, true), portsNull(in.Notes)).Scan(&link); err != nil {
		return taken(err, "port_links.switch_port_id", at+"switchPortId")
	}
	return portsBeside(ctx, tx, link, in.FanoutSwitchPortID.id, func() error {
		if in.FanoutSwitchPortID.set {
			if err := portsPutFanout(ctx, tx, link, in.FanoutSwitchPortID.id, prob, at+"fanoutSwitchPortId"); err != nil {
				return err
			}
		}
		return portsMirror(ctx, tx, link)
	})
}

// portsBeside runs fn, which changes a resold member's link, and records what
// happened to the ports of the reseller: one of them can appear, change or go
// with that link. want is the switch port the link is about to be handed to.
func portsBeside(ctx context.Context, tx *sql.Tx, link int64, want *int64, fn func() error) error {
	ports := func() ([]int64, error) {
		rs, err := tx.QueryContext(ctx, `SELECT DISTINCT port_id FROM port_links WHERE id = (SELECT fanout_link_id FROM port_links WHERE id = ?1) OR switch_port_id = ?2`, link, want)
		return collect(rs, err, func(rs *sql.Rows, id *int64) error { return rs.Scan(id) })
	}
	ids, err := ports()
	if err != nil {
		return err
	}
	before := map[int64]Port{}
	for _, id := range ids {
		if before[id], err = portsLoad(ctx, tx, id); err != nil {
			return err
		}
	}
	if err := fn(); err != nil {
		return err
	}
	after, err := ports()
	if err != nil {
		return err
	}
	for _, id := range after {
		if _, known := before[id]; !known {
			p, err := portsLoad(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := portsLog(ctx, tx, "create", nil, &p, nil); err != nil {
				return err
			}
		}
	}
	for _, id := range ids {
		was := before[id]
		p, err := portsLoad(ctx, tx, id)
		var gone *httpx.Error
		switch {
		case errors.As(err, &gone) && gone.Status == http.StatusNotFound:
			err = portsLog(ctx, tx, "delete", &was, nil, nil)
		case err == nil && p.Version != was.Version:
			err = portsLog(ctx, tx, "update", &was, &p, nil)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// portsMirror keeps a fanout link in step with the member link it serves.
func portsMirror(ctx context.Context, tx *sql.Tx, link int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE port_links SET (state, speed_mbps, duplex, autoneg) = (SELECT state, speed_mbps, duplex, autoneg FROM port_links WHERE id = ?1)
		WHERE id = (SELECT fanout_link_id FROM port_links WHERE id = ?1)`, link)
	return err
}

// portsPutFanout connects a resold member's link to the switch port that hands
// its traffic to the reseller, or removes that connection when want is nil.
func portsPutFanout(ctx context.Context, tx *sql.Tx, link int64, want *int64, prob *portsProblems, field string) error {
	var port int64
	var reseller, current, currentSwitchPort, currentPort sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT l.port_id, m.reseller_id, l.fanout_link_id, f.switch_port_id, f.port_id FROM port_links l JOIN ports p ON p.id = l.port_id JOIN members m ON m.id = p.member_id LEFT JOIN port_links f ON f.id = l.fanout_link_id WHERE l.id = ?`, link).
		Scan(&port, &reseller, &current, &currentSwitchPort, &currentPort); err != nil {
		return err
	}
	if want == nil {
		if !current.Valid {
			return nil
		}
		return portsDropLink(ctx, tx, current.Int64)
	}
	if currentSwitchPort.Valid && currentSwitchPort.Int64 == *want {
		return nil
	}
	if !reseller.Valid {
		prob.add(field, "no_reseller")
		return nil
	}
	sp, err := portsFindSwitchPort(ctx, tx, *want)
	if errors.Is(err, sql.ErrNoRows) {
		prob.add(field, "missing")
		return nil
	}
	if err != nil {
		return err
	}
	if !sp.active || (sp.role != "unset" && sp.role != "fanout") {
		prob.add(field, "role")
		return nil
	}
	fanout := sp.link.Int64
	if sp.link.Valid {
		// An idle fanout link of the same reseller can be taken over.
		var free bool
		if err := tx.QueryRowContext(ctx, `SELECT p.member_id = ? AND NOT EXISTS (SELECT 1 FROM port_links WHERE fanout_link_id = l.id) FROM port_links l JOIN ports p ON p.id = l.port_id WHERE l.id = ?`, reseller, fanout).Scan(&free); err != nil {
			return err
		}
		if !free || sp.role != "fanout" {
			prob.add(field, "taken", sp.holder)
			return nil
		}
	} else {
		home := currentPort
		if !home.Valid {
			if err := tx.QueryRowContext(ctx, `INSERT INTO ports (member_id) VALUES (?) RETURNING id`, reseller).Scan(&home); err != nil {
				return err
			}
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO port_links (port_id, switch_port_id, state) VALUES (?,?,'notconnected') RETURNING id`, home, *want).Scan(&fanout); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE port_links SET fanout_link_id = ? WHERE id = ?`, fanout, link); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE switch_ports SET role = 'fanout' WHERE id = ?`, *want); err != nil {
		return err
	}
	if current.Valid {
		return portsDropLink(ctx, tx, current.Int64)
	}
	return nil
}

// portsDropLink deletes one link, frees its switch port, and removes the port
// it belonged to when nothing else is left of it.
func portsDropLink(ctx context.Context, tx *sql.Tx, link int64) error {
	var port int64
	var switchPort sql.NullInt64
	if err := tx.QueryRowContext(ctx, `DELETE FROM port_links WHERE id = ? RETURNING port_id, switch_port_id`, link).Scan(&port, &switchPort); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE switch_ports SET role = 'unset' WHERE id = ?`, switchPort); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM ports WHERE id = ? AND NOT EXISTS (SELECT 1 FROM port_links WHERE port_id = ports.id)`, port)
	return err
}

func (a *API) portsSaveLink(w http.ResponseWriter, r *http.Request, edit bool) error {
	var in struct {
		portsLinkInput
		Version int64 `json:"version"` // of the port, when a link is changed
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var link int64
	if edit {
		var err error
		if link, err = portsParam(r, "sub"); err != nil {
			return err
		}
		in.State = ""
	}
	return a.portsChange(w, r, false, func(tx *sql.Tx, before *Port) (map[string]any, error) {
		ctx, prob := r.Context(), &portsProblems{check: check{}}
		if edit {
			if err := fresh(ctx, tx, "port", before.ID, in.Version, before.Version, before); err != nil {
				return nil, err
			}
		}
		if !edit && len(before.Links) == 1 && !before.LAG {
			// A second link makes a LAG. It can be turned off afterwards.
			if _, err := tx.ExecContext(ctx, `UPDATE ports SET lag = 1 WHERE id = ?`, before.ID); err != nil {
				return nil, err
			}
		}
		if err := a.portsPutLink(ctx, tx, before.ID, link, &in.portsLinkInput, prob, ""); err != nil {
			return nil, err
		}
		if err := portsSettleLAG(ctx, tx, before.ID, prob); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(before.Links, func(l PortLink) bool { return l.ID == link && portsOr(l.SwitchPortID, 0) == in.SwitchPortID }) {
			prob.keepLAG(before, before.LAGNumber)
		}
		return nil, prob.err()
	})
}

type portsPool struct {
	id, infrastructure int64
	name               string
	subnet             map[int]netip.Prefix
}

func portsFindVLAN(ctx context.Context, q portsQuerier, id int64) (v portsPool, err error) {
	v.id, v.subnet = id, map[int]netip.Prefix{}
	if err := q.QueryRowContext(ctx, `SELECT infrastructure_id, name FROM vlans WHERE id = ?`, id).Scan(&v.infrastructure, &v.name); err != nil {
		return v, err
	}
	rs, err := q.QueryContext(ctx, `SELECT prefix FROM subnets WHERE vlan_id = ?`, id)
	all, err := collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) })
	for _, s := range all {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return v, fmt.Errorf("subnet of VLAN %d: %w", id, err)
		}
		v.subnet[ipam.Family(p.Addr())] = p
	}
	return v, err
}

// portsAssign returns the pool row for an address, adding it when the subnet
// covers it. owner is the attachment that may already hold it.
func portsAssign(ctx context.Context, tx *sql.Tx, v portsPool, family int, text string, owner int64, prob *portsProblems, field string) (any, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(text))
	if err != nil || addr.Zone() != "" || addr.Is4In6() || ipam.Family(addr) != family {
		prob.add(field, "ipv"+strconv.Itoa(family))
		return nil, nil
	}
	var id int64
	var reserved, member sql.NullString
	var holder, port sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT a.id, a.reserved_for, pv.id, pv.port_id, m.display_name FROM ip_addresses a LEFT JOIN port_vlans pv ON a.id IN (pv.ipv4_id, pv.ipv6_id) LEFT JOIN ports p ON p.id = pv.port_id LEFT JOIN members m ON m.id = p.member_id
		WHERE a.vlan_id = ? AND a.sort_key = ?`, v.id, ipam.Key(addr)).Scan(&id, &reserved, &holder, &port, &member)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	switch {
	case holder.Valid && holder.Int64 == owner:
		return id, nil // unchanged, so an old address outside the rules still saves
	case holder.Valid:
		prob.add(field, "taken", Blocker{"port", port.Int64, member.String})
		return nil, nil
	case reserved.String != "":
		prob.add(field, "reserved", Blocker{"address", id, reserved.String})
		return nil, nil
	}
	var router Blocker
	err = tx.QueryRowContext(ctx, `SELECT 'router', id, name FROM routers WHERE vlan_id = ? AND peering_ip = ?`, v.id, addr.String()).Scan(&router.Kind, &router.ID, &router.Label)
	if err == nil {
		prob.add(field, "router", router)
		return nil, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if sub, ok := v.subnet[family]; ok {
		if !sub.Contains(addr) {
			prob.add(field, "outside", Blocker{"subnet", v.id, sub.String()})
			return nil, nil
		}
		if ipam.Edge(sub, addr) {
			prob.add(field, "edge")
			return nil, nil
		}
	}
	if id != 0 {
		return id, nil
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO ip_addresses (vlan_id, family, address, sort_key) VALUES (?,?,?,?) RETURNING id`, v.id, family, addr.String(), ipam.Key(addr)).Scan(&id)
	return id, err
}

// portsPutVLAN puts a VLAN on the port (id is 0) or changes how it is used.
func (a *API) portsPutVLAN(ctx context.Context, tx *sql.Tx, port, id int64, in *portsVLANInput, prob *portsProblems, at string) (int64, error) {
	set, err := portsSettings(ctx, tx)
	if err != nil {
		return 0, err
	}
	start := len(prob.check)
	var old *PortVLAN
	if id != 0 {
		all, err := portsVLANs(ctx, tx, port)
		if err != nil {
			return 0, err
		}
		for i := range all {
			if all[i].ID == id {
				old = &all[i]
				in.VLANID = old.VLANID
			}
		}
		if old == nil {
			return 0, httpx.NotFound("VLAN on this port")
		}
	}
	v, err := portsFindVLAN(ctx, tx, in.VLANID)
	if errors.Is(err, sql.ErrNoRows) {
		if in.VLANID == 0 {
			prob.add(at+"vlanId", "required")
		} else {
			prob.add(at+"vlanId", "missing")
		}
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if id == 0 {
		var other sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT min(s.name) FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.port_id = ? AND s.infrastructure_id <> ?`, port, v.infrastructure).Scan(&other); err != nil {
			return 0, err
		}
		if other.Valid {
			prob.add(at+"vlanId", "other_infrastructure", Blocker{"switch", 0, other.String})
		}
	}
	prob.text(at+"notes", &in.Notes, false, 65535)
	var ids [2]any
	for i, f := range []*portsAddressInput{&in.IPv4, &in.IPv6} {
		family := 4 + 2*i
		field := fmt.Sprintf("%sipv%d.", at, family)
		was := PortAddress{} // what is stored may stay, even when it breaks a rule
		if old != nil {
			was = [2]PortAddress{old.IPv4, old.IPv6}[i]
		}
		if strings.TrimSpace(f.Address) != "" {
			if ids[i], err = portsAssign(ctx, tx, v, family, f.Address, id, prob, field+"address"); err != nil {
				return 0, err
			}
		} else if f.Enabled {
			prob.add(field+"address", "required")
		}
		f.Hostname = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(f.Hostname)), ".")
		if f.Hostname == was.Hostname && f.Enabled == was.Enabled {
			// as imported, or from before a name was asked for
		} else if f.Hostname != "" && !portsHostname(f.Hostname) {
			prob.add(field+"hostname", "hostname")
		} else if f.Hostname == "" && f.Enabled && set.HostnameRequired {
			prob.add(field+"hostname", "required")
		}
		if f.MD5 != nil && !portsMD5(*f.MD5) {
			prob.add(field+"md5", "md5")
		}
		if f.MaxPrefixes != nil && (*f.MaxPrefixes < 1 || *f.MaxPrefixes > 10_000_000) {
			prob.add(field+"maxPrefixes", "range")
		}
	}
	macs := map[string]bool{}
	for i, text := range in.MACs {
		field := fmt.Sprintf("%smacs.%d", at, i)
		mac, code := portsMAC(text)
		if code != "" {
			prob.add(field, code)
			continue
		}
		if macs[mac] {
			continue // typed twice
		}
		macs[mac] = true
		if holder, held, err := portsMACHolder(ctx, tx, v.id, mac); err != nil {
			return 0, err
		} else if held {
			prob.add(field, "taken", holder)
		}
	}
	if len(prob.check) > start {
		return 0, nil
	}
	irr := portsOr(in.IRRFilter, true)
	key := any(nil)
	if id != 0 {
		key = id
	}
	v4, v6 := &in.IPv4, &in.IPv6
	if err := tx.QueryRowContext(ctx, `INSERT INTO port_vlans (id, port_id, vlan_id, ipv4_enabled, ipv4_id, ipv4_hostname, ipv4_max_prefixes, ipv4_ping, ipv4_monitor_bgp, ipv6_enabled, ipv6_id, ipv6_hostname, ipv6_max_prefixes, ipv6_ping, ipv6_monitor_bgp,
			rs_client, irr_filter, allow_more_specifics, as112_client, multicast, busy_host, notes) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16,?17,?18,?19,?20,?21,?22)
		ON CONFLICT (id) DO UPDATE SET ipv4_enabled=?4, ipv4_id=?5, ipv4_hostname=?6, ipv4_max_prefixes=?7, ipv4_ping=?8, ipv4_monitor_bgp=?9, ipv6_enabled=?10, ipv6_id=?11, ipv6_hostname=?12, ipv6_max_prefixes=?13, ipv6_ping=?14, ipv6_monitor_bgp=?15,
			rs_client=?16, irr_filter=?17, allow_more_specifics=?18, as112_client=?19, multicast=?20, busy_host=?21, notes=?22 RETURNING id`,
		key, port, v.id, v4.Enabled, ids[0], portsNull(v4.Hostname), v4.MaxPrefixes, portsOr(v4.Ping, true), portsOr(v4.MonitorBGP, true), v6.Enabled, ids[1], portsNull(v6.Hostname), v6.MaxPrefixes, portsOr(v6.Ping, true), portsOr(v6.MonitorBGP, true),
		in.RSClient, irr, irr && in.AllowMoreSpecifics, in.AS112Client, in.Multicast, in.BusyHost, portsNull(in.Notes)).Scan(&id); err != nil {
		return 0, taken(taken(err, "port_vlans.ipv4_id", at+"ipv4.address"), "port_vlans.ipv6_id", at+"ipv6.address")
	}
	for family, f := range map[int]*portsAddressInput{4: v4, 6: v6} {
		if f.MD5 == nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE port_vlans SET `+fmt.Sprintf("ipv%d_md5_enc", family)+` = ? WHERE id = ?`, portsNull(a.Box.Seal(portsMD5Place(id, family), *f.MD5)), id); err != nil {
			return 0, err
		}
	}
	for mac := range macs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO port_macs (port_vlan_id, vlan_id, mac) VALUES (?,?,?)`, id, v.id, mac); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// portsMD5Place must match the place the router configuration reads from.
func portsMD5Place(id int64, family int) string {
	return fmt.Sprintf("port_vlan:%d:ipv%d_md5", id, family)
}

func (a *API) portsSaveVLAN(w http.ResponseWriter, r *http.Request, edit bool) error {
	var in struct {
		portsVLANInput
		Version int64 `json:"version"` // of the port, when its use of a VLAN is changed
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var id int64
	if edit {
		var err error
		if id, err = portsParam(r, "sub"); err != nil {
			return err
		}
		if in.MACs != nil {
			return portsField("macs", "readonly") // they have their own requests
		}
	}
	return a.portsChange(w, r, false, func(tx *sql.Tx, before *Port) (map[string]any, error) {
		if edit {
			if err := fresh(r.Context(), tx, "port", before.ID, in.Version, before.Version, before); err != nil {
				return nil, err
			}
		}
		prob := &portsProblems{check: check{}}
		if _, err := a.portsPutVLAN(r.Context(), tx, before.ID, id, &in.portsVLANInput, prob, ""); err != nil {
			return nil, err
		}
		return portsMD5Changed(&in.portsVLANInput), prob.err()
	})
}

func portsMD5Changed(in *portsVLANInput) map[string]any {
	var which []string
	if in.IPv4.MD5 != nil {
		which = append(which, "ipv4")
	}
	if in.IPv6.MD5 != nil {
		which = append(which, "ipv6")
	}
	if which == nil {
		return nil
	}
	return map[string]any{"md5Changed": which}
}

func (a *API) portsDeleteVLAN(w http.ResponseWriter, r *http.Request) error {
	sub, err := portsParam(r, "sub")
	if err != nil {
		return err
	}
	return a.portsChange(w, r, false, func(tx *sql.Tx, before *Port) (map[string]any, error) {
		// Its MAC addresses go with it. The IP addresses return to the pool.
		res, err := tx.ExecContext(r.Context(), `DELETE FROM port_vlans WHERE id = ? AND port_id = ?`, sub, before.ID)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, httpx.NotFound("VLAN on this port")
		}
		return nil, nil
	})
}

// portsCopyVLAN puts the same service on another VLAN: addresses, options, keys
// and MAC addresses. With move the first one is removed, which is how a port
// leaves a separate quarantine VLAN.
func (a *API) portsCopyVLAN(w http.ResponseWriter, r *http.Request) error {
	sub, err := portsParam(r, "sub")
	if err != nil {
		return err
	}
	var in struct {
		VLANID int64   `json:"vlanId"`
		Move   bool    `json:"move"`
		IPv4   *string `json:"ipv4"` // default: the same address
		IPv6   *string `json:"ipv6"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	return a.portsChange(w, r, false, func(tx *sql.Tx, before *Port) (map[string]any, error) {
		i := slices.IndexFunc(before.VLANs, func(v PortVLAN) bool { return v.ID == sub })
		if i < 0 {
			return nil, httpx.NotFound("VLAN on this port")
		}
		from := before.VLANs[i]
		if from.VLANID == in.VLANID {
			return nil, portsField("vlanId", "same_vlan")
		}
		side := func(f PortAddress, want *string) portsAddressInput {
			return portsAddressInput{Enabled: f.Enabled, Address: portsOr(want, f.Address), Hostname: f.Hostname, MaxPrefixes: f.MaxPrefixes, Ping: &f.Ping, MonitorBGP: &f.MonitorBGP}
		}
		next := portsVLANInput{VLANID: in.VLANID, RSClient: from.RSClient, IRRFilter: &from.IRRFilter, AllowMoreSpecifics: from.AllowMoreSpecifics, AS112Client: from.AS112Client, Multicast: from.Multicast, BusyHost: from.BusyHost, Notes: from.Notes,
			IPv4: side(from.IPv4, in.IPv4), IPv6: side(from.IPv6, in.IPv6)}
		for _, m := range from.MACs {
			next.MACs = append(next.MACs, m.MAC)
		}
		prob := &portsProblems{check: check{}}
		id, err := a.portsPutVLAN(ctx, tx, before.ID, 0, &next, prob, "")
		if err != nil {
			return nil, err
		}
		if err := prob.err(); err != nil {
			return nil, err
		}
		// A sealed key opens only in its own place, so it is sealed again.
		for _, family := range []int{4, 6} {
			column := fmt.Sprintf("ipv%d_md5_enc", family)
			var sealed sql.NullString
			if err := tx.QueryRowContext(ctx, `SELECT `+column+` FROM port_vlans WHERE id = ?`, from.ID).Scan(&sealed); err != nil {
				return nil, err
			}
			key, err := a.Box.Open(portsMD5Place(from.ID, family), sealed.String)
			if err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE port_vlans SET `+column+` = ? WHERE id = ?`, portsNull(a.Box.Seal(portsMD5Place(id, family), key)), id); err != nil {
				return nil, err
			}
		}
		if in.Move {
			if _, err := tx.ExecContext(ctx, `DELETE FROM port_vlans WHERE id = ?`, from.ID); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
}
