package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
)

const routingMaxRules = 200

// routingRuleKey is a rule without its identity, for comparing two lists.
func routingRuleKey(x routingRule) string {
	x.ID, x.PeerName, x.PeerASN, x.VLAN = 0, "", nil, ""
	b, _ := json.Marshal(x)
	return string(b)
}

func routingRuleKeys(rules []routingRule) []string {
	out := make([]string, len(rules))
	for i, x := range rules {
		out[i] = routingRuleKey(x)
	}
	return out
}

func routingLoadRules(ctx context.Context, q routingQuerier, member int64, stage string) ([]routingRule, error) {
	rs, err := q.QueryContext(ctx, `SELECT r.id, r.peer_id, r.vlan_id, r.family, r.advertise_prefix, r.receive_prefix, r.advertise, r.receive, r.enabled, coalesce(p.display_name,''), p.asn, coalesce(v.name,'')
		FROM rs_rules r LEFT JOIN members p ON p.id = r.peer_id LEFT JOIN vlans v ON v.id = r.vlan_id WHERE r.member_id = ? AND r.stage = ? ORDER BY r.position`, member, stage)
	return collect(rs, err, func(rs *sql.Rows, x *routingRule) error {
		return rs.Scan(&x.ID, &x.PeerID, &x.VLANID, &x.Family, &x.AdvertisePrefix, &x.ReceivePrefix, &x.Advertise, &x.Receive, &x.Enabled, &x.PeerName, &x.PeerASN, &x.VLAN)
	})
}

// routingRuleBook is everything the rules page shows.
type routingRuleBook struct {
	Member   routingMemberInfo `json:"member"`
	Uses     bool              `json:"usesRouteServers"`
	CanEdit  bool              `json:"canEdit"`
	ByStaff  bool              `json:"byStaff"` // members do not set rules themselves here
	Draft    []routingRule     `json:"draft"`
	Live     []routingRule     `json:"live"`
	Changed  bool              `json:"changed"`
	Added    []routingRule     `json:"added"` // in the draft only
	Removed  []routingRule     `json:"removed"`
	Moved    bool              `json:"moved"` // the shared rules stand in another order
	Effect   []routingChange   `json:"effect"`
	Warnings []routingWarning  `json:"warnings"`
	Where    []routingContext  `json:"where"`
	Servers  []PortRouter      `json:"servers"`  // and collectors, which know no rules
	Revision string            `json:"revision"` // of both lists; publishing repeats it
}

func routingRevision(draft, live []routingRule) string {
	b, _ := json.Marshal([][]string{routingRuleKeys(draft), routingRuleKeys(live)})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// routingLoadBook reads both lists. Where the exchange sets the rules alone, a
// member sees those in force and not what the exchange is preparing: byStaff
// takes them for the draft as well.
func routingLoadBook(ctx context.Context, q routingQuerier, m routingMemberInfo, byStaff bool) (b routingRuleBook, err error) {
	b = routingRuleBook{Member: m, ByStaff: byStaff, Added: []routingRule{}, Removed: []routingRule{}, Where: []routingContext{}, Servers: []PortRouter{}}
	stage := "draft"
	if byStaff {
		stage = "live"
	}
	if b.Draft, err = routingLoadRules(ctx, q, m.ID, stage); err != nil {
		return b, err
	}
	if b.Live, err = routingLoadRules(ctx, q, m.ID, "live"); err != nil {
		return b, err
	}
	at, err := routingAttachments(ctx, q, m.ID)
	if err != nil {
		return b, err
	}
	for _, x := range at {
		if c := (routingContext{x.VLANID, x.VLAN, x.Family}); !slices.Contains(b.Where, c) {
			b.Where = append(b.Where, c)
		}
	}
	b.Uses = len(b.Where) > 0
	draft, live := routingRuleKeys(b.Draft), routingRuleKeys(b.Live)
	b.Changed = !slices.Equal(draft, live)
	only := func(rules []routingRule, keys, other []string) (rest []routingRule, shared []string) {
		left := map[string]int{}
		for _, k := range other {
			left[k]++
		}
		rest = []routingRule{}
		for i, k := range keys {
			if left[k]--; left[k] < 0 {
				rest = append(rest, rules[i])
			} else {
				shared = append(shared, k)
			}
		}
		return rest, shared
	}
	var a, c []string
	b.Added, a = only(b.Draft, draft, live)
	b.Removed, c = only(b.Live, live, draft)
	b.Moved = !slices.Equal(a, c)
	b.Effect = routingEffect(b.Live, b.Draft, b.Where)
	peers, err := routingPeers(ctx, q, m.ID)
	if err != nil {
		return b, err
	}
	here := map[int64]bool{}
	for _, p := range peers {
		here[p.ID] = true
	}
	b.Warnings = routingWarnings(b.Draft, b.Where, here)
	all, err := portRouters(ctx, q, m.ID, 0)
	for _, x := range all {
		known := slices.ContainsFunc(b.Servers, func(o PortRouter) bool { return o.VLANID == x.VLANID && o.Kind == x.Kind && o.Address == x.Address })
		if !known && !x.Quarantine && x.Kind != "as112" {
			b.Servers = append(b.Servers, x)
		}
	}
	b.Revision = routingRevision(b.Draft, b.Live)
	return b, err
}

type routingPeer struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	ASN  int64  `json:"asn"`
}

// routingPeers lists the members that meet this one at a route server.
func routingPeers(ctx context.Context, q routingQuerier, member int64) ([]routingPeer, error) {
	rs, err := q.QueryContext(ctx, `SELECT DISTINCT m.id, m.display_name, m.asn FROM members m JOIN ports p ON p.member_id = m.id JOIN port_vlans pv ON pv.port_id = p.id AND pv.rs_client = 1
		WHERE m.id <> ?1 AND m.asn IS NOT NULL AND m.status <> 'suspended' AND (m.left_on IS NULL OR m.left_on >= `+settings.Today+`)
			AND pv.vlan_id IN (SELECT o.vlan_id FROM port_vlans o JOIN ports op ON op.id = o.port_id JOIN vlans v ON v.id = o.vlan_id WHERE op.member_id = ?1 AND o.rs_client = 1 AND v.private = 0)
		ORDER BY m.display_name, m.id`, member)
	return collect(rs, err, func(rs *sql.Rows, p *routingPeer) error { return rs.Scan(&p.ID, &p.Name, &p.ASN) })
}

func (a *API) routingBook(r *http.Request, m routingMemberInfo) (b routingRuleBook, err error) {
	may, err := a.has(r.Context(), identity.From(r.Context()), fnEditRules)
	if err != nil {
		return b, err
	}
	// One snapshot: the revision must describe exactly the rules beside it.
	tx, err := a.DB.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return b, err
	}
	defer tx.Rollback()
	b, err = routingLoadBook(r.Context(), tx, m, !may)
	b.CanEdit = may && routingCanManage(r) && (b.Uses || routingIsOperator(r))
	return b, err
}

func (a *API) routingRules(operator, manager, viewer chi.Router) {
	viewer, manager = viewer.With(a.needs(fnRules)), manager.With(a.needs(fnEditRules))
	handle(viewer, "GET", "/members/{id}/route-server-rules", func(w http.ResponseWriter, r *http.Request) error {
		m, err := a.routingMember(r)
		if err != nil {
			return err
		}
		b, err := a.routingBook(r, m)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, b)
	})
	handle(viewer, "GET", "/members/{id}/route-server-rules/options", a.routingRuleOptions)
	handle(manager, "POST", "/members/{id}/route-server-rules", func(w http.ResponseWriter, r *http.Request) error { return a.routingSaveRule(w, r, 0) })
	handle(manager, "PUT", "/members/{id}/route-server-rules/order", a.routingOrderRules)
	handle(manager, "POST", "/members/{id}/route-server-rules/publish", func(w http.ResponseWriter, r *http.Request) error {
		return a.routingCopyRules(w, r, "publish", "draft", "live")
	})
	handle(manager, "POST", "/members/{id}/route-server-rules/revert", func(w http.ResponseWriter, r *http.Request) error {
		return a.routingCopyRules(w, r, "revert", "live", "draft")
	})
	handle(manager, "PUT", "/members/{id}/route-server-rules/{rule}", func(w http.ResponseWriter, r *http.Request) error {
		rule, err := strconv.ParseInt(chi.URLParam(r, "rule"), 10, 64)
		if err != nil || rule < 1 {
			return httpx.NotFound("Rule")
		}
		return a.routingSaveRule(w, r, rule)
	})
	handle(manager, "DELETE", "/members/{id}/route-server-rules/{rule}", func(w http.ResponseWriter, r *http.Request) error {
		rule, err := strconv.ParseInt(chi.URLParam(r, "rule"), 10, 64)
		if err != nil || rule < 1 {
			return httpx.NotFound("Rule")
		}
		return a.routingEditRules(w, r, "delete", nil, func(ctx context.Context, tx *sql.Tx, m routingMemberInfo, draft []routingRule) error {
			if !slices.ContainsFunc(draft, func(x routingRule) bool { return x.ID == rule }) {
				return httpx.NotFound("Rule")
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM rs_rules WHERE id = ?`, rule)
			return err
		})
	})
	handle(operator, "GET", "/route-server-members", a.routingServerMembers)
}

func (a *API) routingRuleOptions(w http.ResponseWriter, r *http.Request) error {
	m, err := a.routingMember(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	at, err := routingAttachments(ctx, a.DB, m.ID)
	if err != nil {
		return err
	}
	type vlan struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	vlans := []vlan{}
	for _, x := range at {
		if v := (vlan{x.VLANID, x.VLAN}); !slices.Contains(vlans, v) {
			vlans = append(vlans, v)
		}
	}
	peers, err := routingPeers(ctx, a.DB, m.ID)
	if err != nil {
		return err
	}
	set, err := routingLoadSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	// Suggestions for "what I announce". Beyond a few hundred, typing is faster.
	prefixes := map[string][]string{}
	for _, family := range []string{"4", "6"} {
		rs, err := a.DB.QueryContext(ctx, `SELECT prefix FROM irr_prefixes WHERE member_id = ? AND family = ? ORDER BY prefix LIMIT 500`, m.ID, family)
		if prefixes[family], err = collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) }); err != nil {
			return err
		}
	}
	return httpx.JSON(w, 200, map[string]any{"vlans": vlans, "peers": peers, "prefixes": prefixes, "maxLen4": set.MaxLen4, "maxLen6": set.MaxLen6})
}

// routingEditRules runs one change of the draft and answers with the new book.
// in receives the request body once the caller is known to be allowed.
func (a *API) routingEditRules(w http.ResponseWriter, r *http.Request, action string, in any, change func(context.Context, *sql.Tx, routingMemberInfo, []routingRule) error) error {
	m, err := a.routingMember(r)
	if err != nil {
		return err
	}
	if in != nil {
		if err := httpx.Decode(w, r, in); err != nil {
			return err
		}
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		draft, err := routingLoadRules(ctx, tx, m.ID, "draft")
		if err != nil {
			return err
		}
		if err := change(ctx, tx, m, draft); err != nil {
			return err
		}
		after, err := routingLoadRules(ctx, tx, m.ID, "draft")
		if err != nil {
			return err
		}
		return audit(ctx, tx, action, "route_server_rule_draft", m.ID, m.ID, m.Name, routingRuleList{draft}, routingRuleList{after})
	})
	if err != nil {
		return err
	}
	b, err := a.routingBook(r, m)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, b)
}

type routingRuleList struct {
	Rules []routingRule `json:"rules"`
}

func (a *API) routingSaveRule(w http.ResponseWriter, r *http.Request, id int64) error {
	var in struct {
		routingRule
		Before *int64 `json:"before"` // place a new rule above this one
	}
	action := "create"
	if id != 0 {
		action = "update"
	}
	return a.routingEditRules(w, r, action, &in, func(ctx context.Context, tx *sql.Tx, m routingMemberInfo, draft []routingRule) error {
		at, err := routingAttachments(ctx, tx, m.ID)
		if err != nil {
			return err
		}
		if len(at) == 0 && !routingIsOperator(r) {
			return routingFail(409, "no_route_server", "This member has no route-server session")
		}
		x := in.routingRule
		if err := x.validate(ctx, tx, m, at, routingIsOperator(r)); err != nil {
			return err
		}
		if id != 0 {
			if !slices.ContainsFunc(draft, func(o routingRule) bool { return o.ID == id }) {
				return httpx.NotFound("Rule")
			}
			_, err := tx.ExecContext(ctx, `UPDATE rs_rules SET peer_id=?, vlan_id=?, family=?, advertise_prefix=?, receive_prefix=?, advertise=?, receive=?, enabled=? WHERE id = ?`,
				x.PeerID, x.VLANID, x.Family, x.AdvertisePrefix, x.ReceivePrefix, x.Advertise, x.Receive, x.Enabled, id)
			return err
		}
		if len(draft) >= routingMaxRules {
			return routingFail(409, "too_many_rules", "The list is full. Remove rules that are no longer needed")
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO rs_rules (member_id, stage, position, peer_id, vlan_id, family, advertise_prefix, receive_prefix, advertise, receive, enabled)
			VALUES (?1,'draft',(SELECT coalesce(max(position),0)+1 FROM rs_rules WHERE member_id = ?1 AND stage = 'draft'),?2,?3,?4,?5,?6,?7,?8,?9) RETURNING id`,
			m.ID, x.PeerID, x.VLANID, x.Family, x.AdvertisePrefix, x.ReceivePrefix, x.Advertise, x.Receive, x.Enabled).Scan(&x.ID); err != nil {
			return err
		}
		if in.Before == nil {
			return nil
		}
		ids := []int64{}
		for _, o := range draft {
			if o.ID == *in.Before {
				ids = append(ids, x.ID)
			}
			ids = append(ids, o.ID)
		}
		if len(ids) == len(draft) {
			return httpx.NotFound("Rule")
		}
		return routingPlaceRules(ctx, tx, ids)
	})
}

func (x *routingRule) validate(ctx context.Context, tx *sql.Tx, m routingMemberInfo, at []routingAttachment, operator bool) error {
	set, err := routingLoadSettings(ctx, tx)
	if err != nil {
		return err
	}
	c := check{}
	if x.Family != nil && *x.Family != 4 && *x.Family != 6 {
		c["family"] = "choice"
	} else {
		routingRulePrefix(c, "advertisePrefix", &x.AdvertisePrefix, x.Family, set)
		routingRulePrefix(c, "receivePrefix", &x.ReceivePrefix, x.Family, set)
	}
	for field, v := range map[string]*string{"advertise": x.Advertise, "receive": x.Receive} {
		if v != nil {
			routingOneOf(c, field, *v, routingAsIs, "deny", "prepend1", "prepend2", "prepend3")
		}
	}
	if x.Advertise == nil && x.Receive == nil {
		c["advertise"] = "no_action"
	}
	// A prefix on a side without an action would be silently ignored.
	if x.Advertise == nil && x.AdvertisePrefix != nil {
		c["advertisePrefix"] = "needs_action"
	}
	if x.Receive == nil && x.ReceivePrefix != nil {
		c["receivePrefix"] = "needs_action"
	}
	if x.PeerID != nil {
		var asn sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT asn FROM members WHERE id = ?`, *x.PeerID).Scan(&asn)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			c["peerId"] = "missing"
		case err != nil:
			return err
		case *x.PeerID == m.ID:
			c["peerId"] = "self"
		case !asn.Valid:
			c["peerId"] = "no_asn"
		}
	}
	if x.VLANID != nil && !slices.ContainsFunc(at, func(o routingAttachment) bool { return o.VLANID == *x.VLANID }) {
		var found bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM vlans WHERE id = ?)`, *x.VLANID).Scan(&found); err != nil {
			return err
		}
		if !found || !operator {
			c["vlanId"] = "missing"
		}
	}
	return c.err()
}

// routingPlaceRules numbers the rules in the given order. The first pass moves
// them out of the way, because two rules may not share a position.
func routingPlaceRules(ctx context.Context, tx *sql.Tx, ids []int64) error {
	for _, q := range []string{`UPDATE rs_rules SET position = -?1 WHERE id = ?2`, `UPDATE rs_rules SET position = ?1 WHERE id = ?2`} {
		for i, id := range ids {
			if _, err := tx.ExecContext(ctx, q, i+1, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *API) routingOrderRules(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	return a.routingEditRules(w, r, "reorder", &in, func(ctx context.Context, tx *sql.Tx, _ routingMemberInfo, draft []routingRule) error {
		have := []int64{}
		for _, x := range draft {
			have = append(have, x.ID)
		}
		slices.Sort(have)
		if !slices.Equal(have, slices.Sorted(slices.Values(in.IDs))) {
			return routingFail(409, "rules_changed", "Somebody else changed these rules. Reload and try again")
		}
		return routingPlaceRules(ctx, tx, in.IDs)
	})
}

// routingCopyRules makes one stage equal to the other. The revision proves
// that the person has seen what is being replaced.
func (a *API) routingCopyRules(w http.ResponseWriter, r *http.Request, action, from, to string) error {
	m, err := a.routingMember(r)
	if err != nil {
		return err
	}
	var in struct {
		Revision string `json:"revision"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		source, err := routingLoadRules(ctx, tx, m.ID, from)
		if err != nil {
			return err
		}
		target, err := routingLoadRules(ctx, tx, m.ID, to)
		if err != nil {
			return err
		}
		draft, live := source, target
		if from == "live" {
			draft, live = target, source
		}
		if routingRevision(draft, live) != in.Revision {
			return routingFail(409, "rules_changed", "Somebody else changed these rules. Reload and try again")
		}
		if slices.Equal(routingRuleKeys(draft), routingRuleKeys(live)) {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM rs_rules WHERE member_id = ? AND stage = ?`, m.ID, to); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rs_rules (member_id, stage, position, peer_id, vlan_id, family, advertise_prefix, receive_prefix, advertise, receive, enabled)
			SELECT member_id, ?2, row_number() OVER (ORDER BY position), peer_id, vlan_id, family, advertise_prefix, receive_prefix, advertise, receive, enabled FROM rs_rules WHERE member_id = ?1 AND stage = ?3`, m.ID, to, from); err != nil {
			return err
		}
		return audit(ctx, tx, action, "route_server_rules", m.ID, m.ID, m.Name, routingRuleList{target}, routingRuleList{source})
	})
	if err != nil {
		return err
	}
	b, err := a.routingBook(r, m)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, b)
}

// routingServerMembers lists who uses the route servers or has rules for them.
func (a *API) routingServerMembers(w http.ResponseWriter, r *http.Request) error {
	type row struct {
		routingMemberInfo
		Draft   int  `json:"draft"`
		Live    int  `json:"live"`
		Changed bool `json:"changed"`
	}
	ctx := r.Context()
	q := parseList(r, map[string]string{"name": "m.display_name", "asn": "m.asn", "live": "4"}, "name")
	const where = ` FROM members m WHERE (EXISTS (SELECT 1 FROM rs_rules WHERE member_id = m.id) OR EXISTS (SELECT 1 FROM port_vlans pv JOIN ports p ON p.id = pv.port_id WHERE p.member_id = m.id AND pv.rs_client = 1))
		AND (?2 = 0 OR EXISTS (SELECT 1 FROM rs_rules WHERE member_id = m.id)) AND (m.display_name LIKE ?1 ESCAPE '\' OR 'AS' || m.asn LIKE ?1 ESCAPE '\')`
	page := Page[row]{}
	rules := r.URL.Query().Get("rules") == "1"
	if err := a.DB.QueryRowContext(ctx, `SELECT count(*)`+where, q.Search, rules).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT m.id, m.display_name, m.asn, (SELECT count(*) FROM rs_rules WHERE member_id = m.id AND stage = 'live'), (SELECT count(*) FROM rs_rules WHERE member_id = m.id AND stage = 'draft')`+where+` ORDER BY `+q.Order+`, m.id LIMIT ?3 OFFSET ?4`, q.Search, rules, q.Limit, q.Offset)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, x *row) error { return rs.Scan(&x.ID, &x.Name, &x.ASN, &x.Live, &x.Draft) }); err != nil {
		return err
	}
	for i := range page.Items {
		x := &page.Items[i]
		draft, err := routingLoadRules(ctx, a.DB, x.ID, "draft")
		if err != nil {
			return err
		}
		live, err := routingLoadRules(ctx, a.DB, x.ID, "live")
		if err != nil {
			return err
		}
		x.Changed = !slices.Equal(routingRuleKeys(draft), routingRuleKeys(live))
	}
	return httpx.JSON(w, 200, page)
}
