package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// MemberHolding is one kind of thing a member still has.
type MemberHolding struct {
	Kind   string              `json:"kind"`
	Blocks bool                `json:"blocks"` // must be cleared by hand before the member can be deleted
	Stays  bool                `json:"stays"`  // outlives the member
	Total  int                 `json:"total"`
	Items  []MemberHoldingItem `json:"items"`
}
type MemberHoldingItem struct {
	ID     int64  `json:"id"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
	State  string `json:"state"` // one or more codes, separated by commas
}

// rulesOnce leaves out drafts that say what is published already: every member
// with rules has both, and they are the same until somebody changes the draft.
const rulesOnce = `(r.stage = 'live' OR NOT EXISTS (SELECT 1 FROM rs_rules l WHERE l.stage = 'live' AND l.member_id = r.member_id AND l.position = r.position AND l.peer_id IS r.peer_id AND l.vlan_id IS r.vlan_id
	AND l.family IS r.family AND l.advertise_prefix IS r.advertise_prefix AND l.receive_prefix IS r.receive_prefix AND l.advertise IS r.advertise AND l.receive IS r.receive AND l.enabled = r.enabled))`

// membersHoldings lists what an exchange has to take back. Each query selects
// (id, label, detail, state) for member ?1. A new table that refers to members needs
// a line here.
var membersHoldings = []struct {
	kind   string
	blocks bool
	query  string
}{
	{"port", true, `SELECT p.id, coalesce(nullif(p.name,''), '#' || p.id), coalesce((SELECT group_concat(s.name || ' ' || sp.name, ', ') FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id
		JOIN switches s ON s.id = sp.switch_id WHERE l.port_id = p.id), ''), coalesce((SELECT group_concat(DISTINCT l.state) FROM port_links l WHERE l.port_id = p.id), '') FROM ports p WHERE p.member_id = ?1 ORDER BY p.id`},
	{"cross_connect", true, `SELECT x.id, ` + patchPlaceSQL("x") + `, coalesce(x.colo_circuit_ref,''), x.state FROM patch_ports x JOIN patch_panels pp ON pp.id = x.panel_id WHERE x.member_id = ?1 AND x.pair_of_id IS NULL ORDER BY pp.name, x.number`},
	{"console_connection", true, `SELECT c.id, s.name || ' ' || c.port, c.description, '' FROM console_connections c JOIN console_servers s ON s.id = c.console_server_id WHERE c.member_id = ?1 ORDER BY s.name, c.port`},
	{"equipment", true, `SELECT e.id, e.name, f.name || ' / ' || r.name, '' FROM equipment e JOIN racks r ON r.id = e.rack_id JOIN facilities f ON f.id = r.facility_id WHERE e.member_id = ?1 ORDER BY e.name`},
	{"resold_member", true, `SELECT m.id, m.name, coalesce('AS' || m.asn, ''), ` + membersState("m") + ` AS state FROM members m WHERE m.reseller_id = ?1 AND state <> 'left' ORDER BY m.name`},
	{"operator", true, `SELECT u.id, u.username, u.name, '' FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE ms.member_id = ?1 AND ms.role = 'operator' ORDER BY u.username`},
	{"address", false, `SELECT i.id, i.address, v.name, '' FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN ip_addresses i ON i.id IN (pv.ipv4_id, pv.ipv6_id) JOIN vlans v ON v.id = pv.vlan_id
		WHERE p.member_id = ?1 ORDER BY i.family, i.sort_key`},
	{"mac", false, `SELECT x.id, x.mac, v.name, '' FROM port_macs x JOIN port_vlans pv ON pv.id = x.port_vlan_id JOIN ports p ON p.id = pv.port_id JOIN vlans v ON v.id = pv.vlan_id WHERE p.member_id = ?1 ORDER BY x.mac`},
	{"user", false, `SELECT u.id, u.username, u.name, CASE WHEN EXISTS (SELECT 1 FROM memberships o WHERE o.user_id = u.id AND o.member_id <> ms.member_id) THEN 'keeps_account' ELSE 'loses_account' END
		FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE ms.member_id = ?1 AND ms.role <> 'operator' ORDER BY u.username`},
	{"api_key", false, `SELECT k.id, k.description, u.username, '' FROM api_keys k JOIN memberships ms ON ms.id = k.membership_id JOIN users u ON u.id = ms.user_id WHERE ms.member_id = ?1 ORDER BY k.id`},
	{"contact", false, `SELECT id, name, coalesce(email,''), '' FROM contacts WHERE member_id = ?1 ORDER BY name`},
	{"note", false, `SELECT id, title, substr(updated_at, 1, 10), '' FROM member_notes WHERE member_id = ?1 ORDER BY updated_at DESC`},
	{"document", false, `SELECT d.id, d.name, coalesce(f.name,''), '' FROM documents d LEFT JOIN document_folders f ON f.id = d.folder_id WHERE d.member_id = ?1 ORDER BY d.name COLLATE NOCASE`},
	{"document_folder", false, `SELECT f.id, f.name, coalesce(u.name,''), '' FROM document_folders f LEFT JOIN document_folders u ON u.id = f.parent_id WHERE f.member_id = ?1 ORDER BY f.name COLLATE NOCASE`},
	{"logo", false, `SELECT id, original_name, width || ' × ' || height, '' FROM member_logos WHERE member_id = ?1`},
	{"invitation", false, `SELECT id, email, name, CASE WHEN expires_at < strftime('%Y-%m-%dT%H:%M:%SZ','now') THEN 'expired' ELSE '' END FROM invitations WHERE member_id = ?1 ORDER BY email`},
	{"tag", false, `SELECT t.id, t.label, '', '' FROM member_tags x JOIN tags t ON t.id = x.tag_id WHERE x.member_id = ?1 ORDER BY t.label COLLATE NOCASE`},
	{"resold_before", false, `SELECT m.id, m.name, coalesce('AS' || m.asn, ''), 'left,unlinked' FROM members m WHERE m.reseller_id = ?1 AND ` + membersState("m") + ` = 'left' ORDER BY m.name`},
	{"past_cross_connect", false, `SELECT id, coalesce(json_extract(snapshot,'$.panel') || ' ' || json_extract(snapshot,'$.name'), ''), coalesce(json_extract(snapshot,'$.ceasedOn'),''), 'stays_with_port' FROM patch_history WHERE member_id = ?1 AND lead_id IS NULL ORDER BY id DESC`},
	{"rs_rule", false, `SELECT r.id, '#' || r.position, '', r.stage FROM rs_rules r WHERE r.member_id = ?1 AND ` + rulesOnce + ` ORDER BY r.stage DESC, r.position`},
	{"rs_rule_elsewhere", false, `SELECT r.id, m.name || ' #' || r.position, '', r.stage FROM rs_rules r JOIN members m ON m.id = r.member_id WHERE r.peer_id = ?1 AND ` + rulesOnce + ` ORDER BY m.name, r.stage DESC, r.position`},
	// Not something to take back, but who still exchanges traffic directly.
	{"bgp_session", false, `SELECT m.id, m.name, group_concat(DISTINCT v.name) || ', ' || substr(max(s.last_seen), 1, 10), '' FROM (
			SELECT s.vlan_id, s.last_seen, CASE WHEN s.low_id IN (a.ipv4_id, a.ipv6_id) THEN s.high_id ELSE s.low_id END AS other
			FROM ports p JOIN port_vlans a ON a.port_id = p.id JOIN bgp_sessions s ON s.low_id = a.ipv4_id OR s.low_id = a.ipv6_id OR s.high_id = a.ipv4_id OR s.high_id = a.ipv6_id WHERE p.member_id = ?1) s
		JOIN port_vlans b ON b.ipv4_id = s.other OR b.ipv6_id = s.other JOIN ports q ON q.id = b.port_id JOIN members m ON m.id = q.member_id JOIN vlans v ON v.id = s.vlan_id WHERE m.id <> ?1 GROUP BY m.id ORDER BY m.name`},
	{"peering", false, peeringHeld("member_id", "partner_id")},
	{"peering_elsewhere", false, peeringHeld("partner_id", "member_id")},
	{"atlas_probe", false, `SELECT id, '#' || probe, coalesce(address_v4, address_v6, ''), '' FROM atlas_probes WHERE member_id = ?1 ORDER BY probe`},
	{"atlas_run", false, `SELECT r.id, coalesce(v.name, r.vlan) || ', IPv' || r.family, substr(r.scheduled_at, 1, 10), '' FROM atlas_runs r LEFT JOIN vlans v ON v.id = r.vlan_id WHERE r.id IN (SELECT run_id FROM atlas_measurements WHERE source_id = ?1 OR target_id = ?1) ORDER BY r.id DESC`},
	{"peering_template", false, `SELECT CASE language WHEN 'en' THEN 1 ELSE 2 END, subject, '', language FROM peering_templates WHERE member_id = ?1 ORDER BY language`},
}

// peeringHeld lists the members with whom there are notes or past requests.
// one is the column of the member that leaves, other that of the counterpart.
func peeringHeld(one, other string) string {
	return `SELECT m.id, m.name, coalesce('AS' || m.asn, ''), coalesce((SELECT nullif(mark, 'auto') FROM peering_partners WHERE ` + one + ` = ?1 AND ` + other + ` = m.id), '') FROM members m
		WHERE m.id IN (SELECT ` + other + ` FROM peering_partners WHERE ` + one + ` = ?1 UNION SELECT ` + other + ` FROM peering_history WHERE ` + one + ` = ?1) ORDER BY m.name`
}

// membersStay names the kinds that a deletion leaves in place.
var membersStay = []string{"resold_before", "past_cross_connect"}

func membersHeld(ctx context.Context, q membersQuerier, id int64) ([]MemberHolding, error) {
	out := []MemberHolding{}
	for _, h := range membersHoldings {
		x := MemberHolding{Kind: h.kind, Blocks: h.blocks, Stays: slices.Contains(membersStay, h.kind)}
		if err := q.QueryRowContext(ctx, `SELECT count(*) FROM (`+h.query+`)`, id).Scan(&x.Total); err != nil {
			return nil, err
		}
		if x.Total == 0 {
			continue
		}
		rs, err := q.QueryContext(ctx, h.query+` LIMIT 100`, id)
		if x.Items, err = collect(rs, err, func(rs *sql.Rows, i *MemberHoldingItem) error { return rs.Scan(&i.ID, &i.Label, &i.Detail, &i.State) }); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, nil
}

func (a *API) membersOffboarding(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if _, err := membersGet(r.Context(), a.DB, id, 0); err != nil {
		return err
	}
	held, err := membersHeld(r.Context(), a.DB, id)
	if err != nil {
		return err
	}
	clear := true
	for _, h := range held {
		clear = clear && !h.Blocks
	}
	measured, err := a.trafficHeld(r.Context(), id)
	if err != nil {
		return err
	}
	held = append(held, measured...)
	if measured, err = a.latencyHeld(r.Context(), id); err != nil {
		return err
	}
	held = append(held, measured...)
	return httpx.JSON(w, 200, map[string]any{"items": held, "canDelete": clear})
}

// membersDelete removes a member for good. Closing the membership with a leave
// date is the normal way out, so this asks for the short name in return.
func (a *API) membersDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct{ Confirm string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		m, err := membersGet(ctx, tx, id, identity.From(ctx).UserID)
		if err != nil {
			return err
		}
		if strings.TrimSpace(in.Confirm) != m.ShortName {
			return httpx.Invalid(map[string]string{"confirm": "mismatch"})
		}
		held, err := membersHeld(ctx, tx, id)
		if err != nil {
			return err
		}
		var blockers []Blocker
		removed := map[string]any{}
		for _, h := range held {
			if !h.Stays {
				removed["removed."+h.Kind] = h.Total
			}
			if h.Blocks {
				for _, i := range h.Items {
					blockers = append(blockers, Blocker{Kind: h.Kind, ID: i.ID, Label: i.Label})
				}
			}
		}
		if len(blockers) > 0 {
			return &httpx.Error{Status: 409, Code: "in_use", Message: "This member still holds resources", Details: blockers}
		}
		for _, q := range []string{
			// Members resold in the past must not keep this record alive.
			`UPDATE members SET reseller_id = NULL, version = version + 1 WHERE reseller_id = ?1`,
			// The history belongs to the port and keeps the name as text.
			`UPDATE patch_history SET member_id = NULL WHERE member_id = ?1`,
			`DELETE FROM users WHERE id IN (SELECT user_id FROM memberships WHERE member_id = ?1) AND NOT EXISTS (SELECT 1 FROM memberships o WHERE o.user_id = users.id AND o.member_id <> ?1)`,
			`DELETE FROM members WHERE id = ?1`,
		} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				if strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
					return &httpx.Error{Status: 409, Code: "in_use", Message: "Other records still use this member", Details: []Blocker{}}
				}
				return err
			}
		}
		before, err := membersFlat(m.MemberFields)
		if err != nil {
			return err
		}
		for k, v := range removed {
			before[k] = v
		}
		return audit(ctx, tx, "delete", "member", id, id, m.Name, membersWithout(before), nil)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// MemberEvent is one line of a member's history.
type MemberEvent struct {
	ID       int64           `json:"id"`
	At       string          `json:"at"`
	Actor    string          `json:"actor"`
	Behalf   string          `json:"onBehalfOf"`
	Action   string          `json:"action"`
	Entity   string          `json:"entity"`
	EntityID *int64          `json:"entityId"`
	Summary  string          `json:"summary"`
	Changes  json.RawMessage `json:"changes"`
}

func (a *API) membersActivity(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if _, err := membersGet(r.Context(), a.DB, id, 0); err != nil {
		return err
	}
	q := parseList(r, map[string]string{"at": "l.id DESC"}, "at")
	page := Page[MemberEvent]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM audit_log WHERE member_id = ?`, id).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT l.id, l.at, `+auditActor+`, `+auditBehalf+`, l.action, l.entity, l.entity_id, l.summary, l.changes
		FROM audit_log l LEFT JOIN users u ON u.id = l.actor_id LEFT JOIN users b ON b.id = l.on_behalf_of WHERE l.member_id = ? ORDER BY l.id DESC LIMIT ? OFFSET ?`, id, q.Limit, q.Offset)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, e *MemberEvent) error {
		var changes string
		err := rs.Scan(&e.ID, &e.At, &e.Actor, &e.Behalf, &e.Action, &e.Entity, &e.EntityID, &e.Summary, &changes)
		e.Changes = json.RawMessage(changes)
		return err
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}
