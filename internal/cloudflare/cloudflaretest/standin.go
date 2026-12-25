// Package cloudflaretest stands in for Cloudflare in tests, which never contact
// the real one. It keeps to what Cloudflare documents: lists in pages, batches
// that work as a whole or not at all, limits, and errors with codes.
package cloudflaretest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"peerloom/internal/cloudflare"
)

// Token is the one that the stand-in accepts.
const Token = "standin-token"

type Standin struct {
	sync.Mutex
	Zones   []cloudflare.Zone
	Records map[string][]cloudflare.Record // by the id of the zone

	Status   string   // of the token, "active" when empty
	Expires  string   // when it runs out
	ReadOnly []string // ids of zones whose records the token may read but not change
	NoZones  bool     // the token has no right to see zones
	Account  bool     // the token belongs to an account, which the check of tokens does not know
	Page     int      // most entries on a page
	Most     int      // records that a zone may hold, 200 when zero
	Refuse   string   // host names that begin like this are not accepted
	Busy     int      // how many requests from now on are told to come back
	After    int      // the seconds they are told to wait
	Down     bool     // no connection
	Lose     int      // changes from now on that are made while their answer is lost
	Cut      int      // answers from now on that stop in the middle

	Hook func(call string) // runs before each request is answered, with its method and path

	Calls   []string // method and path of each request
	Batches []cloudflare.Batch
	next    int
}

// Add puts a record of somebody else into a zone and returns its id.
func (s *Standin) Add(zone, name, content, comment string) string {
	s.Lock()
	defer s.Unlock()
	return s.add(zone, cloudflare.Record{Type: "PTR", Name: name, Content: content, Comment: comment, TTL: 1})
}

func (s *Standin) add(zone string, r cloudflare.Record) string {
	s.next++
	r.ID = fmt.Sprintf("rec%d", s.next)
	if s.Records == nil {
		s.Records = map[string][]cloudflare.Record{}
	}
	s.Records[zone] = append(s.Records[zone], r)
	return r.ID
}

// Say lists a zone as "name content", in order.
func (s *Standin) Say(zone string) (out []string) {
	s.Lock()
	defer s.Unlock()
	for _, r := range s.Records[zone] {
		out = append(out, r.Name+" "+r.Content)
	}
	slices.Sort(out)
	return out
}

type cut struct{ io.Reader }

func (c cut) Read(b []byte) (int, error) {
	n, err := c.Reader.Read(b)
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (s *Standin) RoundTrip(r *http.Request) (*http.Response, error) {
	path, ok := strings.CutPrefix(r.URL.Path, "/client/v4")
	if s.Hook != nil {
		s.Hook(r.Method + " " + path)
	}
	s.Lock()
	defer s.Unlock()
	if !ok || r.URL.Scheme != "https" || r.URL.Host != "api.cloudflare.com" || r.Header.Get("User-Agent") != "Peerloom" {
		return nil, fmt.Errorf("stand-in: this request would go to %s as %q", r.URL, r.Header.Get("User-Agent"))
	}
	s.Calls = append(s.Calls, r.Method+" "+path)
	if s.Down {
		return nil, errors.New("connection refused")
	}
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		r.Body.Close()
	}
	status, head, answer := s.answer(r, path, r.URL.Query(), body)
	raw, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	res := &http.Response{StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)), Header: head, Request: r, Body: io.NopCloser(strings.NewReader(string(raw)))}
	switch {
	case s.Lose > 0 && strings.HasSuffix(path, "/batch") && status == 200:
		s.Lose--
		return nil, errors.New("connection reset by peer")
	case s.Cut > 0:
		s.Cut--
		res.Body = io.NopCloser(cut{strings.NewReader(string(raw[:len(raw)/2]))})
	}
	return res, nil
}

type reply map[string]any

func refuse(code int, message string) reply {
	return reply{"success": false, "errors": []reply{{"code": code, "message": message}}, "messages": []any{}, "result": nil}
}
func accept(result any) reply {
	return reply{"success": true, "errors": []any{}, "messages": []any{}, "result": result}
}

func (s *Standin) answer(r *http.Request, path string, q url.Values, body []byte) (int, http.Header, any) {
	head := http.Header{"Content-Type": {"application/json"}}
	if s.Busy > 0 {
		s.Busy--
		head.Set("Retry-After", strconv.Itoa(max(s.After, 1)))
		return 429, head, refuse(971, "Please wait and consider throttling your request speed")
	}
	known := r.Header.Get("Authorization") == "Bearer "+Token
	works := known && (s.Status == "" || s.Status == "active")
	if path == "/user/tokens/verify" {
		if !known || s.Account {
			return 401, head, refuse(1000, "Invalid API Token")
		}
		t := reply{"id": "token", "status": "active"}
		if s.Status != "" {
			t["status"] = s.Status
		}
		if s.Expires != "" {
			t["expires_on"] = s.Expires
		}
		return 200, head, accept(t)
	}
	if !works {
		return 403, head, refuse(9109, "Invalid access token")
	}
	if path == "/zones" {
		if s.NoZones {
			return 403, head, refuse(9109, "Unauthorized to access requested resource")
		}
		return 200, head, pages(s.Zones, q, s.Page, 50)
	}
	id, batch := "", false
	if rest, ok := strings.CutPrefix(path, "/zones/"); ok {
		id, rest, _ = strings.Cut(rest, "/")
		batch = rest == "dns_records/batch"
	}
	if !slices.ContainsFunc(s.Zones, func(z cloudflare.Zone) bool { return z.ID == id }) {
		return 403, head, refuse(10000, "Authentication error")
	}
	if !batch {
		var all []cloudflare.Record
		for _, x := range s.Records[id] {
			if q.Get("type") == "" || x.Type == q.Get("type") {
				all = append(all, x)
			}
		}
		return 200, head, pages(all, q, s.Page, 5_000_000)
	}
	if slices.Contains(s.ReadOnly, id) {
		return 403, head, refuse(10000, "Authentication error")
	}
	var b cloudflare.Batch
	if err := json.Unmarshal(body, &b); err != nil {
		return 400, head, refuse(9207, "Request body is invalid.")
	}
	s.Batches = append(s.Batches, b)
	before, made := slices.Clone(s.Records[id]), s.next
	done, code, why := s.batch(id, b)
	if code != 0 {
		s.Records[id], s.next = before, made // all of it is undone
		return 400, head, refuse(code, why)
	}
	return 200, head, accept(done)
}

func (s *Standin) batch(zone string, b cloudflare.Batch) (done cloudflare.Batch, code int, why string) {
	if len(b.Deletes)+len(b.Patches)+len(b.Posts) > cloudflare.PerCall {
		return done, 81100, "Too many operations in one batch"
	}
	at := func(id string) int {
		return slices.IndexFunc(s.Records[zone], func(r cloudflare.Record) bool { return r.ID == id })
	}
	check := func(r cloudflare.Record) (int, string) {
		if s.Refuse != "" && strings.HasPrefix(r.Content, s.Refuse) {
			return 1004, "DNS Validation Error"
		}
		if strings.HasSuffix(r.Content, ".") || strings.HasSuffix(r.Name, ".") || len(r.Comment) > 100 || r.TTL != 1 && (r.TTL < 60 || r.TTL > 86400) {
			return 9000, "DNS record is invalid."
		}
		for _, x := range s.Records[zone] {
			if x.ID != r.ID && x.Name == r.Name && x.Content == r.Content {
				return 81058, "An identical record already exists."
			}
		}
		return 0, ""
	}
	for _, d := range b.Deletes {
		i := at(d.ID)
		if i < 0 {
			return done, 81044, "Record does not exist."
		}
		done.Deletes = append(done.Deletes, s.Records[zone][i])
		s.Records[zone] = slices.Delete(slices.Clone(s.Records[zone]), i, i+1)
	}
	for _, p := range b.Patches {
		i := at(p.ID)
		if i < 0 {
			return done, 81044, "Record does not exist."
		}
		r := s.Records[zone][i]
		if p.Content != "" {
			r.Content = p.Content
		}
		if p.TTL != 0 {
			r.TTL = p.TTL
		}
		if p.Comment != "" {
			r.Comment = p.Comment
		}
		if code, why := check(r); code != 0 {
			return done, code, why
		}
		s.Records[zone] = slices.Clone(s.Records[zone])
		s.Records[zone][i] = r
		done.Patches = append(done.Patches, r)
	}
	most := s.Most
	if most == 0 {
		most = 200
	}
	for _, p := range b.Posts {
		if code, why := check(p); code != 0 {
			return done, code, why
		}
		if len(s.Records[zone]) >= most {
			return done, 81045, "The record quota has been exceeded."
		}
		s.add(zone, p)
		done.Posts = append(done.Posts, s.Records[zone][len(s.Records[zone])-1])
	}
	return done, 0, ""
}

func pages[T any](all []T, q url.Values, most, limit int) reply {
	per, _ := strconv.Atoi(q.Get("per_page"))
	per = min(max(per, 1), limit)
	if most > 0 {
		per = min(per, most)
	}
	n, _ := strconv.Atoi(q.Get("page"))
	n = max(n, 1)
	from := min((n-1)*per, len(all))
	part := append([]T{}, all[from:min(from+per, len(all))]...)
	out := accept(part)
	out["result_info"] = reply{"page": n, "per_page": per, "count": len(part), "total_count": len(all), "total_pages": (len(all) + per - 1) / per}
	return out
}
