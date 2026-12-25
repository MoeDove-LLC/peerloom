package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/jobs"
	"peerloom/internal/mail"
	"peerloom/internal/settings"
)

// QueueItem is something an operator should look at. Reason is a code when one
// kind has several causes.
type QueueItem struct {
	ID       int64    `json:"id"`
	Title    string   `json:"title"`
	Detail   []string `json:"detail"`
	Reason   string   `json:"reason,omitempty"`
	Since    string   `json:"since,omitempty"`
	Slug     string   `json:"slug,omitempty"`
	MemberID int64    `json:"memberId,omitempty"`
	PortID   int64    `json:"portId,omitempty"`
	// Code names the cause: how a switch or registry failed. Raw is what it
	// said, for the details.
	Code   string       `json:"code,omitempty"`
	Raw    string       `json:"raw,omitempty"`
	Result *jobs.Result `json:"result,omitempty"` // of a job
}

type queueGroup struct {
	Kind  string      `json:"kind"`
	Total int         `json:"total"`
	Items []QueueItem `json:"items"`
}

type queueLimits struct {
	RouterStaleHours, RouterStuckMinutes, SwitchStaleMinutes, IrrStaleHours, LeavingDays, KeyExpiryDays int
	SetupList                                                                                           bool
}

// queueSource computes one kind of item. Its query returns id, title, two
// details, reason, since, slug, member, port and the total number of rows.
type queueSource struct {
	kind  string
	query string
	args  []any
	need  [2]string // table and column that must exist
	// cause says that the second detail is what went wrong, as "code: raw text".
	// The page explains codes; raw text alone has none.
	cause bool
}

var queueCode = regexp.MustCompile(`(?s)^([a-z_]+)(?:: (.*))?$`)

var queueCurrent = `(m.joined_on IS NULL OR m.joined_on <= ` + settings.Today + `) AND (m.left_on IS NULL OR m.left_on >= ` + settings.Today + `) AND m.status <> 'suspended'`

// queueSources is in the order operators should act.
func queueSources(l queueLimits, now time.Time, user int64) []queueSource {
	ago := func(d time.Duration) string { return platformStamp(now.Add(-d)) }
	hours, minutes := func(n int) time.Duration { return time.Duration(n) * time.Hour }, func(n int) time.Duration { return time.Duration(n) * time.Minute }
	// A router that waits for its partner is listed only once its configuration
	// is old. The partner is the one to look at, even when it is paused.
	router := func(kind, detail, reason, since, where string, args ...any) queueSource {
		return queueSource{kind: kind, query: `SELECT r.id, r.name, ` + detail + `, ` + reason + `, coalesce(` + since + `,''), r.handle, 0, 0, count(*) OVER () FROM routers r JOIN vlans v ON v.id = r.vlan_id
			WHERE ` + where + ` ORDER BY ` + since + `, r.id`, args: args}
	}
	open, place, paused := `(r.paused = 0 OR `+routingHoldsUp+`) AND `+routingPhase, `r.handle, v.name`, `iif(r.paused, 'paused', '')`
	failed := router("router_failed", `r.handle || ' · ' || v.name, coalesce(r.last_error_stage,'') || ': ' || r.last_error`, paused, "r.last_error_at", open+` = 'failed'`)
	failed.cause = true
	return []queueSource{
		failed,
		router("router_stuck", place, paused, "r.update_started_at", open+` IN ('stuck','updating') AND r.update_started_at < ?1`, ago(minutes(l.RouterStuckMinutes))),
		router("router_stale", place, `CASE WHEN r.updated_at IS NULL THEN 'never' WHEN `+routingState+` = 'waiting' THEN 'waiting' ELSE '' END`, "r.updated_at", routingState+` IN ('never','fetched','waiting','stale','current') AND coalesce(r.updated_at,'') < ?1`, ago(hours(l.RouterStaleHours))),
		router("router_older", place, `''`, "r.updated_at", routingState+` = 'older'`),
		{kind: "switch_unreachable", cause: true, query: `SELECT s.id, s.name, f.name, coalesce(s.last_poll_error,''), CASE WHEN coalesce(s.last_poll_error,'') <> '' THEN 'error' WHEN s.last_polled_at IS NULL THEN 'never' ELSE 'old' END, coalesce(s.last_polled_at,''), '', 0, 0, count(*) OVER ()
			FROM switches s JOIN racks k ON k.id = s.rack_id JOIN facilities f ON f.id = k.facility_id WHERE s.active = 1 AND s.poll = 1 AND (coalesce(s.last_poll_error,'') <> '' OR coalesce(s.last_polled_at,'') < ?1) ORDER BY s.name`, args: []any{ago(minutes(l.SwitchStaleMinutes))}},
		{kind: "port_down", query: queuePort(portsDown, "sp.last_change_at")},
		{kind: "port_quarantine", query: queuePort(`l.state = 'quarantine'`, "NULL")},
		{kind: "port_awaiting", query: queuePort(`l.state = 'awaitingxconnect'`, "NULL")},
		// Ports of the exchange itself carry core links and need no VLAN.
		{kind: "port_unfinished", query: `SELECT p.id, m.display_name, ` + placeOf + `, '', CASE WHEN NOT EXISTS (SELECT 1 FROM port_links WHERE port_id = p.id) THEN 'no_link' WHEN NOT EXISTS (SELECT 1 FROM port_vlans WHERE port_id = p.id) THEN 'no_vlan' ELSE 'no_address' END,
				p.created_at, m.short_name, m.id, p.id, count(*) OVER () FROM ports p JOIN members m ON m.id = p.member_id WHERE m.kind <> 'internal' AND ` + queueCurrent + `
				AND NOT EXISTS (SELECT 1 FROM port_links l LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id WHERE l.port_id = p.id AND (sp.role IN ('fanout','core') OR EXISTS (SELECT 1 FROM port_links o WHERE o.fanout_link_id = l.id)))
				AND (NOT EXISTS (SELECT 1 FROM port_links WHERE port_id = p.id) OR NOT EXISTS (SELECT 1 FROM port_vlans WHERE port_id = p.id AND (ipv4_enabled = 1 OR ipv6_enabled = 1))) ORDER BY p.created_at`},
		{kind: "xc_connect", query: queuePatch(`'awaiting_xconnect'`, "assigned_on")},
		{kind: "xc_cease", query: queuePatch(`'awaiting_cease'`, "cease_requested_on")},
		{kind: "member_leaving", query: `SELECT m.id, m.display_name, m.left_on, '', CASE WHEN m.left_on < ` + settings.Today + ` THEN 'left' ELSE 'leaving' END, '', m.short_name, m.id, 0, count(*) OVER () FROM members m
			WHERE m.left_on >= ` + settings.Today + ` AND m.left_on <= date(` + settings.Today + `, ?1) OR m.left_on < ` + settings.Today + ` AND (EXISTS (SELECT 1 FROM ports WHERE member_id = m.id) OR EXISTS (SELECT 1 FROM patch_ports WHERE member_id = m.id)) ORDER BY m.left_on`, args: []any{"+" + strconv.Itoa(l.LeavingDays) + " days"}},
		{kind: "rs_unfiltered", query: `SELECT p.id, m.display_name, ` + placeOf + `, '', '', '', m.short_name, m.id, p.id, count(*) OVER () FROM ports p JOIN members m ON m.id = p.member_id WHERE ` + portsUnfiltered + ` AND ` + queueCurrent + ` ORDER BY m.display_name, p.id`},
		{kind: "irr_missing", cause: true, query: `WITH need AS (SELECT DISTINCT m.id, m.display_name, m.short_name, f.family FROM (SELECT 4 AS family UNION SELECT 6) f JOIN port_vlans pv ON CASE f.family WHEN 4 THEN pv.ipv4_enabled ELSE pv.ipv6_enabled END = 1
				JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id WHERE pv.rs_client = 1 AND pv.irr_filter = 1 AND ` + queueCurrent + `),
			state AS (SELECT need.*, r.succeeded_at, coalesce(r.error || coalesce(': ' || nullif(r.detail,''), ''), '') AS error, EXISTS (SELECT 1 FROM irr_prefixes x WHERE x.member_id = need.id AND x.family = need.family) AS filled
				FROM need LEFT JOIN irr_runs r ON r.member_id = need.id AND r.family = need.family AND r.kind = 'prefix')
			SELECT id, display_name, 'IPv' || family, error, CASE WHEN NOT filled THEN 'empty' ELSE 'old' END, coalesce(succeeded_at,''), short_name, id, 0, count(*) OVER () FROM state WHERE NOT filled OR coalesce(succeeded_at,'') < ?1 ORDER BY filled, display_name, family`, args: []any{ago(hours(l.IrrStaleHours))}},
		// A port without any configured address has opted out of the check.
		{kind: "mac_unknown", query: `SELECT DISTINCT p.id, m.display_name, substr(x.mac,1,2)||':'||substr(x.mac,3,2)||':'||substr(x.mac,5,2)||':'||substr(x.mac,7,2)||':'||substr(x.mac,9,2)||':'||substr(x.mac,11,2), ` + placeOf + `, '', x.first_seen, m.short_name, m.id, p.id, count(*) OVER ()
			FROM learned_macs x JOIN ports p ON p.id = x.port_id JOIN members m ON m.id = p.member_id WHERE x.last_seen >= ?1 AND NOT EXISTS (SELECT 1 FROM port_macs c JOIN port_vlans pv ON pv.id = c.port_vlan_id WHERE pv.port_id = x.port_id AND c.vlan_id = x.vlan_id AND c.mac = x.mac)
				AND EXISTS (SELECT 1 FROM port_macs c JOIN port_vlans pv ON pv.id = c.port_vlan_id WHERE pv.port_id = x.port_id AND c.vlan_id = x.vlan_id) ORDER BY x.first_seen DESC`, args: []any{ago(7 * 24 * time.Hour)}},
		{kind: "mail_failed", cause: true, query: `SELECT r.id, m.subject, r.address, CASE WHEN r.error <> '' THEN ': ' || r.error ELSE '' END, r.reason, r.finished_at, '', coalesce(m.member_id,0), 0, count(*) OVER () FROM outbox_recipients r JOIN outbox_mails m ON m.id = r.mail_id WHERE r.status = 'failed' ORDER BY r.id DESC`},
		{kind: "note_unread", need: [2]string{"member_note_reads", "read_at"}, query: `SELECT m.id, m.display_name, n.title, '', '', max(n.updated_at), m.short_name, m.id, 0, count(*) OVER () FROM member_notes n JOIN members m ON m.id = n.member_id LEFT JOIN member_note_reads r ON r.member_id = m.id AND r.user_id = ?1
			WHERE n.author_id IS NOT ?1 AND n.updated_at > max(coalesce(r.read_at, ''), ?2) GROUP BY m.id ORDER BY max(n.updated_at) DESC`, args: []any{user, ago(30 * 24 * time.Hour)}},
		// The id is that of the row in ptr_subnets.
		{kind: "ptr_question", query: `SELECT p.id, coalesce(v.name, p.vlan), p.prefix, '', iif(f.reason = 'held', 'ptr_held', 'ptr_conflict'), min(f.since), '', 0, 0, count(*) OVER () FROM ptr_findings f JOIN ptr_subnets p ON p.id = f.subnet_id LEFT JOIN vlans v ON v.id = p.vlan_id
			WHERE f.state = 'conflict' OR f.reason = 'held' GROUP BY p.id, f.reason = 'held' ORDER BY f.reason = 'held' DESC, p.id`},
		{kind: "ptr_failed", query: `SELECT p.id, coalesce(v.name, p.vlan), p.prefix, '', CASE WHEN p.problem IN ('no_zone','overlap') THEN 'ptr_' || p.problem ELSE 'ptr_records' END, coalesce(p.problem_since, p.compared_at, ''), '', 0, 0, count(*) OVER () FROM ptr_subnets p LEFT JOIN vlans v ON v.id = p.vlan_id
			WHERE p.problem IN ('no_zone','overlap') AND p.problem_since < ?1 OR EXISTS (SELECT 1 FROM ptr_findings WHERE subnet_id = p.id AND state = 'failed' AND since < ?1) ORDER BY p.id`, args: []any{ago(time.Hour)}},
		// The id is that of the owner, who has to replace the key.
		{kind: "key_expiring", query: `SELECT u.id, k.description, u.username, m.display_name, '', k.expires_at, '', m.id, 0, count(*) OVER () FROM api_keys k JOIN memberships ms ON ms.id = k.membership_id JOIN users u ON u.id = ms.user_id JOIN members m ON m.id = ms.member_id
			WHERE k.expires_at > ?1 AND k.expires_at <= ?2 AND u.disabled = 0 ORDER BY k.expires_at`, args: []any{platformStamp(now), platformStamp(now.AddDate(0, 0, l.KeyExpiryDays))}},
		{kind: "app_password_expiring", query: `SELECT u.id, p.description, u.username, '', iif(p.devices, 'devices', ''), p.expires_at, '', 0, 0, count(*) OVER () FROM app_passwords p JOIN users u ON u.id = p.user_id
			WHERE p.expires_at > ?1 AND p.expires_at <= ?2 AND u.disabled = 0 AND coalesce((SELECT json_extract(value, '$.appPasswords') FROM settings WHERE key = 'security'), 1) ORDER BY p.expires_at`, args: []any{platformStamp(now), platformStamp(now.AddDate(0, 0, l.KeyExpiryDays))}},
	}
}

// queuePort gives one line for each port with such links, naming those links only.
func queuePort(links, since string) string {
	return `SELECT p.id, m.display_name, coalesce(group_concat(s.name || ' ' || sp.name, ', ' ORDER BY l.id), ''), '', '', coalesce(min(` + since + `), ''), m.short_name, m.id, p.id, count(*) OVER ()
		FROM port_links l JOIN ports p ON p.id = l.port_id JOIN members m ON m.id = p.member_id LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id LEFT JOIN switches s ON s.id = sp.switch_id WHERE ` + links + ` GROUP BY p.id ORDER BY p.id`
}

func queuePatch(state, since string) string {
	return `SELECT x.id, coalesce(m.display_name, x.description, ''), ` + patchPlaceSQL("x") + `, coalesce(x.colo_circuit_ref,''), '', coalesce(x.` + since + `,''), coalesce(m.short_name,''), coalesce(m.id,0), 0, count(*) OVER ()
		FROM patch_ports x JOIN patch_panels pp ON pp.id = x.panel_id LEFT JOIN members m ON m.id = x.member_id WHERE x.pair_of_id IS NULL AND x.state = ` + state + ` ORDER BY x.` + since + `, x.id`
}

// platformQueue lists what needs attention, computed from the data each time
// so nothing has to be ticked off. ?kind= returns up to 200 of one kind.
func (a *API) platformQueue(w http.ResponseWriter, r *http.Request) error {
	ctx, now := r.Context(), platformNow()
	var l queueLimits
	if err := settings.Read(ctx, a.DB, "queue", &l); err != nil {
		return err
	}
	only, limit := r.URL.Query().Get("kind"), 5
	if only != "" {
		limit = 200
	}
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	groups := []queueGroup{}
	for _, s := range queueSources(l, now, identity.From(ctx).UserID) {
		if only != "" && s.kind != only {
			continue
		}
		if s.need[0] != "" {
			if ok, err := platformHas(ctx, tx, s.need[0], s.need[1]); err != nil {
				return err
			} else if !ok {
				continue
			}
		}
		g := queueGroup{Kind: s.kind}
		rs, err := tx.QueryContext(ctx, s.query+` LIMIT `+strconv.Itoa(limit), s.args...)
		if g.Items, err = collect(rs, err, func(rs *sql.Rows, x *QueueItem) error {
			var d1, d2 string
			err := rs.Scan(&x.ID, &x.Title, &d1, &d2, &x.Reason, &x.Since, &x.Slug, &x.MemberID, &x.PortID, &g.Total)
			if s.cause {
				if m := queueCode.FindStringSubmatch(d2); m != nil {
					x.Code, x.Raw = m[1], m[2]
				} else {
					x.Raw = strings.TrimPrefix(d2, ": ")
				}
				d2 = ""
			}
			x.Detail = slices.DeleteFunc([]string{d1, d2}, func(s string) bool { return s == "" })
			return err
		}); err != nil {
			return err
		}
		if g.Total > 0 {
			groups = append(groups, g)
		}
	}
	if only == "" || only == "job_failed" {
		list, err := jobs.List(ctx, tx, now)
		if err != nil {
			return err
		}
		g := queueGroup{Kind: "job_failed", Items: []QueueItem{}}
		for _, j := range list {
			x := QueueItem{Title: j.Name, Detail: []string{}, Since: j.FinishedAt}
			switch {
			case j.Overdue:
				x.Reason, x.Since = "overdue", j.NextRunAt
			case j.Status == "failed" || j.Status == "interrupted":
				x.Reason, x.Result, x.Raw = j.Status, j.Result, j.Message
			default:
				continue
			}
			if g.Total++; len(g.Items) < limit {
				g.Items = append(g.Items, x)
			}
		}
		if g.Total > 0 {
			groups = append(groups, g)
		}
	}
	var figures struct {
		Members   int   `json:"members"`
		Connected int   `json:"connectedPorts"`
		Capacity  int64 `json:"capacityMbps"`
	}
	// As on the page of figures. Each number leads to a list with as many entries.
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM members m WHERE `+figuresMember).Scan(&figures.Members); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(DISTINCT p.id), coalesce(sum(coalesce(l.rate_limit_mbps, l.speed_mbps, sp.speed_mbps, 0)),0)`+figuresLinks).Scan(&figures.Connected, &figures.Capacity); err != nil {
		return err
	}
	reply := map[string]any{"groups": groups, "figures": figures, "checkedAt": platformStamp(now)}
	if only == "" {
		steps, ready, err := a.setupList(ctx, tx)
		if err != nil {
			return err
		}
		if ready && !l.SetupList || !slices.ContainsFunc(steps, func(s setupStep) bool { return !s.Done }) {
			steps = []setupStep{}
		}
		reply["setup"] = map[string]any{"steps": steps, "ready": ready}
	}
	return httpx.JSON(w, 200, reply)
}

type setupStep struct {
	Step     string `json:"step"`
	Done     bool   `json:"done"`
	Optional bool   `json:"optional"` // members can be connected without it
}

// setupNeeds is what an exchange has to have before it can connect a member,
// in the order in which one thing builds on the other. The interface knows the
// page of every step (web/src/pages/platform/setup.ts).
var setupNeeds = []struct {
	step, done string
	optional   bool
}{
	{"facility", `EXISTS (SELECT 1 FROM facilities)`, false},
	{"rack", `EXISTS (SELECT 1 FROM racks)`, false},
	{"infrastructure", `EXISTS (SELECT 1 FROM infrastructures)`, false},
	{"switch", `EXISTS (SELECT 1 FROM switches)`, false},
	{"panel", `EXISTS (SELECT 1 FROM patch_panels)`, true},
	{"vlan", `EXISTS (SELECT 1 FROM subnets)`, false},
	{"irr", setupIRR, true},
	{"router", `EXISTS (SELECT 1 FROM routers WHERE kind = 'server')`, true},
	{"member", `EXISTS (SELECT 1 FROM members WHERE kind <> 'internal')`, false},
	{"port", `EXISTS (SELECT 1 FROM ports p JOIN members m ON m.id = p.member_id WHERE m.kind <> 'internal')`, false},
}

// setupIRR is true when route servers have a registry to ask about every member:
// a default source, or one that each member they filter chose for itself.
const setupIRR = `EXISTS (SELECT 1 FROM irr_sources s JOIN settings x ON x.key = 'irr' AND json_extract(x.value, '$.defaultSourceId') = s.id)
	OR EXISTS (SELECT 1 FROM members WHERE irr_source_id IS NOT NULL) AND NOT EXISTS (SELECT 1 FROM members m WHERE m.irr_source_id IS NULL AND ` + routingIRRClient + `)`

// setupList tells what of a new exchange is there. ready means that nothing
// necessary is missing.
func (a *API) setupList(ctx context.Context, tx *sql.Tx) (steps []setupStep, ready bool, err error) {
	// Without a time zone days are counted in UTC, which is wrong for most.
	var named bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM settings WHERE key = 'exchange' AND value ->> 'supportEmail' <> '' AND value ->> 'timeZone' <> '')`).Scan(&named); err != nil {
		return nil, false, err
	}
	off := mail.Ready(ctx, tx, a.Mail)
	if off != nil && !errors.Is(off, mail.ErrNotConfigured) {
		return nil, false, off
	}
	steps, ready = []setupStep{{"exchange", named, false}, {"mail", off == nil, true}}, true
	for _, n := range setupNeeds {
		s := setupStep{Step: n.step, Optional: n.optional}
		if err := tx.QueryRowContext(ctx, `SELECT `+n.done).Scan(&s.Done); err != nil {
			return nil, false, err
		}
		steps, ready = append(steps, s), ready && (s.Done || n.optional)
	}
	return steps, ready, nil
}

type homeLink struct {
	Place     string `json:"place"`
	SpeedMbps int64  `json:"speedMbps"`
	State     string `json:"state"`
	Down      bool   `json:"down"` // in use, but the switch reports no link
}

type homePort struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Links       []homeLink `json:"links"`
	VLANs       []string   `json:"vlans"`
	Addresses   []string   `json:"addresses"`
	RouteServer bool       `json:"routeServer"`
}

// platformMemberHome summarises the caller's own member. It takes no member
// id, so there is nothing to guess.
func (a *API) platformMemberHome(w http.ResponseWriter, r *http.Request) error {
	ctx, p := r.Context(), identity.From(r.Context())
	manager := p.Role.AtLeast(identity.Manager)
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var m struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		ShortName string `json:"shortName"`
		ASN       *int64 `json:"asn"`
		Kind      string `json:"kind"`
		Status    string `json:"status"`
		JoinedOn  string `json:"joinedOn"`
		LeftOn    string `json:"leftOn"`
	}
	var noc, passwordOnly bool
	var managers int
	if err := tx.QueryRowContext(ctx, `SELECT m.id, m.name, m.short_name, m.asn, m.kind, m.status, coalesce(m.joined_on,''), coalesce(m.left_on,''), coalesce(m.noc_email,'') <> '' AND coalesce(m.noc_phone,'') <> '',
			(SELECT count(*) FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE ms.member_id = m.id AND ms.role IN ('manager','operator') AND u.disabled = 0), EXISTS (SELECT 1 FROM users WHERE id = ?2 AND password_hash <> '' AND NOT EXISTS (SELECT 1 FROM totp WHERE user_id = ?2 AND enabled = 1))
		FROM members m WHERE m.id = ?1`, p.MemberID, p.UserID).Scan(&m.ID, &m.Name, &m.ShortName, &m.ASN, &m.Kind, &m.Status, &m.JoinedOn, &m.LeftOn, &noc, &managers, &passwordOnly); err != nil {
		return err
	}

	rs, err := tx.QueryContext(ctx, `SELECT id, coalesce(name,'') FROM ports WHERE member_id = ? ORDER BY id`, p.MemberID)
	ports, err := collect(rs, err, func(rs *sql.Rows, x *homePort) error {
		x.Links, x.VLANs, x.Addresses = []homeLink{}, []string{}, []string{}
		return rs.Scan(&x.ID, &x.Name)
	})
	if err != nil {
		return err
	}
	index := map[int64]*homePort{}
	for i := range ports {
		index[ports[i].ID] = &ports[i]
	}
	rs, err = tx.QueryContext(ctx, `SELECT l.port_id, coalesce(s.name || ' ' || sp.name, ''), coalesce(l.rate_limit_mbps, l.speed_mbps, sp.speed_mbps, 0), l.state, coalesce(`+portsDown+`, 0) FROM port_links l JOIN ports p ON p.id = l.port_id LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id LEFT JOIN switches s ON s.id = sp.switch_id
		WHERE p.member_id = ? ORDER BY l.id`, p.MemberID)
	if _, err = collect(rs, err, func(rs *sql.Rows, l *homeLink) error {
		var id int64
		if err := rs.Scan(&id, &l.Place, &l.SpeedMbps, &l.State, &l.Down); err != nil {
			return err
		}
		index[id].Links = append(index[id].Links, *l)
		return nil
	}); err != nil {
		return err
	}
	rs, err = tx.QueryContext(ctx, `SELECT pv.port_id, v.name, pv.rs_client, CASE pv.ipv4_enabled WHEN 1 THEN coalesce(a4.address,'') ELSE '' END, CASE pv.ipv6_enabled WHEN 1 THEN coalesce(a6.address,'') ELSE '' END
		FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN vlans v ON v.id = pv.vlan_id LEFT JOIN ip_addresses a4 ON a4.id = pv.ipv4_id LEFT JOIN ip_addresses a6 ON a6.id = pv.ipv6_id WHERE p.member_id = ? ORDER BY pv.id`, p.MemberID)
	if _, err = collect(rs, err, func(rs *sql.Rows, _ *struct{}) error {
		var id int64
		var vlan, v4, v6 string
		var client bool
		if err := rs.Scan(&id, &vlan, &client, &v4, &v6); err != nil {
			return err
		}
		x := index[id]
		x.VLANs, x.RouteServer = append(x.VLANs, vlan), x.RouteServer || client
		for _, ip := range []string{v4, v6} {
			if ip != "" {
				x.Addresses = append(x.Addresses, ip)
			}
		}
		return nil
	}); err != nil {
		return err
	}

	var cross struct {
		Total    int `json:"total"`
		Awaiting int `json:"awaiting"`
	}
	var byExchange, byOther int // of those that wait. The member orders the rest itself
	if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(state = 'awaiting_xconnect'),0), coalesce(sum(state = 'awaiting_xconnect' AND owned_by = 'ixp'),0), coalesce(sum(state = 'awaiting_xconnect' AND owned_by NOT IN ('member','ixp')),0)
		FROM patch_ports WHERE member_id = ? AND pair_of_id IS NULL AND state IN ('awaiting_xconnect','connected','awaiting_cease')`, p.MemberID).Scan(&cross.Total, &cross.Awaiting, &byExchange, &byOther); err != nil {
		return err
	}

	type task struct {
		Kind   string `json:"kind"`
		Count  int    `json:"count,omitempty"`
		On     string `json:"on,omitempty"`
		Title  string `json:"title,omitempty"`  // of the newest message
		PortID int64  `json:"portId,omitempty"` // the port it is about, when that is one
		Place  string `json:"place,omitempty"`  // and where it is
	}
	tasks := []task{}
	when := func(on bool, t task) {
		if on {
			tasks = append(tasks, t)
		}
	}
	unread, newest, err := membersUnread(ctx, tx, p.MemberID)
	if err != nil {
		return err
	}
	when(unread > 0, task{Kind: "message", Count: unread, Title: newest})
	when(m.LeftOn != "", task{Kind: "leaving", On: m.LeftOn})
	when(manager && !noc && m.Kind != "associate", task{Kind: "noc_contact"})
	when(manager && managers < 2, task{Kind: "second_manager"})
	when(passwordOnly, task{Kind: "second_factor"})
	bare, err := logoAsked(ctx, tx, p.MemberID)
	if err != nil {
		return err
	}
	when(bare && m.Kind != "associate", task{Kind: "logo"})
	testing := task{Kind: "port_quarantine"}
	for _, p := range ports {
		if i := slices.IndexFunc(p.Links, func(l homeLink) bool { return l.State == "quarantine" }); i >= 0 {
			testing.Count++
			testing.PortID, testing.Place = p.ID, p.Links[i].Place
		}
	}
	if testing.Count > 1 {
		testing.PortID, testing.Place = 0, ""
	}
	when(testing.Count > 0, testing)
	// Ports that wait although no cross-connect is on record. The page of
	// cross-connects would have nothing to say about them.
	rs, err = tx.QueryContext(ctx, `SELECT l.port_id, coalesce(s.name || ' ' || sp.name, '') FROM port_links l JOIN ports p ON p.id = l.port_id LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id LEFT JOIN switches s ON s.id = sp.switch_id
		WHERE p.member_id = ?1 AND l.state = 'awaitingxconnect' AND NOT EXISTS (SELECT 1 FROM patch_ports x WHERE x.member_id = ?1 AND x.state = 'awaiting_xconnect' AND (x.switch_port_id IS NULL OR x.switch_port_id = l.switch_port_id))
		GROUP BY l.port_id ORDER BY l.port_id`, p.MemberID)
	waiting, err := collect(rs, err, func(rs *sql.Rows, x *task) error {
		x.Kind = "port_waiting"
		return rs.Scan(&x.PortID, &x.Place)
	})
	if err != nil {
		return err
	}
	tasks = append(tasks, waiting...)
	own := cross.Awaiting - byExchange - byOther
	when(own > 0, task{Kind: "cross_connect", Count: own})
	when(byExchange > 0, task{Kind: "cross_connect_exchange", Count: byExchange})
	when(byOther > 0, task{Kind: "cross_connect_else", Count: byOther})
	var limits queueLimits
	if err := settings.Read(ctx, tx, "queue", &limits); err != nil {
		return err
	}
	var expiring int
	var first sql.NullString
	now := platformNow()
	if err := tx.QueryRowContext(ctx, `SELECT count(*), min(k.expires_at) FROM api_keys k JOIN memberships ms ON ms.id = k.membership_id WHERE ms.user_id = ? AND k.expires_at > ? AND k.expires_at <= ?`, p.UserID, platformStamp(now), platformStamp(now.AddDate(0, 0, limits.KeyExpiryDays))).Scan(&expiring, &first); err != nil {
		return err
	}
	when(expiring > 0, task{Kind: "key_expiring", Count: expiring, On: first.String})

	type newcomer struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		ShortName string `json:"shortName"`
		ASN       *int64 `json:"asn"`
		JoinedOn  string `json:"joinedOn"`
	}
	rs, err = tx.QueryContext(ctx, `SELECT m.id, m.display_name, m.short_name, m.asn, m.joined_on FROM members m WHERE m.kind <> 'internal' AND m.joined_on IS NOT NULL AND `+queueCurrent+` AND EXISTS (SELECT 1 FROM ports p JOIN port_links l ON l.port_id = p.id WHERE p.member_id = m.id AND l.state = 'connected')
		ORDER BY m.joined_on DESC, m.id DESC LIMIT 5`)
	recent, err := collect(rs, err, func(rs *sql.Rows, x *newcomer) error {
		return rs.Scan(&x.ID, &x.Name, &x.ShortName, &x.ASN, &x.JoinedOn)
	})
	if err != nil {
		return err
	}

	shared, err := a.has(ctx, p, fnDocuments)
	if err != nil {
		return err
	}
	args, marks := []any{p.MemberID}, ""
	for i, role := range documentRoles(p) {
		if i > 0 {
			marks += ","
		}
		args, marks = append(args, role), marks+"?"
	}
	rs, err = tx.QueryContext(ctx, documentRows+` WHERE ? AND (d.member_id IS NULL OR d.member_id = ?) AND d.min_role IN (`+marks+`) ORDER BY d.updated_at DESC, d.id DESC LIMIT 5`, append([]any{shared}, args...)...)
	documents, err := collect(rs, err, func(rs *sql.Rows, d *Document) error { return d.scan(rs) })
	if err != nil {
		return err
	}
	resold, err := membersResold(ctx, tx, p.MemberID)
	if err != nil {
		return err
	}
	who, err := settings.ReadExchange(ctx, tx)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"member": m, "ports": ports, "crossConnects": cross, "tasks": tasks, "recentMembers": recent, "documents": documents, "resold": resold,
		"support": map[string]string{"name": who.SiteName, "email": who.SupportEmail, "phone": who.SupportPhone, "hours": who.SupportHours}})
}
