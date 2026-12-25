package legacy

import (
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The older system promised members that the first matching rule wins but did
// something else: rules for announcing piled up whatever their order, and
// prepends for receiving added up. Peerloom does what was promised. So the
// same rules can mean something else now, and nobody should find that out from
// their traffic. comparePolicies works both out and lists every difference.

type liveRule struct {
	peer                    int64 // 0 for everyone
	vlan, family            sql.NullInt64
	advertise, receive      sql.NullString
	advertiseTo, receivedAs sql.NullString // prefixes
}

type result struct {
	pass    bool
	prepend int
}

func (r result) String() string {
	switch {
	case !r.pass:
		return "blocked"
	case r.prepend > 0:
		return fmt.Sprintf("passed, prepended %d×", r.prepend)
	}
	return "passed"
}

func outcome(action string) result {
	switch action {
	case "deny":
		return result{}
	case "prepend1", "prepend2", "prepend3":
		return result{true, int(action[len(action)-1] - '0')}
	}
	return result{pass: true}
}

func (r liveRule) side(receive bool) (action, prefix sql.NullString) {
	if receive {
		return r.receive, r.receivedAs
	}
	return r.advertise, r.advertiseTo
}

func (r liveRule) matches(receive bool, peer int64, prefix string) (string, bool) {
	action, own := r.side(receive)
	return action.String, action.Valid && (r.peer == 0 || r.peer == peer) && (!own.Valid || own.String == prefix)
}

// now is what Peerloom does: the first matching rule decides.
func policyNow(rules []liveRule, receive bool, peer int64, prefix string) result {
	for _, r := range rules {
		if a, ok := r.matches(receive, peer, prefix); ok {
			return outcome(a)
		}
	}
	return result{pass: true}
}

// policyBefore is what the older system did. large says whether the router
// used large communities, without which it ignored rules for announcing.
func policyBefore(rules []liveRule, receive, large bool, peer int64, prefix string) result {
	if receive {
		out := result{pass: true}
		for _, r := range rules {
			a, ok := r.matches(true, peer, prefix)
			switch {
			case !ok:
			case a == "as_is":
				return out
			case a == "deny":
				return result{}
			default:
				out.prepend += outcome(a).prepend
			}
		}
		return out
	}
	if !large {
		return result{pass: true}
	}
	// Each rule attached a community for its peer or for everyone.
	set := map[bool]map[string]bool{true: {}, false: {}}
	for _, r := range rules {
		if a, ok := r.matches(false, peer, prefix); ok {
			set[r.peer != 0][a] = true
		}
	}
	if set[true]["deny"] || set[false]["deny"] {
		return result{}
	}
	for _, own := range []bool{true, false} {
		for _, a := range []string{"prepend3", "prepend2", "prepend1"} {
			if set[own][a] {
				return outcome(a)
			}
		}
	}
	return result{pass: true}
}

func (im *importer) comparePolicies() error {
	rules := map[int64][]liveRule{}
	rs, err := im.tx.QueryContext(im.ctx, `SELECT member_id, coalesce(peer_id, 0), vlan_id, family, advertise, receive, advertise_prefix, receive_prefix FROM rs_rules WHERE stage = 'live' AND enabled = 1 ORDER BY member_id, position`)
	if err != nil {
		return err
	}
	for rs.Next() {
		var member int64
		var r liveRule
		if err := rs.Scan(&member, &r.peer, &r.vlan, &r.family, &r.advertise, &r.receive, &r.advertiseTo, &r.receivedAs); err != nil {
			rs.Close()
			return err
		}
		rules[member] = append(rules[member], r)
	}
	if err := rs.Close(); err != nil || len(rules) == 0 {
		return err
	}

	// Who meets whom: route-server clients on the same VLAN and family.
	type table struct {
		vlan, family int64
		large        bool
	}
	clients, handles := map[table][]int64{}, map[table]string{}
	rs, err = im.tx.QueryContext(im.ctx, `SELECT DISTINCT r.vlan_id, r.family, r.large_communities, p.member_id,
			(SELECT group_concat(o.handle, ', ' ORDER BY o.handle) FROM routers o WHERE o.kind = 'server' AND o.vlan_id = r.vlan_id AND o.family = r.family AND o.large_communities = r.large_communities) FROM routers r JOIN port_vlans pv ON pv.vlan_id = r.vlan_id AND pv.rs_client = 1
			AND ((r.family = 4 AND pv.ipv4_enabled = 1) OR (r.family = 6 AND pv.ipv6_enabled = 1))
		JOIN ports p ON p.id = pv.port_id WHERE r.kind = 'server' ORDER BY r.vlan_id, r.family, r.large_communities, p.member_id`)
	if err != nil {
		return err
	}
	for rs.Next() {
		var t table
		var member int64
		var names string
		if err := rs.Scan(&t.vlan, &t.family, &t.large, &member, &names); err != nil {
			rs.Close()
			return err
		}
		clients[t], handles[t] = append(clients[t], member), names
	}
	if err := rs.Close(); err != nil {
		return err
	}

	type change struct {
		member, vlan, family int64
		routers              string
		receive              bool
		prefix               string
		before, now          result
	}
	differs := map[change]map[int64]bool{}
	var order []change
	for t, members := range clients {
		for _, m := range members {
			var here []liveRule
			for _, r := range rules[m] {
				if (!r.vlan.Valid || r.vlan.Int64 == t.vlan) && (!r.family.Valid || r.family.Int64 == t.family) {
					here = append(here, r)
				}
			}
			for _, receive := range []bool{false, true} {
				prefixes := []string{""} // every prefix no rule names
				for _, r := range here {
					if _, p := r.side(receive); p.Valid && !slices.Contains(prefixes, p.String) {
						prefixes = append(prefixes, p.String)
					}
				}
				for _, prefix := range prefixes {
					for _, peer := range members {
						if peer == m {
							continue
						}
						c := change{m, t.vlan, t.family, handles[t], receive, prefix, policyBefore(here, receive, t.large, peer, prefix), policyNow(here, receive, peer, prefix)}
						if c.before == c.now {
							continue
						}
						if differs[c] == nil {
							differs[c] = map[int64]bool{}
							order = append(order, c)
						}
						differs[c][peer] = true
					}
				}
			}
		}
	}
	slices.SortFunc(order, func(a, b change) int {
		return strings.Compare(fmt.Sprintf("%012d%v", a.member, a), fmt.Sprintf("%012d%v", b.member, b))
	})
	for _, c := range order {
		var names []string
		for _, id := range slices.Sorted(maps.Keys(differs[c])) {
			names = append(names, im.member[id].name)
		}
		if n := len(names); n > 8 {
			names = append(names[:8], fmt.Sprintf("%d more", n-8))
		}
		what, dir := "all other prefixes", "to"
		if c.prefix != "" {
			what = c.prefix
		}
		if c.receive {
			dir = "from"
		}
		im.rep.Rules = append(im.rep.Rules, fmt.Sprintf("%s, %s IPv%d, %s %s %s: %s before, %s now (%s)",
			im.member[c.member].name, im.vlanName[c.vlan], c.family, what, dir, strings.Join(names, ", "), c.before, c.now, c.routers))
	}
	if len(order) > 0 {
		im.todo("Go through the route-server rules listed above with their members before the routers switch over.")
	}
	return nil
}
