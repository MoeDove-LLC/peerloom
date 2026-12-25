package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/registry"
)

func registryName(ctx context.Context, q peeringQuerier, asn int64) (*registry.Name, error) {
	n := registry.Name{ASN: asn}
	err := q.QueryRowContext(ctx, `SELECT name, class, country FROM as_names WHERE asn = ?`, asn).Scan(&n.Name, &n.Class, &n.Country)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &n, err
}

const registryMostNames = 500

// registryNames is for lists and paths in which AS numbers stand alone. Members
// have the name that the exchange gives them, everybody else that of the list.
func (a *API) registryNames(w http.ResponseWriter, r *http.Request) error {
	asked := []int64{}
	for s := range strings.SplitSeq(r.URL.Query().Get("asns"), ",") {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 && len(asked) < registryMostNames {
			asked = append(asked, n)
		}
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT w.value, coalesce((SELECT m.display_name FROM members m WHERE m.asn = w.value AND `+membersListed+` ORDER BY m.id LIMIT 1), n.name, ''), coalesce(n.class,''), coalesce(n.country,'')
		FROM (SELECT DISTINCT value FROM json_each(?)) w LEFT JOIN as_names n ON n.asn = w.value`, peeringJSON(asked))
	all, err := collect(rs, err, func(rs *sql.Rows, n *registry.Name) error { return rs.Scan(&n.ASN, &n.Name, &n.Class, &n.Country) })
	if err != nil {
		return err
	}
	out := []registry.Name{}
	for _, n := range all {
		if n.Name != "" {
			out = append(out, n)
		}
	}
	return httpx.JSON(w, 200, map[string]any{"items": out})
}

// registryNamesInfo says how old the list is, for the page of the settings.
func (a *API) registryNamesInfo(w http.ResponseWriter, r *http.Request) error {
	i, err := registry.ReadNamesInfo(r.Context(), a.DB)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, i)
}

// registryNumberV4 answers scripts in the form they know: a line for each value.
func (a *API) registryNumberV4(w http.ResponseWriter, r *http.Request) error {
	text := chi.URLParam(r, "asn")
	if len(text) > 2 && strings.EqualFold(text[:2], "as") {
		text = text[2:]
	}
	unknown := &httpx.Error{Status: 404, Code: "asn_unknown", Message: "The list has no name for this AS number"}
	asn, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return unknown
	}
	n, err := registryName(r.Context(), a.DB, asn)
	if err != nil {
		return err
	}
	if n == nil {
		var some bool
		if err := a.DB.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM as_names)`).Scan(&some); err != nil {
			return err
		}
		if !some {
			return &httpx.Error{Status: 404, Code: "as_names_off", Message: "No names of AS numbers are stored. An operator can switch them on in the settings"}
		}
		return unknown
	}
	if r.URL.Query().Get("format") == "json" {
		type member struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		}
		out := struct {
			*registry.Name
			Member *member `json:"member"`
		}{Name: n}
		var m member
		if err := a.DB.QueryRowContext(r.Context(), `SELECT m.id, m.name FROM members m WHERE m.asn = ? AND `+membersListed+` ORDER BY m.id LIMIT 1`, asn).Scan(&m.ID, &m.Name); err == nil {
			out.Member = &m
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return httpx.JSON(w, 200, out)
	}
	return platformPlain(w, fmt.Sprintf("Number  : %d\nName    : %s\nClass   : %s\nCountry : %s\n", n.ASN, n.Name, n.Class, n.Country))
}

// registryAnswer is what a whois server said.
type registryAnswer struct {
	Server string `json:"server"`
	At     string `json:"at"`
	Text   string `json:"text"`
	until  time.Time
}

// Answers are kept for half a day, as the older system did. Failures are not:
// the next question goes out again. Each person may let 30 questions a minute
// go out, since they reach somebody else's server.
var (
	registryAnswers struct {
		sync.Mutex
		by map[string]registryAnswer
	}
	registryPace = &peopleLimiter{max: 30, window: time.Minute}
)

const (
	registryKeep    = 12 * time.Hour
	registryAtMost  = 2000 // answers
	registryLongest = 12 * time.Second
)

// registryAsk asks about an address, or a prefix when bits is not negative.
func (a *API) registryAsk(ctx context.Context, ip netip.Addr, bits int) (registryAnswer, error) {
	set, err := registryLoadLookups(ctx, a.DB)
	if err != nil {
		return registryAnswer{}, err
	}
	if !set.Whois {
		return registryAnswer{}, &httpx.Error{Status: 503, Code: "whois_off", Message: "Whois questions are switched off in the settings"}
	}
	question := ip.String()
	if bits >= 0 {
		question += "/" + strconv.Itoa(bits)
	}
	server := set.WhoisHost
	if set.WhoisPort != 43 {
		server += " " + strconv.Itoa(set.WhoisPort)
	}
	now, key := platformNow(), server+" "+question
	registryAnswers.Lock()
	known, found := registryAnswers.by[key]
	registryAnswers.Unlock()
	if found && now.Before(known.until) {
		return known, nil
	}
	who := identity.From(ctx)
	if !registryPace.allow(strconv.FormatInt(who.UserID, 10), now) {
		return registryAnswer{}, &httpx.Error{Status: 429, Code: "whois_pace", Message: "Too many questions. Wait a minute"}
	}
	ctx, cancel := context.WithTimeout(ctx, registryLongest)
	defer cancel()
	text, err := registry.Whois(ctx, set.WhoisHost, set.WhoisPort, question)
	if err != nil {
		slog.WarnContext(ctx, "whois question failed", "server", server, "err", err)
		e := &httpx.Error{Status: 502, Code: "whois_unreachable", Message: "The whois server did not answer"}
		if who.Role == identity.Operator {
			e.Details = map[string]string{"detail": err.Error()}
		}
		return registryAnswer{}, e
	}
	out := registryAnswer{Server: server, At: platformStamp(now), Text: text, until: now.Add(registryKeep)}
	registryAnswers.Lock()
	defer registryAnswers.Unlock()
	if registryAnswers.by == nil || len(registryAnswers.by) >= registryAtMost {
		registryAnswers.by = map[string]registryAnswer{} // rare, and only costs a question each
	}
	registryAnswers.by[key] = out
	return out, nil
}

// registryWhois is the button on the page of lookups. The value is the one that
// the lookup gave back.
func (a *API) registryWhois(w http.ResponseWriter, r *http.Request) error {
	p, err := netip.ParsePrefix(r.URL.Query().Get("q"))
	if err != nil {
		return httpx.Invalid(map[string]string{"q": "lookup"})
	}
	bits := p.Bits()
	if bits == p.Addr().BitLen() {
		bits = -1
	}
	out, err := a.registryAsk(r.Context(), p.Addr(), bits)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) registryWhoisV4(w http.ResponseWriter, r *http.Request) error {
	ip, err := netip.ParseAddr(chi.URLParam(r, "prefix"))
	if err != nil || ip.Zone() != "" {
		return &httpx.Error{Status: 400, Code: "bad_prefix", Message: "Invalid prefix"}
	}
	bits := -1
	if mask := chi.URLParam(r, "mask"); mask != "" {
		if bits, err = strconv.Atoi(mask); err != nil || bits < 0 || bits > ip.BitLen() {
			return &httpx.Error{Status: 400, Code: "bad_mask", Message: "Invalid mask"}
		}
	}
	out, err := a.registryAsk(r.Context(), ip, bits)
	if err != nil {
		return err
	}
	return platformPlain(w, out.Text)
}
