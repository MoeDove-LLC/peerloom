package registry

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"peerloom/internal/settings"
)

// Text is an object as it would go out now.
type Text struct {
	Lines   []string
	Entries int     // members in it
	Notes   []Note  // members that are not in it as somebody might expect
	Own     []int64 // AS numbers of the exchange that were left out
}

// Note says why a member is missing or stands there by its AS number.
type Note struct {
	Code     string `json:"code"` // bad_set or no_number
	MemberID int64  `json:"memberId"`
	Member   string `json:"member"`
	Value    string `json:"value"`
}

func (t Text) String() string { return strings.Join(t.Lines, "\n") + "\n" }

func attributeLine(name, value string) string {
	return strings.TrimRight(fmt.Sprintf("%-15s %s", name+":", value), " ")
}

// typed writes the lines of a form the way all others are written.
func typed(text string) (out []string) {
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\n")
		if m := attribute.FindStringSubmatch(line); m != nil && !strings.ContainsRune(" \t+", rune(line[0])) {
			line = attributeLine(strings.ToLower(m[1]), m[2])
		}
		out = append(out, line)
	}
	return out
}

type network struct {
	id, asn int64
	name    string
	own     bool      // the exchange itself, whose ports are those between its switches
	sets    [2]string // for IPv4 and IPv6
}

// macro is what stands for a member: its set for the family, the other one, or
// its AS number. A set that no registry would take is reported.
func (n network) macro(family int, t *Text) string {
	list := []string{n.sets[0]}
	if family == 6 {
		list = []string{n.sets[1], n.sets[0]}
	}
	for _, s := range list {
		if strings.TrimSpace(s) == "" {
			continue
		}
		if name, ok := setName(s); ok {
			return name
		}
		t.note("bad_set", n, s)
	}
	if n.asn == 0 {
		return ""
	}
	return "AS" + strconv.FormatInt(n.asn, 10)
}

func (t *Text) note(code string, n network, value string) {
	if x := (Note{code, n.id, n.name, value}); !slices.Contains(t.Notes, x) {
		t.Notes = append(t.Notes, x)
	}
}

// remark is a name for the end of a line: one line, and only characters that the
// registry keeps. Nothing is left of a name in another script.
func remark(name string) string {
	name = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if latin(r) || r == '\t' || r == '\n' || r == '\r' {
			return r
		}
		return -1
	}, name)), " ")
	if strings.Trim(name, " .,-()/") == "" {
		return ""
	}
	return " # " + name
}

// here are members for the time being, whatever their ports.
const here = `m.kind <> 'associate' AND (m.joined_on IS NULL OR m.joined_on <= %[1]s) AND (m.left_on IS NULL OR m.left_on >= %[1]s)`

// Build makes the text from the records as they are now. q should be one
// snapshot of the database.
func Build(ctx context.Context, q Querier, o Object) (Text, error) {
	t := Text{Lines: []string{attributeLine(o.Type, o.Name)}, Notes: []Note{}, Own: []int64{}}
	t.Lines = append(t.Lines, typed(o.Before)...)
	lines, err := o.members(ctx, q, &t)
	if err != nil {
		return t, err
	}
	seen := map[string]bool{}
	for _, line := range typed(o.Before + "\n" + o.After) {
		seen[strings.ToUpper(line)] = strings.HasPrefix(line, "members:") // somebody typed that one
	}
	for _, line := range lines { // two members can have the same set
		if key := strings.ToUpper(line); !seen[key] {
			seen[key] = true
			t.Lines = append(t.Lines, line)
			if o.Type == "as-set" {
				t.Entries++
			}
		}
	}
	t.Lines = append(append(t.Lines, typed(o.After)...), attributeLine("source", o.Source))
	return t, nil
}

func (o Object) members(ctx context.Context, q Querier, t *Text) ([]string, error) {
	if o.Members == "none" {
		return nil, nil
	}
	skip := map[int64]bool{}
	for _, n := range o.LeaveOut {
		skip[n] = true
	}
	mine, err := numbers(ctx, q, `SELECT DISTINCT asn FROM routers ORDER BY asn`)
	if err != nil {
		return nil, err
	}
	self, _ := number(o.Name) // 0 for a set
	mine = append(mine, self)
	if o.Style == "sessions" {
		return o.sessions(ctx, q, t, self, func(n int64) bool { return skip[n] || slices.Contains(mine, n) })
	}

	family, uses := 4, map[string]string{"rs": `(pv.ipv4_enabled = 1 OR pv.ipv6_enabled = 1)`, "rs4": `pv.ipv4_enabled = 1`, "rs6": `pv.ipv6_enabled = 1`}[o.Members]
	if o.Members == "rs6" {
		family = 6
	}
	where := fmt.Sprintf(here, settings.Today) + ` AND EXISTS (SELECT 1 FROM ports p JOIN port_links l ON l.port_id = p.id WHERE p.member_id = m.id AND l.state = 'connected')`
	if uses != "" {
		// The route servers have no session for a member that is suspended.
		where += ` AND m.status <> 'suspended' AND EXISTS (SELECT 1 FROM ports p JOIN port_vlans pv ON pv.port_id = p.id WHERE p.member_id = m.id AND pv.rs_client = 1 AND ` + uses + `)`
	}
	rs, err := q.QueryContext(ctx, `SELECT m.id, coalesce(m.asn,0), m.name, coalesce(m.as_set_v4,''), coalesce(m.as_set_v6,''), m.kind = 'internal' FROM members m WHERE `+where+` ORDER BY m.asn, m.id`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []string
	counted := map[int64]bool{}
	prefix, afi := pair(family)
	for rs.Next() {
		var n network
		if err := rs.Scan(&n.id, &n.asn, &n.name, &n.sets[0], &n.sets[1], &n.own); err != nil {
			return nil, err
		}
		if n.asn != 0 && slices.Contains(mine, n.asn) {
			if !slices.Contains(t.Own, n.asn) {
				t.Own = append(t.Own, n.asn)
			}
			continue
		}
		if skip[n.asn] {
			continue
		}
		set := n.macro(family, t)
		switch {
		case set == "" || o.Type == "aut-num" && n.asn == 0:
			// An exchange often has no number of its own, and nobody has to look at that every day.
			if !n.own {
				t.note("no_number", n, "")
			}
		case o.Type == "as-set":
			out = append(out, attributeLine("members", set))
		case counted[n.asn]: // one pair of lines for each AS number
		default:
			counted[n.asn] = true
			out = append(out, attributeLine(prefix+"import", fmt.Sprintf("%sfrom AS%d accept %s%s", afi, n.asn, set, remark(n.name))),
				attributeLine(prefix+"export", fmt.Sprintf("%sto AS%d announce %s", afi, n.asn, o.Announce)))
		}
	}
	t.Entries = len(counted)
	return out, rs.Err()
}

// pair is how import and export lines begin. Without it they are about IPv4.
func pair(family int) (prefix, afi string) {
	if family == 6 {
		return "mp-", "afi ipv6.unicast "
	}
	return "", ""
}

// sessions writes a pair of lines for each session with a route server that has
// the AS number of this object, by the rules of the generated configuration.
func (o Object) sessions(ctx context.Context, q Querier, t *Text, self int64, skip func(int64) bool) ([]string, error) {
	families := map[string]string{"rs": "4, 6", "rs4": "4", "rs6": "6"}[o.Members]
	rs, err := q.QueryContext(ctx, `SELECT m.id, m.asn, m.name, coalesce(m.as_set_v4,''), coalesce(m.as_set_v6,''), r.family, ip.address, r.peering_ip
		FROM routers r JOIN vlans v ON v.id = r.vlan_id JOIN port_vlans pv ON pv.vlan_id = r.vlan_id JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id
		JOIN ip_addresses ip ON ip.id = CASE r.family WHEN 4 THEN pv.ipv4_id ELSE pv.ipv6_id END
		WHERE r.kind = 'server' AND r.quarantine = 0 AND r.asn = ? AND r.family IN (`+families+`) AND v.private = 0 AND pv.rs_client = 1 AND CASE r.family WHEN 4 THEN pv.ipv4_enabled ELSE pv.ipv6_enabled END = 1
			AND m.asn IS NOT NULL AND m.status <> 'suspended' AND `+fmt.Sprintf(here, settings.Today)+` AND EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = 'connected')
		ORDER BY m.asn, v.id, pv.id, r.family, r.peering_ip, r.id`, self)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []string
	counted := map[int64]bool{}
	for rs.Next() {
		var n network
		var family int
		var theirs, ours string
		if err := rs.Scan(&n.id, &n.asn, &n.name, &n.sets[0], &n.sets[1], &family, &theirs, &ours); err != nil {
			return nil, err
		}
		if skip(n.asn) {
			continue
		}
		counted[n.asn] = true
		prefix, afi := pair(family)
		out = append(out, attributeLine(prefix+"import", fmt.Sprintf("%sfrom AS%d %s at %s accept %s%s", afi, n.asn, theirs, ours, n.macro(family, t), remark(n.name))),
			attributeLine(prefix+"export", fmt.Sprintf("%sto AS%d %s at %s announce %s", afi, n.asn, theirs, ours, o.Announce)))
	}
	t.Entries = len(counted)
	return out, rs.Err()
}

func numbers(ctx context.Context, q Querier, query string, args ...any) (out []int64, err error) {
	rs, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var n int64
		if err := rs.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rs.Err()
}
