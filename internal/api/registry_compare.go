package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/registry"
	"peerloom/internal/settings"
)

// ComparisonSource is another exchange, by the member export it publishes.
type ComparisonSource struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	IXPID   *int64 `json:"ixpId"` // the number of the exchange in the file; 0 is one
	ReadAt  string `json:"readAt"`
	Error   string `json:"error"` // of the last attempt to read the file
	Version int64  `json:"version"`
}

// logged is the record without what became of its file.
func (s ComparisonSource) logged() any {
	return struct {
		Name    string `json:"name"`
		URL     string `json:"url"`
		IXPID   *int64 `json:"ixpId"`
		Version int64  `json:"version"`
	}{s.Name, s.URL, s.IXPID, s.Version}
}

func (s *ComparisonSource) check() check {
	c := check{}
	c.line("name", &s.Name, true, 100)
	registryLink(c, &s.URL)
	if s.IXPID == nil {
		c["ixpId"] = "required"
	} else if *s.IXPID < 0 {
		c["ixpId"] = "range"
	}
	return c
}

func registryLink(c check, v *string) {
	if c.line("url", v, true, 500); c["url"] != "" {
		return
	}
	if u, err := url.Parse(*v); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil {
		c["url"] = "url"
	}
}

const comparisonColumns = `s.id, s.name, s.url, s.ixp_id, coalesce(f.read_at,''), coalesce(f.error,''), s.version`
const comparisonFrom = ` FROM comparison_sources s LEFT JOIN comparison_files f ON f.url = s.url `

func (s *ComparisonSource) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&s.ID, &s.Name, &s.URL, &s.IXPID, &s.ReadAt, &s.Error, &s.Version)
}

func registrySource(ctx context.Context, q rowQuerier, id int64) (s ComparisonSource, err error) {
	err = s.scan(q.QueryRowContext(ctx, `SELECT `+comparisonColumns+comparisonFrom+`WHERE s.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Exchange")
	}
	return s, err
}

func (a *API) registryComparison(r chi.Router) {
	handle(r, "GET", "/comparison-sources", func(w http.ResponseWriter, r *http.Request) error {
		rs, err := a.DB.QueryContext(r.Context(), `SELECT `+comparisonColumns+comparisonFrom+`ORDER BY s.name COLLATE network_natural, s.id`)
		var page struct {
			Page[ComparisonSource]
			Ours []registryChoice `json:"ours"` // this exchange, and its infrastructures when it has several
		}
		if page.Items, err = collect(rs, err, func(rs *sql.Rows, s *ComparisonSource) error { return s.scan(rs) }); err != nil {
			return err
		}
		page.Total = len(page.Items)
		who, err := settings.ReadExchange(r.Context(), a.DB)
		if err != nil {
			return err
		}
		page.Ours = []registryChoice{{"here", who.SiteName}}
		rs, err = a.DB.QueryContext(r.Context(), `SELECT 'here-' || id, name FROM infrastructures WHERE (SELECT count(*) FROM infrastructures) > 1 ORDER BY is_primary DESC, name COLLATE network_natural, id`)
		parts, err := collect(rs, err, func(rs *sql.Rows, x *registryChoice) error { return rs.Scan(&x.Ref, &x.Name) })
		if err != nil {
			return err
		}
		page.Ours = append(page.Ours, parts...)
		return httpx.JSON(w, 200, page)
	})
	handle(r, "POST", "/comparison-sources", func(w http.ResponseWriter, r *http.Request) error { return a.registrySaveSource(w, r, 0) })
	handle(r, "PUT", "/comparison-sources/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.registrySaveSource(w, r, id)
	})
	handle(r, "DELETE", "/comparison-sources/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		ctx := r.Context()
		if err := a.tx(ctx, func(tx *sql.Tx) error {
			old, err := registrySource(ctx, tx, id)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM comparison_sources WHERE id = ?`, id); err != nil {
				return err
			}
			if err := registryForgetFiles(ctx, tx); err != nil {
				return err
			}
			return audit(ctx, tx, "delete", "comparison_source", id, 0, old.Name, old.logged(), nil)
		}); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	handle(r, "POST", "/comparison-sources/test", a.registryTestSource)
	handle(r, "POST", "/comparison", a.registryCompareExchanges)
	handle(r, "GET", "/comparison.csv", a.registryComparisonCSV)
}

type registryChoice struct {
	Ref  string `json:"ref"`
	Name string `json:"name"`
}

func registryForgetFiles(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM comparison_files WHERE url NOT IN (SELECT url FROM comparison_sources)`)
	return err
}

func (a *API) registrySaveSource(w http.ResponseWriter, r *http.Request, id int64) error {
	var in ComparisonSource
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, ctx := in.check(), r.Context()
	var out ComparisonSource
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		var before any
		action, key := "create", any(nil)
		if id != 0 {
			old, err := registrySource(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "comparison_source", id, in.Version, old.Version, old); err != nil {
				return err
			}
			before, action, key = old.logged(), "update", id
		}
		if err := c.err(); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO comparison_sources (id, name, url, ixp_id) VALUES (?1,?2,?3,?4) ON CONFLICT (id) DO UPDATE SET name=?2, url=?3, ixp_id=?4 RETURNING id`, key, in.Name, in.URL, in.IXPID).Scan(&id); err != nil {
			return taken(err, "comparison_sources.name", "name")
		}
		if err := registryForgetFiles(ctx, tx); err != nil {
			return err
		}
		var err error
		if out, err = registrySource(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "comparison_source", id, 0, out.Name, before, out.logged())
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// registryTestSource reads a file for the form, which then offers the exchanges
// that are in it. Nothing is stored.
func (a *API) registryTestSource(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		URL string `json:"url"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	if registryLink(c, &in.URL); len(c) > 0 {
		return c.err()
	}
	type found struct {
		registry.Exchange
		Networks int `json:"networks"`
	}
	out := struct {
		Code      string  `json:"code"`
		Detail    string  `json:"detail"`
		Exchanges []found `json:"exchanges"`
	}{Exchanges: []found{}}
	export, err := a.registry().FetchExport(r.Context(), in.URL)
	if t := (*registry.Trouble)(nil); errors.As(err, &t) {
		out.Code, out.Detail = t.Code, t.Detail
	} else if err != nil {
		return err
	} else {
		for _, x := range export.Exchanges {
			n := 0
			for _, p := range export.Networks {
				if _, there := p.Speeds[strconv.FormatInt(x.ID, 10)]; there {
					n++
				}
			}
			out.Exchanges = append(out.Exchanges, found{x, n})
		}
	}
	return httpx.JSON(w, 200, out)
}

// ComparisonSide is one of the two exchanges that are compared.
type ComparisonSide struct {
	Ref    string `json:"ref"` // "here", "here-3" for one infrastructure, or the number of a source
	Name   string `json:"name"`
	Source int64  `json:"source"` // 0 for this exchange
	ReadAt string `json:"readAt"` // when the file was read
	// Error says why the file could not be read the last time. What was read
	// before that is still compared. no_exchange: the file does not have it.
	Error     string              `json:"error"`
	Detail    string              `json:"detail"`
	Exchanges []registry.Exchange `json:"exchanges"` // in the file, when the number is wrong
	peers     map[int64]comparisonPeer
}

type comparisonPeer struct {
	registry.Peer
	speed, member int64
}

// ComparisonRow is a network at one or both of them. A speed is null where the
// network is not.
type ComparisonRow struct {
	ASN      int64  `json:"id"`
	Name     string `json:"name"`
	SpeedA   *int64 `json:"speedA"`
	SpeedB   *int64 `json:"speedB"`
	MemberID int64  `json:"memberId"` // when it has a record here
	contact  registry.Peer
}

// comparisonAge is how old a file may be when the comparison is opened.
const comparisonAge = time.Hour

func (a *API) registryCompareExchanges(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		A     string `json:"a"`
		B     string `json:"b"`
		Fresh bool   `json:"fresh"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.registryReadFiles(ctx, in.Fresh, in.A, in.B); err != nil {
		return err
	}
	first, second, rows, err := a.registryLoadComparison(ctx, in.A, in.B)
	if err != nil {
		return err
	}
	lookups, err := membersPeeringDBAddress(ctx, a.DB)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"a": first, "b": second, "rows": rows, "peeringdb": lookups != ""})
}

// registryReadFiles fetches the files of the chosen exchanges, when they are old
// or somebody wants them now. A failure is noted and loses nothing.
func (a *API) registryReadFiles(ctx context.Context, now bool, refs ...string) error {
	old := []string{}
	for _, ref := range refs {
		id, err := strconv.ParseInt(ref, 10, 64)
		if err != nil {
			continue // this exchange
		}
		var address, tried string
		err = a.DB.QueryRowContext(ctx, `SELECT s.url, coalesce(f.tried_at,'')`+comparisonFrom+`WHERE s.id = ?`, id).Scan(&address, &tried)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return err
		}
		if (now || tried < platformStamp(platformNow().Add(-comparisonAge))) && !slices.Contains(old, address) {
			old = append(old, address)
		}
	}
	failed := make([]error, len(old))
	var wg sync.WaitGroup
	for i, address := range old {
		wg.Go(func() {
			export, err := a.registry().FetchExport(ctx, address)
			var content, readAt any
			at, code, detail := platformStamp(platformNow()), "", ""
			if t := (*registry.Trouble)(nil); errors.As(err, &t) {
				code, detail = t.Code, t.Detail
			} else if err != nil {
				failed[i] = err
				return
			} else if raw, err := json.Marshal(export); err != nil {
				failed[i] = err
				return
			} else {
				content, readAt = string(raw), at
			}
			_, failed[i] = a.DB.ExecContext(ctx, `INSERT INTO comparison_files (url, tried_at, error, detail, read_at, content) SELECT ?1,?2,?3,?4,?5,?6 WHERE ?1 IN (SELECT url FROM comparison_sources)
				ON CONFLICT (url) DO UPDATE SET tried_at = ?2, error = ?3, detail = ?4, read_at = coalesce(?5, read_at), content = coalesce(?6, content)`, address, at, code, detail, readAt, content)
		})
	}
	wg.Wait()
	return errors.Join(failed...)
}

func (a *API) registryLoadComparison(ctx context.Context, first, second string) (x, y ComparisonSide, rows []ComparisonRow, err error) {
	c := check{}
	for field, ref := range map[string]string{"a": first, "b": second} {
		if ref == "" {
			c[field] = "required"
		}
	}
	if first == second && first != "" {
		c["b"] = "same"
	}
	if err = c.err(); err != nil {
		return
	}
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return
	}
	defer tx.Rollback()
	if x, err = registrySideOf(ctx, tx, "a", first); err != nil {
		return
	}
	if y, err = registrySideOf(ctx, tx, "b", second); err != nil {
		return
	}
	rows = []ComparisonRow{}
	for _, s := range []ComparisonSide{x, y} {
		if s.Source != 0 && len(s.peers) == 0 {
			return // nobody knows who is there, so nobody is "only here"
		}
	}
	members := map[int64]int64{} // of an AS number that several share, the first
	rs, err := tx.QueryContext(ctx, `SELECT asn, id FROM members WHERE asn IS NOT NULL ORDER BY id DESC`)
	if err != nil {
		return
	}
	defer rs.Close()
	for rs.Next() {
		var asn, id int64
		if err = rs.Scan(&asn, &id); err != nil {
			return
		}
		members[asn] = id
	}
	if err = rs.Err(); err != nil {
		return
	}
	for asn, p := range x.peers {
		row := ComparisonRow{ASN: asn, Name: p.Name, SpeedA: &p.speed, MemberID: members[asn], contact: p.Peer}
		if q, both := y.peers[asn]; both {
			row.SpeedB, row.Name = &q.speed, cmp.Or(row.Name, q.Name)
		}
		rows = append(rows, row)
	}
	for asn, q := range y.peers {
		if _, both := x.peers[asn]; !both {
			rows = append(rows, ComparisonRow{ASN: asn, Name: q.Name, SpeedB: &q.speed, MemberID: members[asn], contact: q.Peer})
		}
	}
	slices.SortFunc(rows, func(a, b ComparisonRow) int { return cmp.Compare(a.ASN, b.ASN) })
	return
}

func registrySideOf(ctx context.Context, tx *sql.Tx, field, ref string) (s ComparisonSide, err error) {
	s = ComparisonSide{Ref: ref, Exchanges: []registry.Exchange{}, peers: map[int64]comparisonPeer{}}
	missing := httpx.Invalid(map[string]string{field: "missing"})
	if ref == "here" || strings.HasPrefix(ref, "here-") {
		return s, registryOurs(ctx, tx, &s, missing)
	}
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil {
		return s, missing
	}
	var number int64
	var content string
	err = tx.QueryRowContext(ctx, `SELECT s.id, s.name, s.ixp_id, coalesce(f.read_at,''), coalesce(f.error,''), coalesce(f.detail,''), coalesce(f.content,'{}')`+comparisonFrom+`WHERE s.id = ?`, id).
		Scan(&s.Source, &s.Name, &number, &s.ReadAt, &s.Error, &s.Detail, &content)
	if errors.Is(err, sql.ErrNoRows) {
		return s, missing
	} else if err != nil {
		return s, err
	}
	var export registry.Export
	if err := json.Unmarshal([]byte(content), &export); err != nil {
		return s, fmt.Errorf("stored export of %s: %w", s.Name, err)
	}
	for _, p := range export.Networks {
		if speed, there := p.Speeds[strconv.FormatInt(number, 10)]; there {
			s.peers[p.ASN] = comparisonPeer{Peer: p, speed: speed}
		}
	}
	if len(s.peers) == 0 && s.ReadAt != "" && s.Error == "" {
		s.Error, s.Exchanges = "no_exchange", export.Exchanges
	}
	return s, nil
}

// registryOurs takes this exchange from its records and not from its export,
// which may leave members out.
func registryOurs(ctx context.Context, tx *sql.Tx, s *ComparisonSide, missing error) error {
	infra := int64(0)
	if id, one := strings.CutPrefix(s.Ref, "here-"); one {
		infra, _ = strconv.ParseInt(id, 10, 64)
		err := tx.QueryRowContext(ctx, `SELECT name FROM infrastructures WHERE id = ?`, infra).Scan(&s.Name)
		if errors.Is(err, sql.ErrNoRows) {
			return missing
		} else if err != nil {
			return err
		}
	} else if who, err := settings.ReadExchange(ctx, tx); err != nil {
		return err
	} else {
		s.Name = who.SiteName
	}
	rs, err := tx.QueryContext(ctx, `SELECT m.id, m.asn, m.name, coalesce(m.website,''), coalesce(m.peering_email,''), coalesce(m.noc_phone,''), m.peering_policy, sum(coalesce(l.rate_limit_mbps, l.speed_mbps, sp.speed_mbps, 0))
		FROM members m JOIN ports p ON p.member_id = m.id JOIN port_links l ON l.port_id = p.id JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id
		WHERE m.asn IS NOT NULL AND m.kind <> 'associate' AND `+membersState("m")+` IN ('current','leaving') AND l.state = 'connected' AND sp.role IN ('peering','reseller') AND (?1 = 0 OR s.infrastructure_id = ?1) GROUP BY m.id ORDER BY m.id`, infra)
	all, err := collect(rs, err, func(rs *sql.Rows, p *comparisonPeer) error {
		return rs.Scan(&p.member, &p.ASN, &p.Name, &p.Website, &p.Email, &p.Phone, &p.Policy, &p.speed)
	})
	for _, p := range all {
		if q, twice := s.peers[p.ASN]; twice {
			q.speed += p.speed
			p = q
		}
		s.peers[p.ASN] = p
	}
	return err
}

// registryComparisonCSV hands over one of the groups, from what is stored. It
// has the contacts that the file names, for whoever writes to those networks.
func (a *API) registryComparisonCSV(w http.ResponseWriter, r *http.Request) error {
	v := r.URL.Query()
	x, y, rows, err := a.registryLoadComparison(r.Context(), v.Get("a"), v.Get("b"))
	if err != nil {
		return err
	}
	speed := func(n *int64) string {
		if n == nil {
			return ""
		}
		return strconv.FormatInt(*n, 10)
	}
	out := [][]string{{"asn", "name", "Mbit/s " + x.Name, "Mbit/s " + y.Name, "website", "contact_email", "contact_phone", "peering_policy"}}
	for _, row := range rows {
		group := "both"
		if row.SpeedB == nil {
			group = "a"
		} else if row.SpeedA == nil {
			group = "b"
		}
		if g := v.Get("group"); g == "" || g == group {
			c := row.contact
			out = append(out, []string{strconv.FormatInt(row.ASN, 10), row.Name, speed(row.SpeedA), speed(row.SpeedB), c.Website, c.Email, c.Phone, c.Policy})
		}
	}
	return membersSendCSV(w, "comparison.csv", out)
}
