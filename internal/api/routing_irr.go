package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/irr"
)

type routingSource struct {
	ID      int64  `json:"id"`
	Host    string `json:"host"`
	Sources string `json:"sources"`
	Notes   string `json:"notes"`
	Members int    `json:"members"` // read only
	Version int64  `json:"version"` // see fresh
}

func (s *routingSource) check() check {
	c := check{}
	if c.text("host", &s.Host, true, 253); c["host"] == "" {
		var ok bool
		if s.Host, ok = irr.CleanHost(s.Host); !ok {
			c["host"] = "host"
		}
	}
	if c.text("sources", &s.Sources, true, 255); c["sources"] == "" {
		var ok bool
		if s.Sources, ok = irr.CleanSources(s.Sources); !ok {
			c["sources"] = "registries"
		}
	}
	c.text("notes", &s.Notes, false, 65535)
	return c
}

const routingSourceColumns = `s.id, s.host, s.sources, coalesce(s.notes,''), (SELECT count(*) FROM members WHERE irr_source_id = s.id), s.version`

func routingGetSource(ctx context.Context, q routingQuerier, id int64) (s routingSource, err error) {
	err = q.QueryRowContext(ctx, `SELECT `+routingSourceColumns+` FROM irr_sources s WHERE s.id = ?`, id).Scan(&s.ID, &s.Host, &s.Sources, &s.Notes, &s.Members, &s.Version)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("IRR source")
	}
	return s, err
}

func (a *API) routingSources(r chi.Router) {
	handle(r, "GET", "/irr-sources", func(w http.ResponseWriter, r *http.Request) error {
		q := parseList(r, map[string]string{"sources": "s.sources", "host": "s.host, s.sources", "members": "5"}, "sources")
		const where = ` FROM irr_sources s WHERE s.host LIKE ?1 ESCAPE '\' OR s.sources LIKE ?1 ESCAPE '\'`
		var page struct {
			Page[routingSource]
			DefaultID int64 `json:"defaultId"` // for members without a source of their own
		}
		if set, err := irr.LoadSettings(r.Context(), a.DB); err != nil {
			return err
		} else {
			page.DefaultID = set.DefaultSourceID
		}
		if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+where, q.Search).Scan(&page.Total); err != nil {
			return err
		}
		rs, err := a.DB.QueryContext(r.Context(), `SELECT `+routingSourceColumns+where+` ORDER BY `+q.Order+`, s.id LIMIT ?2 OFFSET ?3`, q.Search, q.Limit, q.Offset)
		if page.Items, err = collect(rs, err, func(rs *sql.Rows, s *routingSource) error {
			return rs.Scan(&s.ID, &s.Host, &s.Sources, &s.Notes, &s.Members, &s.Version)
		}); err != nil {
			return err
		}
		return httpx.JSON(w, 200, page)
	})
	handle(r, "GET", "/irr-sources/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		s, err := routingGetSource(r.Context(), a.DB, id)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, s)
	})
	handle(r, "POST", "/irr-sources", func(w http.ResponseWriter, r *http.Request) error { return a.routingSaveSource(w, r, 0) })
	handle(r, "PUT", "/irr-sources/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.routingSaveSource(w, r, id)
	})
	handle(r, "DELETE", "/irr-sources/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		ctx := r.Context()
		err = a.tx(ctx, func(tx *sql.Tx) error {
			old, err := routingGetSource(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := refuseIfUsed(ctx, tx, id, `SELECT 'member', id, display_name FROM members WHERE irr_source_id = ?`,
				`SELECT 'routing_settings', 0, 'IRR' FROM settings WHERE key = 'irr' AND json_extract(value, '$.defaultSourceId') = ?`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM irr_sources WHERE id = ?`, id); err != nil {
				return err
			}
			return audit(ctx, tx, "delete", "irr_source", id, 0, old.Sources, old, nil)
		})
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	// Asks a real question, so a typing mistake shows before members depend on it.
	handle(r, "POST", "/irr-sources/test", func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Host    string `json:"host"`
			Sources string `json:"sources"`
			Object  string `json:"object"`
		}
		if err := httpx.Decode(w, r, &in); err != nil {
			return err
		}
		s := routingSource{Host: in.Host, Sources: in.Sources}
		if err := s.check().err(); err != nil {
			return err
		}
		// Everywhere else AS numbers are entered without the letters.
		if in.Object = strings.TrimSpace(in.Object); in.Object != "" && strings.Trim(in.Object, "0123456789") == "" {
			in.Object = "AS" + in.Object
		}
		if _, _, ok := irr.ParseObject(in.Object); !ok {
			return httpx.Invalid(map[string]string{"object": "as_set"})
		}
		out := map[string]any{"code": "ok", "detail": "", "entries": 0, "sample": []string{}}
		began := time.Now()
		path, err := irr.Locate()
		var got irr.Answer
		if err == nil {
			got, err = irr.Ask(r.Context(), path, irr.Query{Kind: irr.Prefix, Family: 4, Object: in.Object, Host: s.Host, Sources: s.Sources, MaxLen: 24}, 30*time.Second)
		}
		var e *irr.Error
		switch {
		case errors.As(err, &e):
			out["code"], out["detail"] = e.Code, e.Detail
		case err != nil:
			return err
		case len(got.Entries) == 0:
			out["code"] = "empty"
		default:
			out["entries"], out["sample"] = len(got.Entries), got.Entries[:min(5, len(got.Entries))]
		}
		out["millis"] = time.Since(began).Milliseconds()
		return httpx.JSON(w, 200, out)
	})
}

func (a *API) routingSaveSource(w http.ResponseWriter, r *http.Request, id int64) error {
	var in routingSource
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, ctx := in.check(), r.Context()
	var out routingSource
	first := false
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var before any
		var known check
		action, key := "create", any(nil)
		if id != 0 {
			old, err := routingGetSource(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "irr_source", id, in.Version, old.Version, old); err != nil {
				return err
			}
			before, action, key = old, "update", id
			known = old.check()
		}
		if err := c.keep(known, before, in); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO irr_sources (id, host, sources, notes) VALUES (?1,?2,?3,nullif(?4,'')) ON CONFLICT (id) DO UPDATE SET host=?2, sources=?3, notes=nullif(?4,'') RETURNING id`,
			key, in.Host, in.Sources, in.Notes).Scan(&id); err != nil {
			return err
		}
		var err error
		if out, err = routingGetSource(ctx, tx, id); err != nil {
			return err
		}
		if err := audit(ctx, tx, action, "irr_source", id, 0, out.Sources, before, out); err != nil || action != "create" {
			return err
		}
		first, err = routingFirstSource(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, struct {
		routingSource
		First bool `json:"first"` // it became the default
	}{out, first})
}

// routingFirstSource makes the only source the default. Without one, the lists
// of members that chose no source stay empty and the route servers refuse them.
func routingFirstSource(ctx context.Context, tx *sql.Tx, id int64) (bool, error) {
	old, err := routingLoadSettings(ctx, tx)
	if err != nil || old.DefaultSourceID != 0 {
		return false, err
	}
	var others bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM irr_sources WHERE id <> ?)`, id).Scan(&others); err != nil || others {
		return false, err
	}
	b, err := json.Marshal(irr.Settings{DefaultSourceID: id, RefreshHours: old.RefreshHours})
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_by) VALUES ('irr', ?1, ?2) ON CONFLICT (key) DO UPDATE SET value = ?1, updated_by = ?2, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')`, string(b), identity.From(ctx).UserID); err != nil {
		return false, err
	}
	now, err := routingLoadSettings(ctx, tx)
	if err != nil {
		return false, err
	}
	return true, audit(ctx, tx, "update", "routing_settings", 0, 0, "Routing", old, now)
}

// routingList is the state of one of a member's four lists.
type routingList struct {
	Family      int    `json:"family"`
	Kind        string `json:"kind"`
	Wanted      bool   `json:"wanted"` // the member has a filtered session for this family
	Entries     int    `json:"entries"`
	AttemptedAt string `json:"attemptedAt"`
	SucceededAt string `json:"succeededAt"`
	Code        string `json:"code"` // why the last attempt changed nothing
	Detail      string `json:"detail"`
	Stale       bool   `json:"stale"`
}

func (l routingList) attention() bool { return l.Wanted && (l.Stale || l.Code != "" || l.Entries == 0) }

const routingRSClient = `EXISTS (SELECT 1 FROM port_vlans pv JOIN ports p ON p.id = pv.port_id WHERE p.member_id = m.id AND pv.rs_client = 1 AND pv.ipv4_enabled + pv.ipv6_enabled > 0)`

const routingIRRClient = `EXISTS (SELECT 1 FROM port_vlans pv JOIN ports p ON p.id = pv.port_id WHERE p.member_id = m.id AND pv.rs_client = 1 AND pv.irr_filter = 1 AND pv.ipv4_enabled + pv.ipv6_enabled > 0)`

// routingLists returns the four lists of each member asked for.
func routingLists(ctx context.Context, q routingQuerier, member int64) (map[int64][]routingList, error) {
	type row struct {
		member int64
		routingList
	}
	rs, err := q.QueryContext(ctx, `SELECT m.id, f.family, k.kind,
			EXISTS (SELECT 1 FROM port_vlans pv JOIN ports p ON p.id = pv.port_id WHERE p.member_id = m.id AND pv.rs_client = 1 AND pv.irr_filter = 1 AND CASE f.family WHEN 4 THEN pv.ipv4_enabled ELSE pv.ipv6_enabled END = 1),
			CASE k.kind WHEN 'prefix' THEN (SELECT count(*) FROM irr_prefixes x WHERE x.member_id = m.id AND x.family = f.family) ELSE (SELECT count(*) FROM irr_asns x WHERE x.member_id = m.id AND x.family = f.family) END,
			coalesce(r.attempted_at,''), coalesce(r.succeeded_at,''), coalesce(r.error,''), coalesce(r.detail,'')
		FROM members m CROSS JOIN (SELECT 4 AS family UNION ALL SELECT 6) f CROSS JOIN (SELECT 'prefix' AS kind UNION ALL SELECT 'asn') k
		LEFT JOIN irr_runs r ON r.member_id = m.id AND r.family = f.family AND r.kind = k.kind
		WHERE CASE WHEN ?1 <> 0 THEN m.id = ?1 ELSE `+routingIRRClient+` END ORDER BY m.id, f.family, k.kind DESC`, member)
	all, err := collect(rs, err, func(rs *sql.Rows, x *row) error {
		return rs.Scan(&x.member, &x.Family, &x.Kind, &x.Wanted, &x.Entries, &x.AttemptedAt, &x.SucceededAt, &x.Code, &x.Detail)
	})
	if err != nil {
		return nil, err
	}
	out := map[int64][]routingList{}
	old := routingAgo(24 * time.Hour)
	for _, x := range all {
		x.Stale = x.Wanted && x.SucceededAt < old
		out[x.member] = append(out[x.member], x.routingList)
	}
	return out, nil
}

const routingCooldown = 15 * time.Minute

func (a *API) routingIRR(operator, viewer chi.Router) {
	handle(viewer, "GET", "/members/{id}/irr", a.routingMemberIRR)
	handle(viewer, "GET", "/members/{id}/irr/entries", a.routingEntries)
	handle(viewer, "POST", "/members/{id}/irr/refresh", a.routingRefresh)
	handle(operator, "GET", "/irr/summary", a.routingIRRSummary)
	handle(operator, "POST", "/irr/refresh", a.routingRefreshMany)
}

func (a *API) routingMemberIRR(w http.ResponseWriter, r *http.Request) error {
	m, err := a.routingMember(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	// Before the lists: a refresh that ends in between must not leave the page
	// with the old ones and the word that it is over.
	var finished, report string
	var lease sql.NullString
	ran := a.DB.QueryRowContext(ctx, `SELECT coalesce(finished_at,''), lease_until, report FROM irr_jobs WHERE member_id = ?`, m.ID).Scan(&finished, &lease, &report)
	lists, err := routingLists(ctx, a.DB, m.ID)
	if err != nil {
		return err
	}
	out := struct {
		Member   routingMemberInfo `json:"member"`
		Object4  string            `json:"object4"`
		Object6  string            `json:"object6"`
		Sources  string            `json:"sources"` // empty when no registry applies
		Lists    []routingList     `json:"lists"`
		Running  bool              `json:"running"`
		Finished string            `json:"finishedAt"`
		NextAt   string            `json:"nextAt"` // before this only an operator may refresh
		Report   irr.Report        `json:"report"`
		Commands []string          `json:"commands,omitempty"` // for operators
		Open     []routingOpenPort `json:"unfiltered"`
	}{Member: m, Lists: lists[m.ID], Finished: finished}
	if out.Open, err = routingOpenPorts(ctx, a.DB, m.ID); err != nil {
		return err
	}
	plan, err := irr.LoadPlan(ctx, a.DB, m.ID, time.Now())
	var refused *irr.Error
	if err != nil && !errors.As(err, &refused) {
		return err
	}
	if plan != nil {
		out.Object4, out.Object6 = plan.Queries["prefix4"].Object, plan.Queries["prefix6"].Object
		if plan.Source {
			out.Sources = plan.Queries["prefix4"].Sources
		}
		if routingIsOperator(r) && plan.Source {
			for _, key := range []string{"prefix4", "prefix6", "asn4", "asn6"} {
				if q := plan.Queries[key]; plan.Wanted[q.Family] {
					if args, err := q.Args(); err == nil {
						if c := "bgpq4 " + strings.Join(args, " "); !slices.Contains(out.Commands, c) {
							out.Commands = append(out.Commands, c)
						}
					}
				}
			}
		}
	}
	if ran == nil {
		if err := json.Unmarshal([]byte(report), &out.Report); err != nil {
			return fmt.Errorf("IRR report: %w", err)
		}
		out.Running = lease.String > routingAgo(0) && lease.String < routingAgo(-routingLongest)
		out.NextAt = routingNextRefresh(out.Finished, out.Report)
	} else if !errors.Is(ran, sql.ErrNoRows) {
		return ran
	}
	if !routingIsOperator(r) {
		// The tool's own words can name files and hosts of the exchange.
		for i := range out.Lists {
			out.Lists[i].Detail = ""
		}
		for i := range out.Report.Items {
			out.Report.Items[i].Detail = ""
		}
	}
	return httpx.JSON(w, 200, out)
}

// routingLongest is more than any refresh takes. A claim that ends later stems
// from a clock that ran ahead.
const routingLongest = 2 * time.Hour

// routingNextRefresh is empty once the pause after a run is over. There is none
// after a run that asked nobody, because something is missing at the exchange.
func routingNextRefresh(finished string, last irr.Report) string {
	if slices.ContainsFunc(last.Items, func(i irr.Item) bool {
		return i.Code == "tool_missing" || i.Code == "no_source" || i.Code == "bad_source"
	}) {
		return ""
	}
	t, err := time.Parse(time.RFC3339, finished)
	if err != nil || time.Since(t) >= routingCooldown || time.Since(t) < 0 {
		return ""
	}
	return t.Add(routingCooldown).Format(routingStamp)
}

func (a *API) routingEntries(w http.ResponseWriter, r *http.Request) error {
	m, err := a.routingMember(r)
	if err != nil {
		return err
	}
	v := r.URL.Query()
	kind, family := v.Get("kind"), routingNumber(r, "family")
	query := map[string]string{"prefix": `SELECT prefix, first_seen FROM irr_prefixes`, "asn": `SELECT asn, first_seen FROM irr_asns`}[kind]
	if query == "" || family != 4 && family != 6 {
		return httpx.NotFound("List")
	}
	type entry struct {
		Value     string `json:"value"`
		FirstSeen string `json:"firstSeen"`
	}
	rs, err := a.DB.QueryContext(r.Context(), query+` WHERE member_id = ? AND family = ?`, m.ID, family)
	all, err := collect(rs, err, func(rs *sql.Rows, e *entry) error { return rs.Scan(&e.Value, &e.FirstSeen) })
	if err != nil {
		return err
	}
	// Text order would put 9.0.0.0 after 10.0.0.0, so sort by value here.
	needle, seen, values := strings.ToLower(strings.TrimSpace(v.Get("q"))), map[string]string{}, []string{}
	if kind == "asn" {
		needle = strings.TrimPrefix(needle, "as")
	}
	for _, e := range all {
		if strings.Contains(e.Value, needle) {
			seen[e.Value] = e.FirstSeen
			values = append(values, e.Value)
		}
	}
	irr.Sort(values, kind)
	if v.Get("format") == "text" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="irr-%s-ipv%d-member-%d.txt"`, kind, family, m.ID))
		_, err := fmt.Fprintln(w, strings.Join(values, "\n"))
		return err
	}
	q := parseList(r, map[string]string{"value": ""}, "value")
	page := Page[entry]{Items: []entry{}, Total: len(values)}
	for _, x := range values[min(q.Offset, len(values)):min(q.Offset+q.Limit, len(values))] {
		page.Items = append(page.Items, entry{x, seen[x]})
	}
	return httpx.JSON(w, 200, page)
}

// routingRefresh starts a run in the background. The page follows it through
// GET /members/{id}/irr.
func (a *API) routingRefresh(w http.ResponseWriter, r *http.Request) error {
	m, err := a.routingMember(r)
	if err != nil {
		return err
	}
	var in struct {
		AcceptShrink bool `json:"acceptShrink"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if !routingIsOperator(r) {
		if in.AcceptShrink {
			return routingFail(403, "forbidden", "Only an operator can accept a list that lost most of its entries")
		}
		var finished string
		report := "{}"
		err := a.DB.QueryRowContext(ctx, `SELECT coalesce(finished_at,''), report FROM irr_jobs WHERE member_id = ?`, m.ID).Scan(&finished, &report)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var last irr.Report
		if err := json.Unmarshal([]byte(report), &last); err != nil {
			return fmt.Errorf("IRR report: %w", err)
		}
		if next := routingNextRefresh(finished, last); next != "" {
			return &httpx.Error{Status: 429, Code: "irr_wait", Message: "The lists were refreshed a short while ago", Details: map[string]string{"until": next}}
		}
	}
	lists, err := routingLists(ctx, a.DB, m.ID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(lists[m.ID], func(l routingList) bool { return l.Wanted }) {
		return routingFail(409, "irr_not_used", "This member has no route-server session with IRR filtering")
	}
	// Say at once what would make the run fail, instead of "started".
	var refused *irr.Error
	if plan, err := irr.LoadPlan(ctx, a.DB, m.ID, time.Now()); err != nil && !errors.As(err, &refused) {
		return err
	} else if err == nil && !plan.Source {
		return routingFail(409, "irr_no_source", "There is no IRR source for this member")
	}
	if _, err := irr.Locate(); err != nil {
		return routingFail(409, "irr_no_tool", "bgpq4 is missing on the server")
	}
	job, err := (&irr.Updater{DB: a.DB}).Start(ctx, m.ID, in.AcceptShrink)
	if errors.Is(err, irr.ErrBusy) {
		return routingFail(409, "irr_busy", "A refresh is already running")
	}
	if err != nil {
		return err
	}
	if in.AcceptShrink {
		err := a.tx(ctx, func(tx *sql.Tx) error {
			return audit(ctx, tx, "accept_shrink", "irr", m.ID, m.ID, m.Name, nil, nil)
		})
		if err != nil {
			job.Cancel(ctx)
			return err
		}
	}
	// The run outlives the request: closing the page must not stop it.
	go job.Run(context.WithoutCancel(ctx))
	return httpx.JSON(w, 202, map[string]bool{"running": true})
}

type routingIRRRow struct {
	routingMemberInfo
	Running bool          `json:"running"`
	Lists   []routingList `json:"lists"`
	// Ports whose routes the route servers take unchecked.
	Unfiltered []routingOpenPort `json:"unfiltered"`
}

type routingOpenPort struct {
	member int64
	ID     int64  `json:"id"`
	VLAN   string `json:"vlan"`
}

// routingOpenPorts finds those of one member, or of all.
func routingOpenPorts(ctx context.Context, q routingQuerier, member int64) ([]routingOpenPort, error) {
	rs, err := q.QueryContext(ctx, `SELECT p.member_id, p.id, v.name FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN vlans v ON v.id = pv.vlan_id
		WHERE pv.rs_client = 1 AND pv.irr_filter = 0 AND pv.ipv4_enabled + pv.ipv6_enabled > 0 AND (?1 = 0 OR p.member_id = ?1) ORDER BY v.name, p.id`, member)
	return collect(rs, err, func(rs *sql.Rows, x *routingOpenPort) error { return rs.Scan(&x.member, &x.ID, &x.VLAN) })
}

func (a *API) routingIRRSummary(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	q := parseList(r, map[string]string{"name": "m.display_name", "asn": "m.asn"}, "name")
	lists, err := routingLists(ctx, a.DB, 0)
	if err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT m.id, m.display_name, m.asn, coalesce(j.lease_until > ?2 AND j.lease_until < ?3, 0) FROM members m LEFT JOIN irr_jobs j ON j.member_id = m.id
		WHERE `+routingRSClient+` AND (m.display_name LIKE ?1 ESCAPE '\' OR 'AS' || m.asn LIKE ?1 ESCAPE '\') ORDER BY `+q.Order+`, m.id`, q.Search, routingAgo(0), routingAgo(-routingLongest))
	all, err := collect(rs, err, func(rs *sql.Rows, x *routingIRRRow) error { return rs.Scan(&x.ID, &x.Name, &x.ASN, &x.Running) })
	if err != nil {
		return err
	}
	found, err := routingOpenPorts(ctx, a.DB, 0)
	if err != nil {
		return err
	}
	open := map[int64][]routingOpenPort{}
	for _, x := range found {
		open[x.member] = append(open[x.member], x)
	}
	needs := []int64{}
	shown := []routingIRRRow{}
	show := r.URL.Query().Get("show")
	unfiltered := 0
	for _, x := range all {
		if x.Lists = lists[x.ID]; x.Lists == nil {
			x.Lists = []routingList{}
		}
		if x.Unfiltered = open[x.ID]; x.Unfiltered == nil {
			x.Unfiltered = []routingOpenPort{}
		}
		bad := slices.ContainsFunc(x.Lists, routingList.attention)
		if bad {
			needs = append(needs, x.ID)
		}
		if len(x.Unfiltered) > 0 {
			unfiltered++
		}
		if show == "" || show == "attention" && bad || show == "unfiltered" && len(x.Unfiltered) > 0 {
			shown = append(shown, x)
		}
	}
	var sourced bool
	if err := a.DB.QueryRowContext(ctx, `SELECT `+setupIRR+` OR NOT EXISTS (SELECT 1 FROM members m WHERE `+routingIRRClient+`)`).Scan(&sourced); err != nil {
		return err
	}
	tool := map[string]string{}
	if path, err := irr.Locate(); err != nil {
		tool["error"] = err.Error()
		if e := (*irr.Error)(nil); errors.As(err, &e) { // the page says the rest
			tool["error"] = e.Detail
		}
	} else {
		tool["path"] = path
	}
	return httpx.JSON(w, 200, map[string]any{"items": shown[min(q.Offset, len(shown)):min(q.Offset+q.Limit, len(shown))], "total": len(shown), "attention": needs, "unfiltered": unfiltered, "sourced": sourced, "tool": tool})
}

// routingRefreshMany works through the chosen members one after another.
func (a *API) routingRefreshMany(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		MemberIDs []int64 `json:"memberIds"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if len(in.MemberIDs) == 0 || len(in.MemberIDs) > 5000 {
		return httpx.Invalid(map[string]string{"memberIds": "range"})
	}
	ctx := r.Context()
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		return audit(ctx, tx, "refresh", "irr", 0, 0, fmt.Sprintf("%d members", len(in.MemberIDs)), nil, nil)
	}); err != nil {
		return err
	}
	by := identity.From(ctx).Username
	go func() {
		ctx := context.WithoutCancel(ctx)
		u := &irr.Updater{DB: a.DB}
		done, failed := 0, 0
		for _, id := range in.MemberIDs {
			job, err := u.Start(ctx, id, false)
			if err != nil {
				continue // busy, or deleted meanwhile
			}
			if done++; job.Run(ctx).Failed() {
				failed++
			}
		}
		slog.Info("IRR data refreshed", "by", by, "members", done, "failed", failed)
	}()
	return httpx.JSON(w, 202, map[string]int{"members": len(in.MemberIDs)})
}
