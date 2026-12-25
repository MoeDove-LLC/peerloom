package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/jobs"
	"peerloom/internal/settings"
)

// AuditEntry is one recorded change. Changes maps a field to its value before
// and after.
type AuditEntry struct {
	ID         int64             `json:"id"`
	At         string            `json:"at"`
	Actor      string            `json:"actor"`
	ActorName  string            `json:"actorName"`
	OnBehalfOf string            `json:"onBehalfOf"`
	Action     string            `json:"action"`
	Entity     string            `json:"entity"`
	EntityID   int64             `json:"entityId"`
	MemberID   int64             `json:"memberId"`
	Member     string            `json:"member"`
	Summary    string            `json:"summary"`
	Changes    map[string][2]any `json:"changes"`
}

// Writers must not log credentials. This is the second lock on that door, in
// case one does.
var auditSensitive = regexp.MustCompile(`(?i)(password|passwd|secret|token|digest|md5|community|private.?key|api.?key|_enc$|Enc$)`)

func (e *AuditEntry) redact() {
	for field, pair := range e.Changes {
		if !auditSensitive.MatchString(field) {
			continue
		}
		for i, v := range pair {
			s, isText := v.(string)
			if v == nil || isText && (s == "" || slices.Contains([]string{"set", "not set", "changed"}, s)) {
				continue
			}
			if _, isBool := v.(bool); !isBool {
				pair[i] = "•••"
			}
		}
		e.Changes[field] = pair
	}
}

func (a *API) platformAudit(w http.ResponseWriter, r *http.Request) error {
	v, c := r.URL.Query(), check{}
	where, args := `WHERE 1`, []any{}
	add := func(sql string, value any) {
		args = append(args, value)
		where += " AND " + strings.ReplaceAll(sql, "?", "?"+strconv.Itoa(len(args)))
	}
	for param, column := range map[string]string{"entity": "l.entity", "action": "l.action"} {
		if s := v.Get(param); s != "" {
			add(column+` = ?`, s)
		}
	}
	for param, column := range map[string]string{"entityId": "l.entity_id", "member": "l.member_id"} {
		if s := v.Get(param); s != "" {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				c[param] = "type"
			}
			add(column+` = ?`, n)
		}
	}
	if s := v.Get("actor"); s != "" {
		add(`(coalesce(actor.username, l.actor_username) = ? COLLATE NOCASE OR coalesce(behalf.username, l.behalf_username) = ? COLLATE NOCASE)`, s)
	}
	// A day means that day in UTC, and the last one is included. The interface
	// sends times instead: the days of its reader begin at another hour. The
	// first moment is included then and the last is not. The stored text sorts
	// like time.
	for param, cond := range map[string]string{"from": `l.at >= ?`, "to": `l.at < ?`} {
		s := v.Get(param)
		if s == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, s)
		if err != nil {
			if at, err = time.Parse(time.DateOnly, s); err != nil {
				c[param] = "date"
				continue
			}
			if param == "to" {
				at = at.AddDate(0, 0, 1)
			}
		}
		add(cond, platformStamp(at))
	}
	if err := c.err(); err != nil {
		return err
	}
	q := parseList(r, map[string]string{"at": "l.at", "newest": "l.at DESC, l.id DESC"}, "newest")
	if strings.TrimSpace(v.Get("q")) != "" {
		add(`(l.summary LIKE ? ESCAPE '\' OR l.changes LIKE ? ESCAPE '\')`, q.Search)
	}
	const from = ` FROM audit_log l LEFT JOIN users actor ON actor.id = l.actor_id LEFT JOIN users behalf ON behalf.id = l.on_behalf_of LEFT JOIN members m ON m.id = l.member_id `
	page := Page[AuditEntry]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+from+where, args...).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT l.id, l.at, coalesce(actor.username, l.actor_username, ''), coalesce(actor.name, l.actor_name, ''), coalesce(behalf.username, l.behalf_username, ''), l.action, l.entity, coalesce(l.entity_id,0), coalesce(l.member_id,0), coalesce(m.display_name,''), l.summary, l.changes`+
		from+where+` ORDER BY `+q.Order+`, l.id LIMIT `+strconv.Itoa(q.Limit)+` OFFSET `+strconv.Itoa(q.Offset), args...)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, e *AuditEntry) error {
		var changes string
		if err := rs.Scan(&e.ID, &e.At, &e.Actor, &e.ActorName, &e.OnBehalfOf, &e.Action, &e.Entity, &e.EntityID, &e.MemberID, &e.Member, &e.Summary, &changes); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(changes), &e.Changes); err != nil {
			// Imported entries may have another shape. Showing the rest beats failing.
			e.Changes = nil
		}
		if e.Changes == nil {
			e.Changes = map[string][2]any{}
		}
		e.redact()
		return nil
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

// platformAuditFilters returns the values that occur, for the filter menus.
func (a *API) platformAuditFilters(w http.ResponseWriter, r *http.Request) error {
	out := map[string][]string{}
	for name, query := range map[string]string{
		"entities": `SELECT DISTINCT entity FROM audit_log ORDER BY entity`,
		"actions":  `SELECT DISTINCT action FROM audit_log ORDER BY action`,
		"actors":   `SELECT u.username FROM users u WHERE EXISTS (SELECT 1 FROM audit_log WHERE actor_id = u.id) UNION SELECT actor_username FROM audit_log WHERE actor_username IS NOT NULL ORDER BY 1`,
	} {
		rs, err := a.DB.QueryContext(r.Context(), query)
		if out[name], err = collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) }); err != nil {
			return err
		}
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) platformSettings(w http.ResponseWriter, r *http.Request) error {
	all, err := settings.All(r.Context(), a.DB)
	if err != nil {
		return err
	}
	// What fields of the exchange stand for as long as they are empty.
	who, err := settings.ReadExchange(r.Context(), a.DB)
	if err != nil {
		return err
	}
	// The form leads to the record that the lists of members take their name from.
	var own struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT id, display_name FROM members WHERE kind = 'internal' ORDER BY id LIMIT 1`).Scan(&own.ID, &own.Name); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"sections": all, "member": own, "fallbacks": map[string]string{
		"exchange.siteName": who.SiteName, "exchange.legalName": who.LegalName, "exchange.orgName": who.OrgName, "exchange.website": who.Website,
		"traffic.mrtgWorkDir": mrtgWorkDir,
	}, "peeringdbReturn": a.BaseURL + pdbReturn}) // to register there
}

func (a *API) platformSaveSettings(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Changes  map[string]json.RawMessage `json:"changes"`
		Versions map[string]int64           `json:"versions"` // of every section with a change
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if len(in.Changes) == 0 {
		return &httpx.Error{Status: 400, Code: "nothing_to_save", Message: "No setting was changed"}
	}
	sections := []string{}
	for key := range in.Changes {
		if s, _, _ := strings.Cut(key, "."); !slices.Contains(sections, s) {
			sections = append(sections, s)
		}
	}
	slices.Sort(sections)
	ctx := r.Context()
	err := a.tx(ctx, func(tx *sql.Tx) error {
		for _, section := range sections {
			var now any
			if v, err := settingVersion(ctx, tx, section); err != nil {
				return err
			} else if v != in.Versions[section] {
				all, err := settings.All(ctx, tx)
				if err != nil {
					return err
				}
				now = map[string]any{"sections": all}
			}
			if err := freshSetting(ctx, tx, in.Versions[section], now, section); err != nil {
				return err
			}
		}
		before, after, err := settings.Save(ctx, tx, a.Box, identity.From(ctx).UserID, in.Changes)
		if err != nil {
			return err
		}
		if err := a.twoStepRule(ctx, tx, in.Changes); err != nil {
			return err
		}
		if err := a.pdbRule(ctx, tx, in.Changes); err != nil {
			return err
		}
		if err := a.registryNamesRule(ctx, tx, in.Changes); err != nil {
			return err
		}
		keys := []string{}
		for k := range in.Changes {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return audit(ctx, tx, "update", "settings", 0, 0, strings.Join(keys, ", "), before, after)
	})
	if err != nil {
		return err
	}
	return a.platformSettings(w, r)
}

// twoStepRule lets only somebody who uses two-step sign-in demand it of all
// operators. That proves codes can be checked on this server, so there is
// always one operator left who can sign in.
func (a *API) twoStepRule(ctx context.Context, tx *sql.Tx, changes map[string]json.RawMessage) error {
	const key = "security.twoStepOperator"
	if string(changes[key]) != "true" {
		return nil
	}
	me := identity.From(ctx)
	var on bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM totp WHERE user_id = ? AND enabled = 1)`, cmp.Or(me.ActorID, me.UserID)).Scan(&on); err != nil {
		return err
	}
	if !on {
		return httpx.Invalid(map[string]string{key: "own_second_factor"})
	}
	return nil
}

func (a *API) platformJobs(w http.ResponseWriter, r *http.Request) error {
	list, err := jobs.List(r.Context(), a.DB, platformNow())
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"items": list})
}

func (a *API) platformJobRuns(w http.ResponseWriter, r *http.Request) error {
	list, err := jobs.History(r.Context(), a.DB, chi.URLParam(r, "name"), 50)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"items": list})
}

func (a *API) platformJobRequest(w http.ResponseWriter, r *http.Request) error {
	ctx, name := r.Context(), chi.URLParam(r, "name")
	err := a.tx(ctx, func(tx *sql.Tx) error {
		if err := jobs.Request(ctx, tx, name, identity.From(ctx).UserID, platformNow()); err != nil {
			return err
		}
		return audit(ctx, tx, "run", "job", 0, 0, name, nil, nil)
	})
	switch {
	case errors.Is(err, jobs.ErrUnknown):
		return httpx.NotFound("Job")
	case errors.Is(err, jobs.ErrRunning):
		return &httpx.Error{Status: 409, Code: "job_running", Message: "The job is already running"}
	case err != nil:
		return err
	}
	w.WriteHeader(http.StatusAccepted)
	return nil
}
