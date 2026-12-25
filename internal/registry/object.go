// Package registry writes the objects that describe the exchange in the RIPE
// database and other routing registries, and reads what others publish about
// networks: names of AS numbers, whois answers and the member lists of other
// exchanges.
package registry

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"peerloom/internal/irr"
)

// Object is an as-set or aut-num whose lines about members are made here.
type Object struct {
	ID        int64   `json:"id"`
	Type      string  `json:"type"`     // as-set or aut-num
	Name      string  `json:"name"`     // its key in the registry
	Channel   string  `json:"channel"`  // ripe, ripe-test or mail
	Source    string  `json:"source"`   // the registry, as the object names it
	Before    string  `json:"before"`   // lines in front of those about members
	After     string  `json:"after"`    // and behind them
	Members   string  `json:"members"`  // connected, rs, rs4, rs6 or none
	Style     string  `json:"style"`    // of an aut-num: simple, or sessions for a line per session with a route server
	Announce  string  `json:"announce"` // of an aut-num: what its export lines name
	LeaveOut  []int64 `json:"leaveOut"` // AS numbers, besides those of the exchange
	Automatic bool    `json:"automatic"`
	Version   int64   `json:"version"`
}

type Querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const Columns = `o.id, o.kind, o.name, o.channel, o.source, o.before, o.after, o.members, o.style, o.announce, o.leave_out, o.automatic, o.version`

func (o *Object) Scan(row interface{ Scan(...any) error }, more ...any) error {
	var out string
	if err := row.Scan(append([]any{&o.ID, &o.Type, &o.Name, &o.Channel, &o.Source, &o.Before, &o.After, &o.Members, &o.Style, &o.Announce, &out, &o.Automatic, &o.Version}, more...)...); err != nil {
		return err
	}
	return json.Unmarshal([]byte(out), &o.LeaveOut)
}

// Get returns sql.ErrNoRows for an object that is not there.
func Get(ctx context.Context, q Querier, id int64) (o Object, err error) {
	return o, o.Scan(q.QueryRowContext(ctx, `SELECT `+Columns+` FROM registry_objects o WHERE o.id = ?`, id))
}

func All(ctx context.Context, q Querier) (out []Object, err error) {
	rs, err := q.QueryContext(ctx, `SELECT `+Columns+` FROM registry_objects o ORDER BY o.name, o.source`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var o Object
		if err := o.Scan(rs); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rs.Err()
}

var (
	sourceForm = regexp.MustCompile(`^[A-Z][A-Z0-9-]*[A-Z0-9]$`)
	attribute  = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9-]*):[ \t]*(.*)$`)
)

// own are lines that nobody types: this program writes them, the registry does,
// or they are orders to the registry. "delete" would remove the object.
var own = []string{"as-set", "aut-num", "source", "password", "api-key", "created", "last-modified", "delete", "override", "dry-run"}

// Check puts the object into its stored form and returns a code for each field
// that is wrong.
func (o *Object) Check() map[string]string {
	c := map[string]string{}
	oneOf := func(field, v string, allowed ...string) {
		if !slices.Contains(allowed, v) {
			c[field] = "choice"
		}
	}
	oneOf("type", o.Type, "as-set", "aut-num")
	oneOf("channel", o.Channel, "ripe", "ripe-test", "mail")
	oneOf("members", o.Members, "connected", "rs", "rs4", "rs6", "none")
	o.Name = strings.ToUpper(strings.TrimSpace(o.Name))
	switch {
	case o.Name == "":
		c["name"] = "required"
	case o.Type == "aut-num":
		n, ok := number(o.Name)
		if o.Name = "AS" + strconv.FormatInt(n, 10); !ok {
			c["name"] = "asn"
		}
	default:
		if name, ok := setName(o.Name); !ok || name != o.Name || !strings.Contains(name, "AS-") {
			c["name"] = "set"
		}
	}
	switch o.Channel {
	case "ripe":
		o.Source = "RIPE"
	case "ripe-test":
		o.Source = "TEST"
	default:
		if o.Source = strings.ToUpper(strings.TrimSpace(o.Source)); o.Source == "" {
			c["source"] = "required"
		} else if !sourceForm.MatchString(o.Source) || len(o.Source) > 30 {
			c["source"] = "registry"
		}
	}
	for field, text := range map[string]*string{"before": &o.Before, "after": &o.After} {
		if code := checkLines(text); code != "" {
			c[field] = code
		}
	}
	if o.Announce = strings.ToUpper(strings.TrimSpace(o.Announce)); o.Type != "aut-num" {
		o.Style, o.Announce = "simple", ""
	} else if oneOf("style", o.Style, "simple", "sessions"); o.Members == "none" {
		o.Announce = ""
	} else if o.Announce == "" {
		c["announce"] = "required"
	} else if name, ok := setName(o.Announce); o.Announce != "ANY" && (!ok || name != o.Announce) {
		c["announce"] = "set"
	}
	if o.Style == "sessions" && !strings.HasPrefix(o.Members, "rs") {
		c["members"] = "rs_only"
	}
	slices.Sort(o.LeaveOut)
	if o.LeaveOut = append([]int64{}, slices.Compact(o.LeaveOut)...); slices.ContainsFunc(o.LeaveOut, func(n int64) bool { return n < 1 || n > 4294967295 }) {
		c["leaveOut"] = "asn"
	} else if len(o.LeaveOut) > 1000 {
		c["leaveOut"] = "too_long"
	}
	return c
}

// checkLines tidies typed RPSL. An empty line would end the object, so there are
// none, and a line without a name belongs to the one above it.
func checkLines(text *string) string {
	var lines []string
	for line := range strings.Lines(strings.ReplaceAll(*text, "\r\n", "\n")) {
		if line = strings.TrimRight(line, " \t\n"); line != "" {
			lines = append(lines, line)
		}
	}
	*text = strings.Join(lines, "\n")
	if utf8.RuneCountInString(*text) > 60_000 {
		return "too_long"
	}
	for i, line := range lines {
		if strings.ContainsFunc(line, func(r rune) bool { return r != '\t' && !latin(r) }) {
			return "latin"
		}
		if i > 0 && strings.ContainsRune(" \t+", rune(line[0])) {
			continue
		}
		m := attribute.FindStringSubmatch(line)
		if m == nil {
			return "rpsl"
		}
		name := strings.ToLower(m[1])
		if slices.Contains(own, name) {
			return "rpsl_own"
		}
		if m[2] == "" && name != "remarks" && name != "descr" {
			return "rpsl_empty"
		}
	}
	return ""
}

// latin says whether a registry keeps the character. The RIPE database puts a
// question mark in the place of all others.
func latin(r rune) bool { return r >= ' ' && r <= '~' || r >= 0xa0 && r <= 0xff }

func number(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if len(s) > 2 && strings.EqualFold(s[:2], "as") {
		s = s[2:]
	}
	n, err := strconv.ParseUint(s, 10, 32)
	return int64(n), err == nil && n > 0
}

// setName takes the registry off the front of "RIPE::AS-EXAMPLE". Registries are
// stricter than those who ask them: they refuse a whole object for one name in it
// that ends in a hyphen, holds a number that is too large or is a reserved word.
func setName(s string) (string, bool) {
	_, name, ok := irr.ParseObject(s)
	for part := range strings.SplitSeq(name, ":") {
		if strings.HasPrefix(part, "AS-") {
			ok = ok && part != "AS-ANY" && !strings.ContainsAny(part[len(part)-1:], "-_")
		} else if _, valid := number(part); !valid {
			return name, false
		}
	}
	return name, ok
}
