// Package atlas speaks the part of RIPE Atlas that the paths between members
// need: which probes stand in a network, one-off traceroutes, and what came of
// them.
package atlas

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"time"
)

const (
	host = "atlas.ripe.net"
	// address is fixed here, so the key can go nowhere else.
	address = "https://" + host + "/api/v2"

	perCall   = 30 * time.Second
	maxAnswer = 16 << 20
	maxPages  = 100
)

// Credits is what RIPE takes for one of our measurements: 10 for each of the
// three packets to a hop, and twice that because it is made only once.
const Credits = 60

// Client asks RIPE Atlas. Only what costs credits or stops something carries the
// key; everything read here is public.
type Client struct {
	Key string
	Via http.RoundTripper // nil means over the network; tests put a stand-in here
}

// Error says why a request led to nothing. Code is one of ours:
//
//	denied       the key is not accepted, or not for this
//	busy         too many requests
//	unreachable  no connection, or no answer in time
//	trouble      a failure at RIPE
//	unreadable   an answer that is cut off or is something else
//	gone         there is no such measurement
//	refused      what was sent is not accepted
type Error struct {
	Code   string
	Detail string // the words of RIPE or of the network
	// Unclear means that the request left and no answer says what became of it.
	Unclear bool
}

func (e *Error) Error() string { return strings.TrimSuffix("RIPE Atlas: "+e.Code+": "+e.Detail, ": ") }

// Trouble returns the failure behind an error that would meet every other request
// as well, so there is no point in sending more now. Otherwise it is nil.
func Trouble(err error) *Error {
	if e := (*Error)(nil); errors.As(err, &e) && (e.Code == "denied" || e.Code == "busy" || e.Code == "unreachable" || e.Code == "trouble") {
		return e
	}
	return nil
}

// words takes the explanation out of an answer: {"error":{"title","detail","errors":[{"detail"}]}}.
func words(raw []byte) string {
	var v struct {
		Error struct {
			Title, Detail string
			Errors        []struct{ Detail string }
		}
	}
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	said := []string{}
	for _, s := range append([]struct{ Detail string }{{v.Error.Detail}}, v.Error.Errors...) {
		if s.Detail != "" {
			said = append(said, s.Detail)
		}
	}
	if len(said) == 0 {
		return v.Error.Title
	}
	return strings.Join(said, "; ")
}

func (c *Client) call(ctx context.Context, method, path string, key bool, body, into any) error {
	var send io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		send = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, perCall)
	defer cancel()
	left := false
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(i httptrace.WroteRequestInfo) { left = i.Err == nil }})
	req, err := http.NewRequestWithContext(ctx, method, address+path, send)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Peerloom")
	if key {
		req.Header.Set("Authorization", "Key "+c.Key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{Transport: c.Via, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if key || r.URL.Scheme != "https" || r.URL.Host != host || len(via) > 3 {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		if u := (*url.Error)(nil); errors.As(err, &u) {
			err = u.Err // without the address, which says nothing new
		}
		return &Error{Code: "unreachable", Detail: err.Error(), Unclear: left}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil || len(raw) > maxAnswer {
		return &Error{Code: "unreadable", Detail: "the answer is not complete", Unclear: true}
	}
	said := words(raw)
	if said == "" {
		said = res.Status
	}
	if c.Key != "" {
		said = strings.ReplaceAll(said, c.Key, "•••") // it is stored and shown
	}
	switch s := res.StatusCode; {
	case s == http.StatusUnauthorized || s == http.StatusForbidden:
		return &Error{Code: "denied", Detail: said}
	case s == http.StatusTooManyRequests:
		return &Error{Code: "busy", Detail: said}
	case s >= 500:
		return &Error{Code: "trouble", Detail: said, Unclear: true}
	case s == http.StatusNotFound:
		return &Error{Code: "gone", Detail: said}
	case s >= 400:
		return &Error{Code: "refused", Detail: said}
	case s >= 300:
		return &Error{Code: "unreadable", Detail: said}
	}
	if into == nil {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return &Error{Code: "unreadable", Detail: err.Error(), Unclear: true}
	}
	return nil
}

// Probe is a public probe that is connected now.
type Probe struct {
	ID       int64
	V4, V6   string // as RIPE sees them; empty when it has none
	Anchor   bool
	Status   string
	LastSeen time.Time
	// Broken names the protocols, 4 and 6, that RIPE has found not to work there.
	Broken []int
}

// Probes lists the public and connected probes whose address of this protocol
// belongs to an AS number. The list is whole or there is an error: who is missing
// from it has no probe any more.
func (c *Client) Probes(ctx context.Context, asn int64, family int) ([]Probe, error) {
	out, seen := []Probe{}, map[int64]bool{}
	for page := 1; page <= maxPages; page++ {
		var got struct {
			Count   *int
			Next    *string
			Results []struct {
				ID       int64
				V4       string `json:"address_v4"`
				V6       string `json:"address_v6"`
				Anchor   bool   `json:"is_anchor"`
				Status   struct{ Name string }
				LastSeen int64 `json:"last_connected"`
				Tags     []struct{ Slug string }
			}
		}
		if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/probes/?asn_v%d=%d&is_public=true&status=1&page_size=100&page=%d", family, asn, page), false, nil, &got); err != nil {
			return nil, err
		}
		if got.Count == nil {
			return nil, &Error{Code: "unreadable", Detail: "the answer is no list of probes"}
		}
		for _, x := range got.Results {
			if x.ID < 1 || seen[x.ID] {
				continue
			}
			seen[x.ID] = true
			p := Probe{ID: x.ID, V4: plain(x.V4), V6: plain(x.V6), Anchor: x.Anchor, Status: x.Status.Name}
			if x.LastSeen > 0 {
				p.LastSeen = time.Unix(x.LastSeen, 0).UTC()
			}
			for _, t := range x.Tags {
				for _, f := range []int{4, 6} {
					if t.Slug == fmt.Sprintf("system-ipv%d-doesnt-work", f) {
						p.Broken = append(p.Broken, f)
					}
				}
			}
			out = append(out, p)
		}
		if got.Next == nil {
			if len(out) < *got.Count {
				break
			}
			return out, nil
		}
	}
	return nil, &Error{Code: "unreadable", Detail: "the list of probes is not complete"}
}

// Start asks for one traceroute from any probe in the network with this AS number
// to an address, now and once. The number is that of the measurement at RIPE. The
// mark is in its description, for Find.
func (c *Client) Start(ctx context.Context, asn int64, to string, family int, mark string) (int64, error) {
	type object = map[string]any
	body := object{
		"definitions": []object{{"type": "traceroute", "af": family, "target": to, "protocol": "ICMP", "is_oneoff": true, "is_public": true, "description": "Path between two networks at an Internet exchange, " + mark}},
		"probes":      []object{{"requested": 1, "type": "asn", "value": asn}},
		"is_oneoff":   true, // the tools of RIPE name it here, or it would go on for ever
	}
	var got struct{ Measurements []int64 }
	if err := c.call(ctx, http.MethodPost, "/measurements/", true, body, &got); err != nil {
		return 0, err
	}
	if len(got.Measurements) != 1 || got.Measurements[0] < 1 {
		return 0, &Error{Code: "unreadable", Detail: "the answer names no measurement", Unclear: true}
	}
	return got.Measurements[0], nil
}

// Find looks for a measurement by its mark, when nobody knows whether RIPE has taken
// it. The number is 0 when RIPE has none.
func (c *Client) Find(ctx context.Context, mark string) (int64, error) {
	var got struct {
		Count   *int
		Results []struct {
			ID          int64
			Description string
		}
	}
	if err := c.call(ctx, http.MethodGet, "/measurements/?search="+url.QueryEscape(mark), false, nil, &got); err != nil {
		return 0, err
	}
	for _, x := range got.Results {
		if strings.HasSuffix(x.Description, mark) {
			return x.ID, nil
		}
	}
	if got.Count == nil || *got.Count > 0 {
		return 0, &Error{Code: "unreadable", Detail: "the answer is about other measurements"}
	}
	return 0, nil
}

// Status returns what RIPE says about a measurement: Specified, Scheduled,
// Ongoing, Stopped, Forced to stop, No suitable probes, Failed or Archived.
func (c *Client) Status(ctx context.Context, id int64) (string, error) {
	var got struct{ Status struct{ Name string } }
	if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/measurements/%d/", id), false, nil, &got); err != nil {
		return "", err
	}
	if got.Status.Name == "" {
		return "", &Error{Code: "unreadable", Detail: "the answer names no state"}
	}
	return got.Status.Name, nil
}

// Results returns what the probe reported, for Parse.
func (c *Client) Results(ctx context.Context, id int64) (json.RawMessage, error) {
	var got json.RawMessage
	err := c.call(ctx, http.MethodGet, fmt.Sprintf("/measurements/%d/results/?format=json", id), false, nil, &got)
	return got, err
}

// Stop ends a measurement. One that is over already is no failure.
func (c *Client) Stop(ctx context.Context, id int64) error {
	err := c.call(ctx, http.MethodDelete, fmt.Sprintf("/measurements/%d/", id), true, nil, nil)
	if err != nil && Trouble(err) == nil {
		return nil
	}
	return err
}
