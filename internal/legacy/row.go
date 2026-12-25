package legacy

import (
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"html"
	"net/mail"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"peerloom/internal/country"
)

// cursor remembers which columns the importer looked at, so the report can
// name every column with data that nothing reads.
type cursor struct {
	index map[string]int
	cols  []column
	used  []bool
	held  []int // rows with a real value, counted while the column is unused
}

func newCursor(cols []column) *cursor {
	c := &cursor{index: map[string]int{}, cols: cols, used: make([]bool, len(cols)), held: make([]int, len(cols))}
	for i, col := range cols {
		c.index[strings.ToLower(col.name)] = i
	}
	return c
}

func empty(v sql.NullString) bool {
	if !v.Valid {
		return true
	}
	switch s := strings.TrimSpace(v.String); s {
	case "", "0", "[]", "{}", "null", "UNKNOWN":
		return true
	default:
		return strings.HasPrefix(s, "0000-00-00")
	}
}

type row struct {
	*cursor
	im      *importer
	t       *Table
	v       []sql.NullString
	key     string // names the row in the report; the id unless set
	skipped string
	folded  []string // columns whose line breaks were replaced
}

func (r *row) skip(reason string) error { r.skipped = reason; return nil }
func (r *row) warn(text string)         { r.t.Warn.add(text, r.key) }

// raw returns the first of the named columns that holds anything. Several
// names are given where the older system renamed a column.
func (r *row) raw(names ...string) string {
	found := ""
	for _, n := range names {
		i, ok := r.index[strings.ToLower(n)]
		if !ok {
			continue
		}
		r.used[i] = true
		if found == "" && r.v[i].Valid {
			found = strings.ToValidUTF8(r.v[i].String, "\uFFFD")
		}
	}
	return found
}

func (r *row) has(name string) bool { _, ok := r.index[strings.ToLower(name)]; return ok }

func (r *row) isNull(name string) bool {
	i, ok := r.index[strings.ToLower(name)]
	return !ok || !r.v[i].Valid
}

// exact are columns in which every byte counts, or which hold more than a line.
var exact = []string{"models", "prefs", "extra_attributes", "message", "path", "storage_location", "disk", "password", "api_key", "apikey", "secret"}

// text returns a value without the space around it. Only notes and descriptions
// of documents may have several lines: a line break in a name would end up in the
// subject of a mail, so it becomes a space.
func (r *row) text(names ...string) string {
	s, name := strings.TrimSpace(r.raw(names...)), names[0]
	if !strings.ContainsFunc(s, unicode.IsControl) || slices.Contains(exact, strings.ToLower(name)) || strings.Contains(strings.ToLower(name), "note") || name == "description" && strings.HasPrefix(r.t.Name, "docstore") {
		return s
	}
	if !slices.Contains(r.folded, name) { // most columns are read more than once
		r.folded = append(r.folded, name)
		r.warn("line breaks or control characters in " + name + " were replaced by spaces")
	}
	return strings.Join(strings.FieldsFunc(s, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }), " ")
}

// opt stores an empty text as NULL.
func (r *row) opt(names ...string) any { return orNil(r.text(names...)) }

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (r *row) int(names ...string) int64 {
	n, _ := strconv.ParseInt(r.text(names...), 10, 64)
	return n
}

// positive stores zero and negative numbers as NULL: the older system wrote 0
// for "not set".
func (r *row) positive(names ...string) any {
	if n := r.int(names...); n > 0 {
		return n
	}
	return nil
}

func (r *row) bool(name string) bool { return r.int(name) != 0 }

// day keeps a date and drops the impossible ones that stood for "never".
func (r *row) day(names ...string) any {
	s := r.text(names...)
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.DateOnly, s[:min(len(s), 10)])
	if err != nil || t.Year() <= 1970 {
		if !strings.HasPrefix(s, "0000-00-00") && !strings.HasPrefix(s, "1970-01-01") {
			r.warn("date in " + names[0] + " is not plausible; left empty")
		}
		return nil
	}
	return t.Format(time.DateOnly)
}

// at converts a moment to UTC and takes the first of the named columns that
// holds one.
func (r *row) at(names ...string) any {
	for _, n := range names {
		t, ok := r.moment(n)
		if !ok {
			r.warn("time in " + n + " cannot be read; left empty")
		} else if !t.IsZero() {
			return stamp(t)
		}
	}
	return nil
}

func (r *row) moment(name string) (t time.Time, ok bool) {
	i, known := r.index[strings.ToLower(name)]
	if !known {
		return t, true
	}
	s := r.text(name)
	if s == "" || strings.HasPrefix(s, "0000-00-00") {
		return t, true
	}
	var err error
	if r.cols[i].clock {
		var n int64
		whole, _, _ := strings.Cut(s, ".")
		n, err = strconv.ParseInt(whole, 10, 64)
		t = time.Unix(n, 0).UTC()
	} else if t, err = time.ParseInLocation(time.DateTime, s[:min(len(s), 19)], r.im.zone); err != nil {
		t, err = time.ParseInLocation(time.DateOnly, s, r.im.zone)
	}
	if err != nil {
		return time.Time{}, false
	}
	if t.Year() <= 1970 {
		return time.Time{}, true // the epoch stood for "never"
	}
	return t, true
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// created never returns nil, for columns that must have a time.
func (r *row) created(names ...string) string {
	if s := r.recorded(names...); s != "" {
		return s
	}
	r.warn("has no date; the time of the import was used")
	return stamp(r.im.now)
}

func (r *row) recorded(names ...string) string {
	for _, n := range names {
		if t, ok := r.moment(n); ok && !t.IsZero() {
			return stamp(t)
		}
	}
	return ""
}

func (r *row) asn(name string) any {
	n := r.int(name)
	if n == 0 {
		return nil
	}
	if n < 0 || n > 4294967295 {
		r.warn("AS number in " + name + " is out of range; left empty")
		return nil
	}
	return n
}

func (r *row) country(name string) any {
	s := strings.ToUpper(r.text(name))
	if s == "" {
		return nil
	}
	if !country.Known(s) {
		r.warn("country in " + name + " is no country code; kept as written")
	}
	return s
}

// addr normalises an address; anything else is dropped and reported.
func (r *row) addr(family int, name string) any {
	s := r.text(name)
	if s == "" {
		return nil
	}
	a, ok := parseAddr(s)
	if !ok || (family != 0 && a.Is4() != (family == 4)) {
		r.warn("address in " + name + " is not valid; left empty")
		return nil
	}
	return a.String()
}

func parseAddr(s string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return a, false
	}
	return a.Unmap().WithZone(""), true
}

func (r *row) mac(name string) any {
	s := r.text(name)
	if s == "" {
		return nil
	}
	m, ok := parseMAC(s)
	if !ok {
		r.warn("MAC address in " + name + " is not valid; left empty")
		return nil
	}
	return m
}

func parseMAC(s string) (string, bool) {
	s = strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "", " ", "").Replace(s))
	return s, len(s) == 12 && strings.Trim(s, "0123456789abcdef") == ""
}

// subnet accepts "192.0.2.1/31" as well as "192.0.2.0/31" and returns the
// network. moved tells the two apart.
func subnet(s string) (p netip.Prefix, moved, ok bool) {
	p, err := netip.ParsePrefix(strings.TrimSpace(s))
	if err != nil {
		return p, false, false
	}
	if p.Addr().Is4In6() {
		return p, false, false
	}
	return p.Masked(), p != p.Masked(), true
}

// email keeps addresses as they are and only reports the broken ones, since
// losing a contact is worse than carrying a typing mistake.
func (r *row) email(name string) any {
	s := r.text(name)
	if s == "" {
		return nil
	}
	if a, err := mail.ParseAddress(s); err != nil || a.Address != s {
		r.warn("e-mail address in " + name + " is not a single valid address; kept as written")
	}
	return s
}

// notes undoes the escaping the older system applied before storing a text.
func (r *row) unescaped(name string) any { return orNil(html.UnescapeString(r.text(name))) }

// code translates a numeric code. Unknown codes are reported.
func (r *row) code(name string, codes map[int64]string, unset, unknown string) string {
	if r.text(name) == "" {
		return unset
	}
	n := r.int(name)
	if v, ok := codes[n]; ok {
		return v
	}
	r.warn("unknown code " + r.text(name) + " in " + name + "; stored as " + strconv.Quote(unknown))
	return unknown
}

func object(v map[string]any) string {
	out := map[string]any{}
	for k, x := range v {
		if x != nil && x != "" && x != false {
			out[k] = x
		}
	}
	b, _ := json.Marshal(out) // only strings, numbers and booleans
	return string(b)
}

var bcryptHash = regexp.MustCompile(`^\$2[aby]\$(0[4-9]|[12][0-9]|3[01])\$[./A-Za-z0-9]{53}$`)
var argonHash = regexp.MustCompile(`^\$argon2id\$v=19\$m=[0-9]{1,7},t=[1-9][0-9]*,p=[1-9][0-9]*\$[A-Za-z0-9+/]{8,}\$[A-Za-z0-9+/]{22,}$`)

// passwordHash passes on hashes the sign-in code can check. Anything else,
// which may even be a readable password, is never stored.
func passwordHash(s string) (string, bool) {
	s = strings.TrimSpace(s)
	return s, bcryptHash.MatchString(s) || argonHash.MatchString(s)
}

func totpSecret(s string) (string, bool) {
	s = strings.TrimRight(strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), " ", "")), "=")
	b, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s)
	return s, err == nil && len(b) >= 10
}
