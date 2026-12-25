// Package birdseye reads live state from route servers through the Bird's Eye
// HTTP API. Answers are parsed and checked here, never passed on as they came.
package birdseye

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultTTL = 30 * time.Second
	timeout    = 10 * time.Second
	maxBody    = 32 << 20
	maxCached  = 1 << 20
	maxEntries = 256
)

// Error codes: "unreachable", "bad_answer", "too_many" and "unknown", the last
// for a session or table the router does not have.
type Error struct{ Code, Detail string }

func (e *Error) Error() string { return "looking glass: " + e.Code + " " + e.Detail }

type Client struct {
	HTTP *http.Client
	TTL  time.Duration
	Now  func() time.Time

	mu    sync.Mutex
	cache map[string]cached
	busy  chan struct{}
}

type cached struct {
	until time.Time
	body  []byte
	err   error // that the router could not be reached
}

func New() *Client {
	return &Client{
		// A redirect would let a router send this server anywhere.
		HTTP: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		TTL:  DefaultTTL, Now: time.Now, cache: map[string]cached{}, busy: make(chan struct{}, 16),
	}
}

func (c *Client) get(ctx context.Context, base, path string, fresh bool, into any) error {
	address := strings.TrimRight(base, "/") + "/" + path
	c.mu.Lock()
	hit, ok := c.cache[address]
	c.mu.Unlock()
	if ok && !fresh && c.Now().Before(hit.until) {
		if hit.err != nil {
			return hit.err
		}
		return decode(hit.body, into)
	}
	body, err := c.fetch(ctx, address, fresh)
	if err != nil {
		// Pages of members ask all their routers. One that is gone must not make
		// every reader wait until time is up. It counts as gone only when it was
		// asked and had that time.
		if e, ok := err.(*Error); ok && e.Code == "unreachable" && e.Detail != queued && ctx.Err() == nil {
			c.keep(address, cached{err: err})
		}
		return err
	}
	if err := decode(body, into); err != nil {
		return err
	}
	if len(body) <= maxCached {
		c.keep(address, cached{body: body})
	}
	return nil
}

func (c *Client) keep(address string, x cached) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) >= maxEntries {
		clear(c.cache)
	}
	x.until = c.Now().Add(c.TTL)
	c.cache[address] = x
}

const queued = "too many requests are waiting"

func (c *Client) fetch(ctx context.Context, address string, fresh bool) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case c.busy <- struct{}{}:
		defer func() { <-c.busy }()
	case <-ctx.Done():
		return nil, &Error{"unreachable", queued}
	}
	if fresh {
		address += "?use_cache=0"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, &Error{"bad_answer", err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Peerloom")
	res, err := c.HTTP.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // without the address, which only operators may see
		}
		return nil, &Error{"unreachable", err.Error()}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	switch {
	case err != nil:
		return nil, &Error{"unreachable", err.Error()}
	case res.StatusCode == 404:
		return nil, &Error{"unknown", ""}
	case res.StatusCode != 200:
		return nil, &Error{"bad_answer", res.Status}
	case len(body) > maxBody:
		return nil, &Error{"too_many", ""}
	case len(bytes.TrimSpace(body)) == 0:
		// This is how the API declines a table longer than its limit.
		return nil, &Error{"too_many", ""}
	}
	return body, nil
}

func decode(body []byte, into any) error {
	if err := json.Unmarshal(body, into); err != nil {
		return &Error{"bad_answer", err.Error()}
	}
	return nil
}

// Numbers arrive as numbers or strings depending on the API version, and any
// key may be missing.
type num int64

func (n *num) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		*n = num(f)
	}
	return nil
}

type text string

func (t *text) UnmarshalJSON(b []byte) error {
	var s string
	switch {
	case json.Unmarshal(b, &s) == nil:
		*t = text(s)
	case len(b) > 0 && b[0] != '{' && b[0] != '[' && string(b) != "null":
		*t = text(b)
	}
	return nil
}

// words is a list that some versions send as one string.
type words []string

func (w *words) UnmarshalJSON(b []byte) error {
	var list []text
	if json.Unmarshal(b, &list) == nil {
		for _, v := range list {
			*w = append(*w, string(v))
		}
		return nil
	}
	var s text
	_ = s.UnmarshalJSON(b)
	*w = strings.Fields(string(s))
	return nil
}

// object is a map that PHP writes as [] when it is empty.
type object[T any] map[string]T

func (o *object[T]) UnmarshalJSON(b []byte) error {
	if t := bytes.TrimSpace(b); string(t) == "[]" || string(t) == "null" {
		*o = object[T]{}
		return nil
	}
	return json.Unmarshal(b, (*map[string]T)(o))
}

type Status struct {
	APIVersion   string `json:"apiVersion"`
	Version      string `json:"version"`
	RouterID     string `json:"routerId"`
	LastReboot   string `json:"lastReboot"`
	LastReconfig string `json:"lastReconfig"`
}

func (c *Client) Status(ctx context.Context, base string, fresh bool) (Status, error) {
	var d struct {
		API    struct{ Version text }
		Status *struct {
			Version  text
			RouterID text `json:"router_id"`
			Reboot   text `json:"last_reboot"`
			Reconfig text `json:"last_reconfig"`
		}
	}
	if err := c.get(ctx, base, "status", fresh, &d); err != nil {
		return Status{}, err
	}
	if d.Status == nil {
		return Status{}, &Error{"bad_answer", "no status"}
	}
	return Status{string(d.API.Version), string(d.Status.Version), string(d.Status.RouterID), string(d.Status.Reboot), string(d.Status.Reconfig)}, nil
}

type Session struct {
	Name        string `json:"name"`
	Table       string `json:"table"`
	Description string `json:"description"`
	Up          bool   `json:"up"`
	State       string `json:"state"`
	Since       string `json:"since"`
	Neighbour   string `json:"neighbour"`
	ASN         int64  `json:"asn"`
	Imported    int64  `json:"imported"`
	Exported    int64  `json:"exported"`
	Limit       int64  `json:"limit"` // 0 when there is none
	LimitUsed   int64  `json:"limitUsed"`
}

// Sessions lists the BGP sessions and the longest table the API will send.
func (c *Client) Sessions(ctx context.Context, base string, fresh bool) (list []Session, maxRoutes int64, err error) {
	var d struct {
		API struct {
			MaxRoutes num `json:"max_routes"`
		}
		Protocols *object[struct {
			Table       text
			State       text
			Changed     text `json:"state_changed"`
			Description text
			BGPState    text        `json:"bgp_state"`
			Address     text        `json:"neighbor_address"`
			AS          num         `json:"neighbor_as"`
			Limit       num         `json:"import_limit"`
			LimitAt     num         `json:"route_limit_at"`
			Counts      object[num] `json:"routes"`
		}]
	}
	if err := c.get(ctx, base, "protocols/bgp", fresh, &d); err != nil {
		return nil, 0, err
	}
	if d.Protocols == nil {
		return nil, 0, &Error{"bad_answer", "no sessions"}
	}
	list = []Session{}
	for name, p := range *d.Protocols {
		s := Session{Name: name, Table: string(p.Table), Description: string(p.Description), Up: strings.EqualFold(string(p.State), "up"), State: string(p.BGPState), Since: string(p.Changed),
			Neighbour: string(p.Address), ASN: int64(p.AS), Imported: int64(p.Counts["imported"]), Exported: int64(p.Counts["exported"]), Limit: int64(p.Limit), LimitUsed: int64(p.LimitAt)}
		if s.State == "" {
			s.State = string(p.State)
		}
		if s.LimitUsed == 0 {
			s.LimitUsed = s.Imported
		}
		list = append(list, s)
	}
	slices.SortFunc(list, func(a, b Session) int { return cmp.Or(cmp.Compare(a.ASN, b.ASN), cmp.Compare(a.Name, b.Name)) })
	return list, int64(d.API.MaxRoutes), nil
}

type Route struct {
	Network          string    `json:"network"`
	Gateway          string    `json:"gateway"`
	Protocol         string    `json:"protocol"`
	LearntFrom       string    `json:"learntFrom"`
	Age              string    `json:"age"`
	Primary          bool      `json:"primary"`
	ASPath           []string  `json:"asPath"`
	NextHop          string    `json:"nextHop"`
	MED              string    `json:"med"`
	LocalPref        string    `json:"localPref"`
	Communities      [][]int64 `json:"communities"`
	LargeCommunities [][]int64 `json:"largeCommunities"`
}

// Scope says which routes to list.
type Scope string

const (
	Table    Scope = "table"    // everything in a table
	Protocol Scope = "protocol" // what a session sent to the router
	Export   Scope = "export"   // what the router sends to a session
)

var nameForm = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)

// ValidName guards the names that end up on the router's control socket.
func ValidName(s string) bool { return nameForm.MatchString(s) }

func ValidScope(s Scope) bool { return s == Table || s == Protocol || s == Export }

func (c *Client) routes(ctx context.Context, base, path string, fresh bool) ([]Route, error) {
	var d struct {
		Routes *[]struct {
			Network  text
			Gateway  text
			Protocol text `json:"from_protocol"`
			Learnt   text `json:"learnt_from"`
			Age      text
			Primary  bool
			BGP      struct {
				Path      words   `json:"as_path"`
				NextHop   text    `json:"next_hop"`
				MED       text    `json:"med"`
				LocalPref text    `json:"local_pref"`
				Standard  [][]num `json:"communities"`
				Large     [][]num `json:"large_communities"`
			}
		}
	}
	if err := c.get(ctx, base, path, fresh, &d); err != nil {
		return nil, err
	}
	if d.Routes == nil {
		return nil, &Error{"bad_answer", "no routes"}
	}
	out := make([]Route, 0, len(*d.Routes))
	for _, r := range *d.Routes {
		out = append(out, Route{Network: string(r.Network), Gateway: string(r.Gateway), Protocol: string(r.Protocol), LearntFrom: string(r.Learnt), Age: string(r.Age), Primary: r.Primary,
			ASPath: append([]string{}, r.BGP.Path...), NextHop: string(r.BGP.NextHop), MED: string(r.BGP.MED), LocalPref: string(r.BGP.LocalPref),
			Communities: groups(r.BGP.Standard, 2), LargeCommunities: groups(r.BGP.Large, 3)})
	}
	return out, nil
}

func groups(in [][]num, size int) [][]int64 {
	out := [][]int64{}
	for _, g := range in {
		if len(g) != size {
			continue
		}
		v := make([]int64, size)
		for i, n := range g {
			v[i] = int64(n)
		}
		out = append(out, v)
	}
	return out
}

func (c *Client) Routes(ctx context.Context, base string, scope Scope, name string, fresh bool) ([]Route, error) {
	if !ValidName(name) || !ValidScope(scope) {
		return nil, &Error{"unknown", ""}
	}
	return c.routes(ctx, base, fmt.Sprintf("routes/%s/%s", scope, name), fresh)
}

// Lookup returns the routes for one prefix.
func (c *Client) Lookup(ctx context.Context, base string, p netip.Prefix, scope Scope, name string, fresh bool) ([]Route, error) {
	if !ValidName(name) || !ValidScope(scope) || !p.IsValid() {
		return nil, &Error{"unknown", ""}
	}
	return c.routes(ctx, base, fmt.Sprintf("route/%s/%s/%s", url.PathEscape(p.String()), scope, name), fresh)
}

// Tagged returns a session's routes carrying any large community x:y:*.
func (c *Client) Tagged(ctx context.Context, base, protocol string, x, y int64, fresh bool) ([]Route, error) {
	if !ValidName(protocol) {
		return nil, &Error{"unknown", ""}
	}
	return c.routes(ctx, base, fmt.Sprintf("routes/lc-zwild/protocol/%s/%d/%d", protocol, x, y), fresh)
}

// Tables lists the routing tables the router has.
func (c *Client) Tables(ctx context.Context, base string) ([]string, error) {
	var d struct {
		Symbols *object[json.RawMessage]
	}
	if err := c.get(ctx, base, "symbols", false, &d); err != nil {
		return nil, err
	}
	if d.Symbols == nil {
		return nil, &Error{"bad_answer", "no symbols"}
	}
	var names words
	_ = names.UnmarshalJSON((*d.Symbols)["routing table"])
	out := slices.DeleteFunc([]string(names), func(s string) bool { return !ValidName(s) })
	slices.Sort(out)
	return out, nil
}
