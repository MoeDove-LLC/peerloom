// Package cloudflare speaks the part of Cloudflare's interface for DNS that the
// PTR records of an exchange need: listing zones and records, and changing many
// records in one call.
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// address is fixed here, so the token can go nowhere else.
const address = "https://api.cloudflare.com/client/v4"

// PerCall is the most changes that one call may hold on every plan.
const PerCall = 200

const (
	perCallTime = 30 * time.Second
	maxAnswer   = 32 << 20
)

// Client is for one run or one click. It is not safe for use from two places at once.
type Client struct {
	Token string
	Via   http.RoundTripper // nil means over the network; tests put a stand-in here
	// Calls is how many requests it may send. Others use the same allowance of
	// 1200 in five minutes, and a fault here must not use it up.
	Calls int
}

// Error says why a request led to nothing. Code is one of ours:
//
//	denied       the token is not accepted, or not for this
//	busy         too many requests, Retry says how long to wait
//	unreachable  no connection, or no answer in time
//	trouble      a failure at Cloudflare
//	unreadable   an answer that is cut off or is something else
//	full         the zone holds as many records as its plan allows
//	refused      what was sent is not accepted
//	spent        Calls ran out
type Error struct {
	Code   string
	Detail string // the words of Cloudflare or of the network
	Retry  time.Duration
	Gone   bool // the record in question does not exist
	Twin   bool // there is one with this name and content already
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return "cloudflare: " + e.Code
	}
	return "cloudflare: " + e.Code + ": " + e.Detail
}

// Unclear tells that a change may have been made although no answer says so.
func (e *Error) Unclear() bool {
	return e.Code == "unreachable" || e.Code == "trouble" || e.Code == "unreadable"
}

// Code returns the code of a failure, or "" when it has another cause.
func Code(err error) string {
	if e := (*Error)(nil); errors.As(err, &e) {
		return e.Code
	}
	return ""
}

type Zone struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"` // active once the parent zone leads to Cloudflare, before that initializing or pending
}

// Record is one PTR record. Empty fields are left out of what is sent.
type Record struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type,omitempty"`
	Name    string `json:"name,omitempty"`
	Content string `json:"content,omitempty"`
	TTL     int    `json:"ttl,omitempty"` // 1 is "automatic"
	Comment string `json:"comment,omitempty"`
}

// Batch holds changes that are made together or not at all, in this order.
type Batch struct {
	Deletes []Record `json:"deletes,omitempty"`
	Patches []Record `json:"patches,omitempty"`
	Posts   []Record `json:"posts,omitempty"`
}

type page struct {
	Page       int `json:"page"`
	TotalCount int `json:"total_count"`
}

type problem struct {
	Code    int       `json:"code"`
	Message string    `json:"message"`
	Chain   []problem `json:"error_chain"`
}

func words(all []problem) (said []string) {
	for _, p := range all {
		s := p.Message
		if p.Code != 0 {
			s = fmt.Sprintf("%s (%d)", s, p.Code)
		}
		said = append(append(said, s), words(p.Chain)...)
	}
	return said
}

func has(all []problem, codes ...int) bool {
	for _, p := range all {
		for _, c := range codes {
			if p.Code == c {
				return true
			}
		}
		if has(p.Chain, codes...) {
			return true
		}
	}
	return false
}

func (c *Client) call(ctx context.Context, method, path string, body, into any) (*page, error) {
	if c.Calls <= 0 {
		return nil, &Error{Code: "spent"}
	}
	c.Calls--
	var send io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		send = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, perCallTime)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, address+path, send)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("User-Agent", "Peerloom")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// A redirect could lead the token to another place.
	client := http.Client{Transport: c.Via, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		if u := (*url.Error)(nil); errors.As(err, &u) {
			err = u.Err // without the address, which says nothing new
		}
		return nil, &Error{Code: "unreachable", Detail: err.Error()}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil || len(raw) > maxAnswer {
		return nil, &Error{Code: "unreadable", Detail: "the answer is not complete"}
	}
	var answer struct {
		Success bool            `json:"success"`
		Errors  []problem       `json:"errors"`
		Result  json.RawMessage `json:"result"`
		Info    *page           `json:"result_info"`
	}
	bad := json.Unmarshal(raw, &answer)
	said := strings.ReplaceAll(strings.Join(words(answer.Errors), "; "), c.Token, "…") // these words are stored and shown
	if said == "" {
		said = res.Status
	}
	said = strings.ToValidUTF8(said[:min(len(said), 1000)], "")
	switch s := res.StatusCode; {
	case s == http.StatusTooManyRequests:
		n, err := strconv.Atoi(res.Header.Get("Retry-After"))
		if err != nil || n < 1 {
			n = 60
		}
		return nil, &Error{Code: "busy", Detail: said, Retry: time.Duration(min(n, 3600)) * time.Second}
	case s >= 500:
		return nil, &Error{Code: "trouble", Detail: said}
	case s == http.StatusUnauthorized, s == http.StatusForbidden, s == http.StatusBadRequest && has(answer.Errors, 6003, 9109, 10000):
		return nil, &Error{Code: "denied", Detail: said}
	case bad != nil || s >= 300 && s < 400:
		return nil, &Error{Code: "unreadable", Detail: said}
	case s >= 400 || !answer.Success:
		code := "refused"
		if has(answer.Errors, 81045) || strings.Contains(strings.ToLower(said), "quota") {
			code = "full"
		}
		return nil, &Error{Code: code, Detail: said, Gone: s == http.StatusNotFound || has(answer.Errors, 81044), Twin: has(answer.Errors, 81057, 81058)}
	}
	if into != nil {
		if err := json.Unmarshal(answer.Result, into); err != nil {
			return nil, &Error{Code: "unreadable", Detail: err.Error()}
		}
	}
	return answer.Info, nil
}

// list reads every page. Records come and go while it reads, so it counts: a
// list with something missing would look as if somebody had deleted it.
func list[T any](ctx context.Context, c *Client, path string, id func(T) string) ([]T, error) {
	for try := 0; ; try++ {
		all, seen, total := []T{}, map[string]bool{}, 0
		for n := 1; ; n++ {
			var got []T
			info, err := c.call(ctx, http.MethodGet, path+"&page="+strconv.Itoa(n), nil, &got)
			if err != nil {
				return nil, err
			}
			if info == nil {
				return nil, &Error{Code: "unreadable", Detail: "the answer does not say how many entries there are"}
			}
			total = info.TotalCount
			before := len(all)
			for _, x := range got {
				if !seen[id(x)] {
					seen[id(x)] = true
					all = append(all, x)
				}
			}
			if len(all) == before || len(all) >= total {
				break
			}
		}
		if len(all) == total {
			return all, nil
		}
		if try > 0 {
			return nil, &Error{Code: "unreadable", Detail: fmt.Sprintf("%d of %d entries", len(all), total)}
		}
	}
}

// Zones lists every zone that the token may see.
func (c *Client) Zones(ctx context.Context) ([]Zone, error) {
	return list(ctx, c, "/zones?per_page=50", func(z Zone) string { return z.ID })
}

// Pointers lists the PTR records of a zone, all of them or none.
func (c *Client) Pointers(ctx context.Context, zone string) ([]Record, error) {
	return list(ctx, c, "/zones/"+url.PathEscape(zone)+"/dns_records?type=PTR&order=name&per_page=100", func(r Record) string { return r.ID })
}

// Change makes all changes of b or none. The answer holds the records as they
// are now.
func (c *Client) Change(ctx context.Context, zone string, b Batch) (done Batch, err error) {
	_, err = c.call(ctx, http.MethodPost, "/zones/"+url.PathEscape(zone)+"/dns_records/batch", b, &done)
	return done, err
}

// MayRead finds out whether the token may see the records of a zone.
func (c *Client) MayRead(ctx context.Context, zone string) (bool, error) {
	_, err := c.call(ctx, http.MethodGet, "/zones/"+url.PathEscape(zone)+"/dns_records?type=PTR&per_page=5", nil, nil)
	if Code(err) == "denied" {
		return false, nil
	}
	return err == nil, err
}

// MayChange finds out whether the token may change records, with a change that
// holds nothing. Cloudflare looks at the token before it looks at the content.
func (c *Client) MayChange(ctx context.Context, zone string) (bool, error) {
	_, err := c.Change(ctx, zone, Batch{})
	switch Code(err) {
	case "denied":
		return false, nil
	case "refused", "full":
		return true, nil
	}
	return err == nil, err
}

// Verify asks what became of the token: active, disabled or expired. Tokens
// that belong to an account instead of a person are not known there, though
// they work.
func (c *Client) Verify(ctx context.Context) (status, expires string, err error) {
	var t struct {
		Status  string `json:"status"`
		Expires string `json:"expires_on"`
	}
	_, err = c.call(ctx, http.MethodGet, "/user/tokens/verify", nil, &t)
	return t.Status, t.Expires, err
}
