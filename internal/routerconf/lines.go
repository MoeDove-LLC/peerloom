package routerconf

import (
	"context"
	"database/sql"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"peerloom/internal/texts"
)

// Place is where lines that an exchange has written itself go into the
// generated text. The names are stored.
type Place string

const (
	Head        Place = "bird-head"         // after the definitions and before the sessions
	ImportFirst Place = "bird-import-first" // for each member, before the checks of a route
	ImportLast  Place = "bird-import-last"  // for each member, after them
	Export      Place = "bird-export"       // for each member, before a route is announced to it
	Foot        Place = "bird-foot"         // after everything else
)

// Places lists them in the order of the generated text.
var Places = []Place{Head, ImportFirst, ImportLast, Export, Foot}

// PerMember says that a place exists once for every session.
func (p Place) PerMember() bool { return p == ImportFirst || p == ImportLast || p == Export }

// In says whether the configuration of such a router has the place at all. A
// collector announces nothing, and AS112 has one filter for everybody.
func (p Place) In(k Kind) bool {
	switch k {
	case Server:
		return true
	case Collector:
		return p != Export
	}
	return k == AS112 && !p.PerMember()
}

// Lines are a template for one place. Only those that belong to the router are
// handed over; ASN narrows them down to the sessions of one member.
type Lines struct {
	ID         int64
	Place      Place
	Name, Body string
	ASN        uint32 // 0 is every member
}

// LinesError blames lines of the exchange, so that a page can lead to them.
type LinesError struct {
	Lines Lines
	Err   error
}

func (e *LinesError) Error() string { return fmt.Sprintf("own lines %q: %v", e.Lines.Name, e.Err) }
func (e *LinesError) Unwrap() error { return e.Err }

// LineRouter, LineSession and LineData are what such a template can use.
type LineRouter struct {
	Handle, Name, Kind                 string
	Family                             int
	ASN                                uint32
	RouterID, Address                  netip.Addr
	BIRD                               string
	LongestPrefix                      int
	Quarantine, RPKI, LargeCommunities bool
}
type LineVLAN struct {
	ID         int64
	Name       string
	Tag        int
	ConfigName string
}
type LineSession struct {
	ID                                                  int64
	Name                                                string
	ASN                                                 uint32
	Address                                             netip.Addr
	ProtocolName                                        string
	MaxPrefixes                                         int
	HasMD5, RouteServer, IRRFilter, MoreSpecifics, Ours bool
}

// LineData has Sessions at the head and the foot, and Session at the others.
type LineData struct {
	Router   LineRouter
	VLAN     LineVLAN
	Sessions []LineSession
}
type LineMemberData struct {
	Router  LineRouter
	VLAN    LineVLAN
	Session LineSession
}

// word is a name as lines get it: on one line, and not able to begin or end a remark.
func word(s string) string {
	if s = clean(s); strings.Contains(s, "*/") || strings.Contains(s, "/*") {
		s = strings.ReplaceAll(s, "*", " ")
	}
	return s
}

func (g *gen) lineSession(s Session) LineSession {
	name := fmt.Sprintf("pb_as%d_vli%d_ipv%d", s.ASN, s.ID, g.r.Family)
	if g.r.Kind == Server {
		name = "pb_" + s.tag()
	}
	return LineSession{ID: s.ID, Name: word(s.Name), ASN: s.ASN, Address: s.Address, ProtocolName: name, MaxPrefixes: s.MaxPrefixes, HasMD5: s.MD5 != "" && !g.r.SkipMD5,
		RouteServer: s.RSClient, IRRFilter: s.IRR, MoreSpecifics: s.MoreSpecifics, Ours: s.IsServer}
}

func (g *gen) lineData(s *Session) any {
	r := g.r
	router := LineRouter{Handle: r.Handle, Name: word(r.Name), Kind: string(r.Kind), Family: r.Family, ASN: r.ASN, RouterID: r.ID, Address: r.Address, BIRD: fmt.Sprintf("%d.%d", r.BIRD.Major, r.BIRD.Minor),
		LongestPrefix: g.maxLen, Quarantine: r.Quarantine, RPKI: r.RPKI, LargeCommunities: r.LargeCommunities}
	vlan := LineVLAN{r.VLANID, word(r.VLAN), r.VLANTag, word(r.VLANConfig)}
	if s != nil {
		return LineMemberData{router, vlan, g.lineSession(*s)}
	}
	d := LineData{Router: router, VLAN: vlan, Sessions: []LineSession{}}
	for _, x := range g.sessions {
		if x.ASN != r.ASN {
			d.Sessions = append(d.Sessions, g.lineSession(x))
		}
	}
	return d
}

// own returns the lines of the exchange for one place, or nothing. s is the
// session they are for, nil at the places that exist once. What is wrong with
// them stops the configuration of this router, like any other fault.
func (g *gen) own(p Place, s *Session) string {
	var out strings.Builder
	for _, l := range g.r.Own {
		if l.Place != p || l.ASN != 0 && s != nil && l.ASN != s.ASN {
			continue
		}
		data := g.lineData(s)
		if g.seen == nil && g.r.try != nil && l.ID == g.r.try.ID {
			g.seen = data
		}
		text, err := texts.Render(l.Body, data)
		if err == nil {
			err = contained(p, text)
		}
		if err != nil {
			if g.failed == nil {
				g.failed = &LinesError{l, err}
			}
			return ""
		}
		if strings.TrimSpace(text) != "" {
			// In column one, so that routers do not reload because of a new name.
			fmt.Fprintf(&out, "%s%s\n%s\n%s\n", OwnBegin, clean(l.Name), strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), " \t\n"), OwnEnd)
		}
	}
	return out.String()
}

// ExampleData is what lines at a place get, for an exchange without a router
// that has it.
func ExampleData(p Place) any {
	router := LineRouter{Handle: "rs1-v4", Name: "Route server 1", Kind: "server", Family: 4, ASN: 65500, RouterID: netip.AddrFrom4([4]byte{192, 0, 2, 8}), Address: netip.AddrFrom4([4]byte{192, 0, 2, 8}), BIRD: "2.14", LongestPrefix: 24, RPKI: true, LargeCommunities: true}
	session := LineSession{ID: 1, Name: "Example Net", ASN: 64500, Address: netip.AddrFrom4([4]byte{192, 0, 2, 45}), ProtocolName: "pb_0001_as64500", MaxPrefixes: 50, HasMD5: true, RouteServer: true, IRRFilter: true, MoreSpecifics: true}
	vlan := LineVLAN{1, "Peering LAN", 10, "peering"}
	if p.PerMember() {
		return LineMemberData{router, vlan, session}
	}
	return LineData{router, vlan, []LineSession{session}}
}

// OwnBegin and OwnEnd stand around the lines of the exchange in the generated text.
const (
	OwnBegin = "# Own lines: "
	OwnEnd   = "# End of own lines"
)

var (
	passwordHere = regexp.MustCompile(`\b(?:password|secret)\s*"[^"\n]`)
	returnHere   = regexp.MustCompile(`\breturn\b`)
	acceptHere   = regexp.MustCompile(`\baccept\b`)
	opens        = map[rune]rune{'{': '}', '(': ')', '[': ']'}
)

// Keys says that lines hold one, in use or not. It would stand in the audit log
// and on pages, where the keys of members never appear.
func Keys(text string) error {
	if passwordHere.MatchString(text) {
		return &texts.Error{Code: "password", Detail: "a password"}
	}
	return nil
}

// Unchecked says that lines let routes in before anything has looked at them.
func (l Lines) Unchecked() bool {
	text, _ := bare(l.Body)
	return l.Place == ImportFirst && acceptHere.MatchString(text)
}

// contained refuses lines that could change what stands around them: a brace too
// many ends the filter they are in, and a quote that stays open swallows the rest.
func contained(p Place, text string) error {
	bad := func(code, name, detail string) error { return &texts.Error{Code: code, Name: name, Detail: detail} }
	if !utf8.ValidString(text) || strings.ContainsFunc(text, func(c rune) bool { return unicode.IsControl(c) && !strings.ContainsRune("\n\r\t", c) }) {
		return bad("control", "", "a control character")
	}
	if strings.Contains(text, "END_OF_CONFIG_MARKER") {
		return bad("marker", "", "the mark at the end of a configuration")
	}
	if err := Keys(text); err != nil {
		return err
	}
	words, err := bare(text)
	if err != nil {
		return err
	}
	if at := returnHere.FindStringIndex(words); at != nil && p.PerMember() {
		return &texts.Error{Code: "return", Line: 1 + strings.Count(words[:at[0]], "\n"), Name: "return", Detail: "a filter ends with accept or reject"}
	}
	return nil
}

// bare is a text without its comments and without what stands in its strings.
// The error says which sign has no partner. The text is whole up to there, and
// what comes after it is left as it is.
func bare(text string) (string, error) {
	pair := func(line int, c rune, detail string) error {
		return &texts.Error{Code: "unbalanced", Line: line, Name: string(c), Detail: string(c) + " " + detail}
	}
	var out strings.Builder
	var open []rune
	var ends rune // of the string or the comment that is open: a quote, a line break or *
	at, line := []rune(text), 1
	for i := 0; i < len(at); i++ {
		c := at[i]
		if c == '\n' {
			line++
		}
		switch {
		case ends == '*':
			if c == '*' && i+1 < len(at) && at[i+1] == '/' {
				ends = 0
				i++
			}
			if c == '\n' {
				out.WriteRune(c)
			}
			continue
		case ends != 0:
			if c == '\n' && ends != '\n' {
				return out.String() + string(at[i:]), pair(line-1, ends, "stays open")
			}
			if c != ends {
				continue
			}
			ends = 0
		case c == '"' || c == '\'':
			ends = c
		case c == '#':
			ends = '\n'
			continue
		case c == '/' && i+1 < len(at) && at[i+1] == '*':
			ends = '*'
			i++
			out.WriteByte(' ')
			continue
		case opens[c] != 0:
			open = append(open, opens[c])
		case c == '}' || c == ')' || c == ']':
			if len(open) == 0 || open[len(open)-1] != c {
				return out.String() + string(at[i:]), pair(line, c, "closes nothing")
			}
			open = open[:len(open)-1]
		}
		out.WriteRune(c)
	}
	switch {
	case ends == '*':
		return out.String(), &texts.Error{Code: "unbalanced", Name: "*/", Detail: "a comment stays open"}
	case ends != 0 && ends != '\n':
		return out.String(), pair(line, ends, "stays open")
	case len(open) > 0:
		return out.String(), pair(0, open[len(open)-1], "is missing")
	}
	return out.String(), nil
}

// CheckLines says whether lines can be read at all and stay within their place.
func CheckLines(body string) error {
	if err := texts.Check(body); err != nil {
		return err
	}
	return contained("", body)
}

// loadLines reads those that are switched on and belong to a router. Try puts
// others in the place of those with the same number.
func loadLines(ctx context.Context, q querier, router, vlan int64, r Router, try *Lines) ([]Lines, error) {
	all, err := rows(ctx, q, func(rs *sql.Rows) (l Lines, err error) {
		return l, rs.Scan(&l.ID, &l.Place, &l.Name, &l.Body, &l.ASN)
	}, `SELECT id, target, name, body, coalesce(asn, 0) FROM templates WHERE kind = 'lines' AND target LIKE 'bird-%' AND enabled = 1 AND (router_id IS NULL OR router_id = ?) AND router_kind IN ('', ?)
		AND (vlan_id IS NULL OR vlan_id = ?) AND (family IS NULL OR family = ?) ORDER BY id`, router, r.Kind, vlan, r.Family)
	if err != nil || try == nil {
		return all, err
	}
	for i := range all {
		if all[i].ID == try.ID {
			all[i] = *try
			return all, nil
		}
	}
	return append(all, *try), nil
}
