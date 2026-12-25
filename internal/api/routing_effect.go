package api

import (
	"cmp"
	"slices"
)

// routingRule is one line of a member's route-server policy. The two sides are
// independent: a route being announced is judged by the first enabled rule
// with an advertise action that fits, a route being received by the first with
// a receive action that fits. This mirrors what routerconf generates.
type routingRule struct {
	ID              int64   `json:"id"`
	PeerID          *int64  `json:"peerId"` // nil means every peer
	VLANID          *int64  `json:"vlanId"` // nil means every VLAN
	Family          *int    `json:"family"` // nil means both
	AdvertisePrefix *string `json:"advertisePrefix"`
	ReceivePrefix   *string `json:"receivePrefix"`
	Advertise       *string `json:"advertise"` // nil means this rule says nothing about it
	Receive         *string `json:"receive"`
	Enabled         bool    `json:"enabled"`

	// Read only.
	PeerName string `json:"peerName"`
	PeerASN  *int64 `json:"peerAsn"`
	VLAN     string `json:"vlan"`
}

const (
	routingAdvertise = "advertise"
	routingReceive   = "receive"
	routingAsIs      = "as_is"
)

func (x routingRule) side(direction string) (action, prefix *string) {
	if direction == routingAdvertise {
		return x.Advertise, x.AdvertisePrefix
	}
	return x.Receive, x.ReceivePrefix
}

// routingContext is one place where a member meets the route servers.
type routingContext struct {
	VLANID int64  `json:"vlanId"`
	VLAN   string `json:"vlan"`
	Family int    `json:"family"`
}

func (x routingRule) applies(at routingContext) bool {
	return x.Enabled && (x.VLANID == nil || *x.VLANID == at.VLANID) && (x.Family == nil || *x.Family == at.Family) &&
		(x.PeerID == nil || x.PeerASN != nil) // a peer without an ASN cannot be matched
}

// routingDecide returns the action for one peer ASN and prefix. asn 0 is a
// peer no rule names and prefix "" a route no rule names.
func routingDecide(rules []routingRule, direction string, at routingContext, asn int64, prefix string) string {
	for _, x := range rules {
		action, only := x.side(direction)
		if action == nil || !x.applies(at) || x.PeerID != nil && *x.PeerASN != asn || only != nil && *only != prefix {
			continue
		}
		return *action
	}
	return routingAsIs
}

// routingChange says that publishing would treat some routes differently.
// Before and After are equal for an exception to a wider change.
type routingChange struct {
	Direction string           `json:"direction"`
	PeerASN   int64            `json:"peerAsn"` // 0 for every peer without a line of its own
	PeerName  string           `json:"peerName"`
	Prefix    string           `json:"prefix"` // "" for every route without a line of its own
	Before    string           `json:"before"`
	After     string           `json:"after"`
	Where     []routingContext `json:"where"`
	All       bool             `json:"everywhere"`
}

// routingEffect compares two rule lists by outcome rather than by text, so a
// harmless reordering shows as no change.
func routingEffect(live, draft []routingRule, where []routingContext) []routingChange {
	type key struct {
		direction string
		asn       int64
		prefix    string
	}
	type outcome struct{ before, after string }
	names := map[int64]string{}
	asns := []int64{0}
	for _, x := range slices.Concat(live, draft) {
		if x.PeerID != nil && x.PeerASN != nil && names[*x.PeerASN] == "" {
			names[*x.PeerASN] = x.PeerName
			asns = append(asns, *x.PeerASN)
		}
	}
	slices.Sort(asns)
	found := map[key]map[outcome][]routingContext{}
	var order []key
	for _, direction := range []string{routingAdvertise, routingReceive} {
		for _, at := range where {
			prefixes := []string{""}
			for _, x := range slices.Concat(live, draft) {
				if _, p := x.side(direction); p != nil && x.Family != nil && *x.Family == at.Family && !slices.Contains(prefixes, *p) {
					prefixes = append(prefixes, *p)
				}
			}
			decide := func(asn int64, prefix string) outcome {
				return outcome{routingDecide(live, direction, at, asn, prefix), routingDecide(draft, direction, at, asn, prefix)}
			}
			for _, prefix := range prefixes {
				for _, asn := range asns {
					// The lines a reader would otherwise take to cover this case.
					var general []outcome
					if asn != 0 {
						general = append(general, decide(0, prefix))
					}
					if prefix != "" {
						general = append(general, decide(asn, ""))
					}
					o := decide(asn, prefix)
					differs, tell := len(general) == 0, o.before != o.after
					for _, g := range general {
						differs = differs || g != o
						tell = tell || g.before != g.after // an exception to a change is news too
					}
					if !differs || !tell {
						continue
					}
					k := key{direction, asn, prefix}
					if found[k] == nil {
						found[k] = map[outcome][]routingContext{}
						order = append(order, k)
					}
					found[k][o] = append(found[k][o], at)
				}
			}
		}
	}
	out := []routingChange{}
	for _, k := range order {
		var group []routingChange
		for o, at := range found[k] {
			group = append(group, routingChange{k.direction, k.asn, names[k.asn], k.prefix, o.before, o.after, at, len(at) == len(where)})
		}
		slices.SortFunc(group, func(a, b routingChange) int {
			return cmp.Or(cmp.Compare(a.After, b.After), cmp.Compare(a.Before, b.Before))
		})
		out = append(out, group...)
	}
	return out
}

// routingWarning points at a rule that does not do what its author may expect.
type routingWarning struct {
	RuleID    int64  `json:"ruleId"`
	Code      string `json:"code"`
	Direction string `json:"direction,omitempty"`
}

func routingWarnings(rules []routingRule, where []routingContext, here map[int64]bool) []routingWarning {
	out := []routingWarning{}
	for i, x := range rules {
		if !x.Enabled {
			continue
		}
		if x.PeerID != nil && x.PeerASN == nil {
			out = append(out, routingWarning{x.ID, "peer_no_asn", ""})
			continue
		}
		if x.PeerID != nil && !here[*x.PeerID] {
			out = append(out, routingWarning{x.ID, "peer_absent", ""})
		}
		if len(where) > 0 && !slices.ContainsFunc(where, x.applies) {
			out = append(out, routingWarning{x.ID, "nowhere", ""})
			continue
		}
		for _, direction := range []string{routingAdvertise, routingReceive} {
			action, only := x.side(direction)
			if action == nil {
				continue
			}
			for _, y := range rules[:i] {
				before, wider := y.side(direction)
				if before != nil && y.Enabled && (y.PeerID == nil || x.PeerID != nil && *y.PeerID == *x.PeerID && y.PeerASN != nil) && (y.VLANID == nil || x.VLANID != nil && *y.VLANID == *x.VLANID) &&
					(y.Family == nil || x.Family != nil && *y.Family == *x.Family) && (wider == nil || only != nil && *wider == *only) {
					out = append(out, routingWarning{x.ID, "never_reached", direction})
					break
				}
			}
		}
	}
	for _, direction := range []string{routingAdvertise, routingReceive} {
		if len(where) == 0 || slices.ContainsFunc(where, func(at routingContext) bool { return !routingSilent(rules, direction, at) }) {
			continue
		}
		out = append(out, routingWarning{0, "blocks_all", direction})
	}
	return out
}

// routingSilent tells whether no route at all passes in one direction.
func routingSilent(rules []routingRule, direction string, at routingContext) bool {
	for _, x := range rules {
		action, only := x.side(direction)
		if action == nil || !x.applies(at) {
			continue
		}
		if *action != "deny" {
			return false
		}
		if x.PeerID == nil && only == nil {
			return true
		}
	}
	return false
}
