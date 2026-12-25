package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"peerloom/internal/httpx"
	"peerloom/internal/settings"
)

const membersPeeringDBTimeout = 10 * time.Second

// membersPeeringDBClient never follows a redirect out of TLS, and never one to
// another host: the key is meant for the address in the settings alone.
var membersPeeringDBClient = &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if first := via[0].URL; len(via) > 3 || r.URL.Scheme != first.Scheme || r.URL.Host != first.Host {
		return http.ErrUseLastResponse
	}
	return nil
}}

// membersPeeringDBAddress is where lookups go, empty until somebody has switched
// them on: a new installation asks nobody.
func membersPeeringDBAddress(ctx context.Context, q settings.Queryer) (string, error) {
	var set struct {
		Enabled bool
		URL     string
	}
	if err := settings.Read(ctx, q, "peeringdb", &set); err != nil || !set.Enabled {
		return "", err
	}
	return strings.TrimRight(set.URL, "/"), nil
}

// MemberSuggestions is what PeeringDB publishes about a network, in the shape
// of the member form. Looking it up stores nothing.
type MemberSuggestions struct {
	NetworkID int64          `json:"networkId"`
	Name      string         `json:"name"`
	Fields    map[string]any `json:"fields"`
	Notes     []MemberHint   `json:"notes"`
}

// MemberHint explains why something PeeringDB lists was not suggested as is.
type MemberHint struct {
	Code  string `json:"code"`
	Value string `json:"value"`
}

type membersNetwork struct {
	ID            int64  `json:"id"`
	ASN           int64  `json:"asn"`
	Name          string `json:"name"`
	Website       string `json:"website"`
	IRRAsSet      string `json:"irr_as_set"`
	PolicyGeneral string `json:"policy_general"`
	Prefixes4     *int64 `json:"info_prefixes4"`
	Prefixes6     *int64 `json:"info_prefixes6"`
	Contacts      []struct {
		Role  string `json:"role"`
		Phone string `json:"phone"`
		Email string `json:"email"`
	} `json:"poc_set"`
}

func (a *API) membersPeeringDB(w http.ResponseWriter, r *http.Request) error {
	asn, err := strconv.ParseInt(r.URL.Query().Get("asn"), 10, 64)
	if err != nil || asn < 1 || asn > 4294967294 {
		return httpx.Invalid(map[string]string{"asn": "asn"})
	}
	net, err := a.membersFetchNetwork(r.Context(), asn)
	if err != nil {
		return err
	}
	out, err := a.membersSuggest(r.Context(), net)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

var errNoNetwork = &httpx.Error{Status: 404, Code: "peeringdb_no_network", Message: "PeeringDB lists no network with that ASN"}

func (a *API) membersFetchNetwork(ctx context.Context, asn int64) (*membersNetwork, error) {
	address, err := membersPeeringDBAddress(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	if address == "" {
		return nil, &httpx.Error{Status: 409, Code: "peeringdb_off", Message: "Lookups in PeeringDB are switched off in the settings"}
	}
	nets, err := a.membersAskPeeringDB(ctx, address, url.Values{"asn": {strconv.FormatInt(asn, 10)}, "depth": {"2"}})
	if err != nil {
		return nil, err
	}
	if len(nets) == 0 {
		return nil, errNoNetwork
	}
	return &nets[0], nil
}

// membersAskPeeringDB returns the networks that q describes, none where it
// lists none. Only an answer in its form counts: any web server says 404 when
// the address in the settings is wrong.
func (a *API) membersAskPeeringDB(ctx context.Context, address string, q url.Values) ([]membersNetwork, error) {
	unavailable := &httpx.Error{Status: 502, Code: "peeringdb_unavailable", Message: "PeeringDB did not answer"}
	ctx, cancel := context.WithTimeout(ctx, membersPeeringDBTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/net?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("peeringdb address: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Peerloom")
	if req.URL.Scheme == "https" {
		key, err := settings.OpenSecret(ctx, a.DB, a.Box, "peeringdb.apiKey")
		if err != nil {
			return nil, err
		}
		if key != "" {
			req.Header.Set("Authorization", "Api-Key "+key)
		}
	}
	res, err := membersPeeringDBClient.Do(req)
	if err != nil {
		slog.WarnContext(ctx, "PeeringDB lookup failed", "query", q.Encode(), "err", err)
		return nil, unavailable
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusTooManyRequests:
		return nil, &httpx.Error{Status: 503, Code: "peeringdb_throttled", Message: "PeeringDB is limiting requests. Try again in a few minutes"}
	case res.StatusCode != http.StatusOK && res.StatusCode != http.StatusNotFound:
		slog.WarnContext(ctx, "PeeringDB lookup failed", "query", q.Encode(), "status", res.StatusCode)
		return nil, unavailable
	}
	var body struct{ Data *[]membersNetwork }
	err = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&body)
	switch {
	case err == nil && body.Data != nil:
		return *body.Data, nil
	case err == nil && res.StatusCode == http.StatusNotFound:
		return nil, errNoNetwork
	}
	slog.WarnContext(ctx, "PeeringDB sent an unreadable answer", "query", q.Encode(), "status", res.StatusCode, "err", err)
	return nil, unavailable
}

// membersSuggest turns the answer into form fields. Anything that would not
// pass validation is left out and explained instead.
func (a *API) membersSuggest(ctx context.Context, n *membersNetwork) (MemberSuggestions, error) {
	name := strings.TrimSpace(n.Name)
	out := MemberSuggestions{NetworkID: n.ID, Name: name, Fields: map[string]any{}, Notes: []MemberHint{}}
	put := func(field string, v string) {
		if v != "" {
			out.Fields[field] = v
		}
	}
	put("name", membersCut(name, 255))
	put("displayName", membersCut(name, 30))
	short := strings.Map(func(r rune) rune {
		if r = unicode.ToLower(r); (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, name)
	if short = short[:min(len(short), 10)]; short == "" {
		short = "as" + strconv.FormatInt(n.ASN, 10)
	}
	var used bool
	if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE short_name = ?)`, short).Scan(&used); err != nil {
		return out, err
	}
	if used {
		short = "as" + strconv.FormatInt(n.ASN, 10)
	}
	put("shortName", short)

	c := check{}
	site := strings.TrimSpace(n.Website)
	if membersLink(c, "website", &site); c["website"] == "" {
		put("website", site)
	}
	put("peeringPolicy", map[string]string{"open": "open", "selective": "selective", "restrictive": "selective", "no": "closed"}[strings.ToLower(n.PolicyGeneral)])
	for field, v := range map[string]*int64{"maxPrefixesV4": n.Prefixes4, "maxPrefixesV6": n.Prefixes6} {
		if v != nil && *v > 0 && *v <= 10_000_000 {
			out.Fields[field] = *v
		}
	}
	// A "Policy" contact handles peering requests. Fall back to the NOC.
	contact := func(role string) (email, phone string) {
		for _, p := range n.Contacts {
			if strings.EqualFold(p.Role, role) {
				mail, tel := strings.TrimSpace(p.Email), strings.TrimSpace(p.Phone)
				if bad := (check{}); email == "" && mail != "" {
					if bad.email("v", &mail); len(bad) == 0 {
						email = mail
					}
				}
				if phone == "" && len(tel) <= 25 {
					phone = tel
				}
			}
		}
		return email, phone
	}
	nocEmail, nocPhone := contact("NOC")
	policyEmail, _ := contact("Policy")
	put("nocEmail", nocEmail)
	put("nocPhone", nocPhone)
	if policyEmail == "" {
		policyEmail = nocEmail
	}
	put("peeringEmail", policyEmail)
	return out, a.membersSuggestSet(ctx, n.IRRAsSet, &out)
}

// membersSuggestSet picks the first usable set. Networks list several, and may
// name the registry in front, as in "RIPE::AS-EXAMPLE".
func (a *API) membersSuggestSet(ctx context.Context, listed string, out *MemberSuggestions) error {
	all := strings.FieldsFunc(listed, func(r rune) bool { return unicode.IsSpace(r) || r == ',' })
	at := slices.IndexFunc(all, func(s string) bool { _, _, ok := membersAsSet(s); return ok })
	if at < 0 {
		if len(all) > 0 {
			out.Notes = append(out.Notes, MemberHint{Code: "as_set_unusable", Value: membersCut(listed, 200)})
		}
		return nil
	}
	set, source, _ := membersAsSet(all[at])
	out.Fields["asSetV4"] = set
	if len(all) > 1 {
		out.Notes = append(out.Notes, MemberHint{Code: "as_set_several", Value: strings.Join(all, ", ")})
	}
	if source == "" {
		return nil
	}
	// A source may ask several registries. The one with this registry alone
	// fits best, then the default, which the member gets without naming it.
	var id int64
	var usual bool
	err := a.DB.QueryRowContext(ctx, `SELECT s.id, coalesce(s.id = (SELECT json_extract(value, '$.defaultSourceId') FROM settings WHERE key = 'irr'), 0) AS usual FROM irr_sources s
		WHERE instr(',' || upper(replace(s.sources,' ','')) || ',', ',' || ? || ',') > 0 ORDER BY instr(s.sources, ',') > 0, usual DESC, s.id LIMIT 1`, source).Scan(&id, &usual)
	if errors.Is(err, sql.ErrNoRows) {
		out.Notes = append(out.Notes, MemberHint{Code: "irr_source_missing", Value: source})
		return nil
	}
	if err == nil && !usual {
		out.Fields["irrSourceId"] = id
	}
	return err
}
