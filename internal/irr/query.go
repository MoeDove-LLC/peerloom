// Package irr keeps the routes and origin ASNs that members registered in the
// Internet routing registries. It asks the registries through bgpq4 and stores
// the answers for the route-server filters.
package irr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"peerloom/internal/routerconf"
)

// Error is a failure with a stable code for the interface and the detail an
// operator needs to act on it.
type Error struct{ Code, Detail string }

func (e *Error) Error() string { return strings.TrimSpace(e.Code + " " + e.Detail) }

func fail(code, format string, a ...any) *Error { return &Error{code, fmt.Sprintf(format, a...)} }

const (
	Prefix    = "prefix"
	ASN       = "asn"
	maxDetail = 1000
)

// Large networks register tens of thousands of prefixes, about 45 bytes each.
var maxOutput = 64 << 20

// Everything below reaches a command line, so none of it may start with "-".
var (
	setName    = `AS-[A-Z0-9_-]+`
	asName     = `AS[1-9][0-9]{0,9}`
	objectForm = regexp.MustCompile(`^(?:([A-Z][A-Z0-9-]*)::)?(` + asName + `|(?:` + asName + `:)*` + setName + `(?::(?:` + asName + `|` + setName + `))*)$`)
	sourceForm = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]*(?:,[A-Z0-9][A-Z0-9-]*)*$`)
	hostForm   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*$`)
)

// ParseObject splits "RIPE::AS-NAME" into its registry and its name. The
// registry is empty when none was given.
func ParseObject(s string) (registry, name string, ok bool) {
	m := objectForm.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(s)))
	if m == nil || len(s) > 255 {
		return "", "", false
	}
	return m[1], m[2], true
}

// CleanSources normalises a comma-separated list of registry names.
func CleanSources(s string) (string, bool) {
	s = strings.ToUpper(strings.Join(strings.Fields(strings.ReplaceAll(s, ",", " ")), ","))
	return s, len(s) <= 255 && sourceForm.MatchString(s)
}

func CleanHost(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		return a.String(), true
	}
	return s, len(s) <= 253 && hostForm.MatchString(s)
}

// Query is one question to the registries.
type Query struct {
	Kind          string
	Family        int
	Object        string
	Host, Sources string
	MaxLen        int // longest prefix worth storing; ignored for ASNs
}

func (q Query) Args() ([]string, error) {
	registry, name, ok := ParseObject(q.Object)
	if !ok {
		return nil, fail("bad_object", "%q is not an AS-SET or AS number", q.Object)
	}
	sources := q.Sources
	if registry != "" {
		sources = registry
	}
	var args []string
	if q.Kind == Prefix && q.Family == 6 {
		args = append(args, "-6")
	}
	if sources != "" {
		clean, ok := CleanSources(sources)
		if !ok {
			return nil, fail("bad_source", "%q is not a list of registries", sources)
		}
		args = append(args, "-S", clean)
	}
	if q.Host != "" {
		clean, ok := CleanHost(q.Host)
		if !ok {
			return nil, fail("bad_source", "%q is not a host name", q.Host)
		}
		args = append(args, "-h", clean)
	}
	if q.Kind == ASN {
		return append(args, "-3j", "-l", "pl", "-f", "999", name), nil
	}
	return append(args, "-l", "pl", "-j", "-m", strconv.Itoa(q.MaxLen), name), nil
}

// key names the answer, so a change of AS-SET, registry or length limit shows
// that the stored one no longer applies.
func (q Query) key() string {
	args, err := q.Args()
	if err != nil {
		return "invalid " + q.Object
	}
	return strings.Join(args, " ")
}

// Locate finds bgpq4. The path comes from the environment, never from the
// interface: whoever can set it can run any program on the server.
func Locate() (string, error) {
	name := strings.TrimSpace(os.Getenv("PEERLOOM_BGPQ4"))
	if name == "" {
		name = "bgpq4"
	}
	if strings.Contains(name, "/") && !filepath.IsAbs(name) {
		return "", fail("tool_missing", "PEERLOOM_BGPQ4 must be a name or an absolute path, not %q", name)
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fail("tool_missing", "%s was not found or is not executable", name)
	}
	return path, nil
}

// Answer holds what a registry returned after checking. Dropped counts entries
// that were malformed, too short or of the wrong family.
type Answer struct {
	Entries []string
	Dropped int
}

// capped does not embed the buffer: io.Copy would use its ReadFrom and skip the limit.
type capped struct {
	buf   bytes.Buffer
	limit int
	full  bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.buf.Len()+len(p) > c.limit {
		c.full = true
		return 0, errors.New("output is too large")
	}
	return c.buf.Write(p)
}

// tail keeps the end of an error stream, where the reason usually is.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	t.b = t.b[max(0, len(t.b)-maxDetail):]
	return len(p), nil
}

func (t *tail) String() string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if c == unicode.ReplacementChar || unicode.IsControl(c) && c != '\n' {
			return -1
		}
		return c
	}, string(t.b)))
}

// Ask runs bgpq4 at path and checks everything it prints.
func Ask(ctx context.Context, path string, q Query, timeout time.Duration) (Answer, error) {
	args, err := q.Args()
	if err != nil {
		return Answer{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, stderr := &capped{limit: maxOutput}, &tail{}
	cmd := exec.CommandContext(ctx, path, args...)
	// The parent's environment may hold the key that protects stored passwords.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C"}
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = out, stderr
	cmd.WaitDelay = time.Second
	switch err := cmd.Run(); {
	case out.full:
		return Answer{}, fail("too_large", "more than %d MB", maxOutput>>20)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return Answer{}, fail("timeout", "no answer within %s", timeout)
	case ctx.Err() != nil:
		return Answer{}, ctx.Err()
	case err != nil:
		return Answer{}, fail("failed", "%v\n%s", err, stderr)
	}
	return parse(out.buf.Bytes(), q)
}

func parse(b []byte, q Query) (Answer, error) {
	var doc struct {
		PL *[]json.RawMessage `json:"pl"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return Answer{}, fail("bad_answer", "%v", err)
	}
	if doc.PL == nil {
		return Answer{}, fail("bad_answer", "the list is missing")
	}
	a, seen := Answer{}, map[string]bool{}
	for _, raw := range *doc.PL {
		v, ok := entry(raw, q)
		if !ok {
			a.Dropped++
		} else if !seen[v] {
			seen[v] = true
			a.Entries = append(a.Entries, v)
		}
	}
	Sort(a.Entries, q.Kind)
	return a, nil
}

func entry(raw json.RawMessage, q Query) (string, bool) {
	if q.Kind == ASN {
		n, err := strconv.ParseUint(string(raw), 10, 32)
		return strconv.FormatUint(n, 10), err == nil && n > 0
	}
	var x struct{ Prefix string }
	if json.Unmarshal(raw, &x) != nil {
		return "", false
	}
	p, err := netip.ParsePrefix(x.Prefix)
	// BIRD refuses a whole config over one prefix with host bits set.
	if err != nil || p != p.Masked() || p.Addr().Is4In6() || p.Addr().Is4() != (q.Family == 4) || p.Bits() > q.MaxLen || p.Bits() < routerconf.ShortestIRR(q.Family) {
		return "", false
	}
	return p.String(), true
}

// Sort orders prefixes by address and ASNs by number.
func Sort(entries []string, kind string) {
	if kind == ASN {
		slices.SortFunc(entries, func(a, b string) int {
			x, _ := strconv.ParseUint(a, 10, 32)
			y, _ := strconv.ParseUint(b, 10, 32)
			return int(int64(x) - int64(y))
		})
		return
	}
	parsed := make(map[string]netip.Prefix, len(entries))
	for _, e := range entries {
		parsed[e], _ = netip.ParsePrefix(e)
	}
	slices.SortFunc(entries, func(a, b string) int {
		x, y := parsed[a], parsed[b]
		if c := x.Addr().Compare(y.Addr()); c != 0 {
			return c
		}
		return x.Bits() - y.Bits()
	})
}
