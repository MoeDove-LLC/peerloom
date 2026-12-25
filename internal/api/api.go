// Package api serves the JSON endpoints behind the web interface. Each file
// holds one resource; facilities.go is the pattern to follow.
package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/country"
	"peerloom/internal/crypt"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/traffic"
)

type API struct {
	DB       *sql.DB
	Box      *crypt.Box
	ID       *identity.HTTP
	Mail     MailSender
	BaseURL  string // public address of this installation, for links in mail and on letters
	FilesDir string // uploads live below it
	Traffic  *traffic.Store
	// PeeringDB is how sign-in reaches auth.peeringdb.com. Empty means over the
	// network; tests put a server of their own here.
	PeeringDB http.RoundTripper
	// Registry is the same for the RIPE database and the lists of others.
	Registry http.RoundTripper
	// Atlas is the same for RIPE Atlas.
	Atlas http.RoundTripper
	// Cloudflare is the same for the PTR records that are kept there.
	Cloudflare http.RoundTripper
}

// Mount registers every resource below /api. Each route is registered on the
// router of the lowest role that may call it. The last router asks for nobody
// in particular; its handlers decide for themselves what a visitor may see.
func (a *API) Mount(r chi.Router) {
	role := func(want identity.Role) chi.Router { return r.With(identity.Require(want)) }
	operator, manager, viewer := role(identity.Operator), role(identity.Manager), role(identity.Viewer)
	a.facilities(operator)
	a.todayRoutes(viewer)
	a.functionRoutes(r)
	a.membersRoutes(operator, manager, viewer, r)
	a.peopleRoutes(operator, manager, viewer, r)
	a.networkRoutes(operator, manager, viewer, r)
	a.portsRoutes(operator, manager, viewer, r)
	a.patchRoutes(operator, manager, viewer, r)
	a.routingRoutes(operator, manager, viewer, r)
	a.platformRoutes(operator, manager, viewer, r)
	a.trafficRoutes(operator, r)
	a.latencyRoutes(operator, r)
	a.peeringRoutes(operator, viewer, r)
	a.postRoutes(operator)
	a.accessRoutes(operator, viewer)
	a.registryRoutes(operator, viewer, r)
	a.contentRoutes(operator, viewer, r)
	a.mrtgRoutes(operator, r)
	a.noticesRoutes(operator, r)
	a.atlasRoutes(operator, viewer)
	a.templateRoutes(operator)
	a.mapsRoutes(operator, r)
	a.reportsRoutes(operator, r)
	a.ptrRoutes(operator)
}

// MountMachine registers what monitoring, provisioning and other scripts call
// below /admin/api/v4. The caller loads keys and requires the operator role.
func (a *API) MountMachine(r chi.Router) {
	a.NetworkMonitorRoutes(r)
	a.MountPortsV4(r)
	a.PatchLegacyRoutes(r)
	a.PlatformMachine(r)
	a.PeeringMachine(r)
	a.dnsRoutes(r)
	a.accessMachine(r)
	a.mrtgMachine(r)
	a.LatencyMachine(r)
}

// MountLinks registers older addresses at the root of the site, which other
// sites still link to. The caller loads sessions and keys.
func (a *API) MountLinks(r chi.Router) {
	a.MemberRedirects(r)
	a.OldPages(r)
	a.PlatformLinks(r)
	a.TrafficLinks(r)
	a.LatencyLinks(r)
	a.FlowsPages(r)
	a.PeeringDBLinks(r)
	a.ContentLinks(r)
}

func handle(r chi.Router, method, path string, h httpx.Handler) { r.Method(method, path, h) }

func idParam(r *http.Request) (int64, error) {
	n, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || n < 1 {
		return 0, httpx.NotFound("Record")
	}
	return n, nil
}

// tx runs fn in a write transaction, so a change and its audit entry are
// stored together or not at all.
func (a *API) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Page is the shape of every list response.
type Page[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}

type listQuery struct {
	Search        string // LIKE pattern, already escaped; use with ESCAPE '\'
	Order         string // safe SQL, built only from the allowed columns
	Limit, Offset int
}

// parseList reads ?q=&sort=&page=&size=. sort is a key of columns, with a
// leading "-" for descending; anything else falls back to the first default.
func parseList(r *http.Request, columns map[string]string, fallback string) listQuery {
	v := r.URL.Query()
	page, _ := strconv.Atoi(v.Get("page"))
	size, _ := strconv.Atoi(v.Get("size"))
	if size < 1 || size > 200 {
		size = 50
	}
	page = min(max(page, 1), 1_000_000)
	key, desc := strings.CutPrefix(v.Get("sort"), "-")
	col, ok := columns[key]
	if !ok {
		col, desc = columns[fallback], false
	}
	order := col
	if desc {
		order += " DESC"
	}
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.TrimSpace(v.Get("q")))
	return listQuery{Search: "%" + escaped + "%", Order: order, Limit: size, Offset: (page - 1) * size}
}

func collect[T any](rs *sql.Rows, err error, scan func(*sql.Rows, *T) error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []T{} // encodes as [], never null
	for rs.Next() {
		var v T
		if err := scan(rs, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rs.Err()
}

// check gathers field errors. Codes are translated by the interface.
type check map[string]string

func (c check) text(field string, v *string, required bool, limit int) {
	*v = strings.TrimSpace(*v)
	switch {
	case *v == "" && required:
		c[field] = "required"
	case utf8.RuneCountInString(*v) > limit:
		c[field] = "too_long"
	}
}

// line is text for one line, such as a name or a phone number. A line break in a
// name would let it pose as part of the mail or the list around it, and a mail
// server gets no subject that holds one. Notes and other long texts use text.
func (c check) line(field string, v *string, required bool, limit int) {
	c.text(field, v, required, limit)
	if c[field] == "" && strings.ContainsFunc(*v, unicode.IsControl) {
		c[field] = "one_line"
	}
}

func (c check) email(field string, v *string) {
	c.text(field, v, false, 255)
	if a, err := mail.ParseAddress(*v); *v != "" && (err != nil || a.Address != *v) {
		c[field] = "email"
	}
}

func (c check) country(field string, v *string) {
	*v = strings.ToUpper(strings.TrimSpace(*v))
	if *v != "" && !country.Known(*v) {
		c[field] = "country"
	}
}

func (c check) err() error {
	if len(c) == 0 {
		return nil
	}
	return httpx.Invalid(c)
}

// taken turns a unique-index failure into a field error. Checking first and
// inserting later would race with another request.
func taken(err error, column, field string) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: "+column) {
		return httpx.Invalid(map[string]string{field: "taken"})
	}
	return err
}

// Blocker is something that must be dealt with before a record can go.
type Blocker struct {
	Kind  string `json:"kind"`
	ID    int64  `json:"id"`
	Label string `json:"label"`
}

// refuseIfUsed runs queries selecting (kind, id, label) for one record.
func refuseIfUsed(ctx context.Context, tx *sql.Tx, id int64, queries ...string) error {
	var all []Blocker
	for _, q := range queries {
		rs, err := tx.QueryContext(ctx, q+" LIMIT 20", id)
		found, err := collect(rs, err, func(rs *sql.Rows, b *Blocker) error { return rs.Scan(&b.Kind, &b.ID, &b.Label) })
		if err != nil {
			return err
		}
		all = append(all, found...)
	}
	if len(all) == 0 {
		return nil
	}
	return &httpx.Error{Status: 409, Code: "in_use", Message: "Other records still use this one", Details: all}
}

// auditSeen is for the tests, which look for words that the log needs and the
// interface does not have.
var auditSeen = func(entity string, records ...any) {}

// audit records who changed what. Pass before and after as the API structs;
// they never contain decrypted credentials, so neither does the log.
func audit(ctx context.Context, tx *sql.Tx, action, entity string, id, member int64, summary string, before, after any) error {
	p := identity.From(ctx)
	if p == nil {
		return errors.New("audit: no principal")
	}
	auditSeen(entity, before, after)
	changes, err := diff(before, after)
	if err != nil {
		return err
	}
	actor, behalf := p.UserID, any(nil)
	if p.ActorID != 0 {
		actor, behalf = p.ActorID, p.UserID
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log (actor_id, on_behalf_of, action, entity, entity_id, member_id, summary, changes, version) VALUES (?,?,?,?,?,nullif(?,0),?,?,nullif(?,0))`,
		actor, behalf, action, entity, id, member, summary, changes, auditVersion(after))
	return err
}

// Who did something, for queries that join the log as l, the account as u and
// the account acted for as b. A deleted account leaves its name in the log.
const (
	auditActor  = `coalesce(nullif(u.name,''), u.username, nullif(l.actor_name,''), l.actor_username, '')`
	auditBehalf = `coalesce(nullif(b.name,''), b.username, nullif(l.behalf_name,''), l.behalf_username, '')`
)

// auditVersion finds which version of the record an entry describes, so that a
// conflict can name the person behind it. 0 means the record has none.
func auditVersion(after any) int64 {
	b, _ := json.Marshal(after) // diff has reported an error already
	var v struct{ Version, Revision json.Number }
	_ = json.Unmarshal(b, &v) // a version that is no number belongs to something else
	n, _ := cmp.Or(v.Revision, v.Version).Int64()
	return n
}

// diff leaves out the counter of the record's versions: it moves with every
// change and says nothing.
func diff(before, after any) (string, error) {
	fields := func(v any) (m map[string]any, err error) {
		if v == nil {
			return nil, nil
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, err
		}
		if _, ok := m["revision"]; ok {
			delete(m, "revision") // of a document, whose "version" is the number of its file
		} else {
			delete(m, "version")
		}
		return m, nil
	}
	old, err := fields(before)
	if err != nil {
		return "", err
	}
	cur, err := fields(after)
	if err != nil {
		return "", err
	}
	out := map[string][2]any{}
	for _, m := range []map[string]any{old, cur} {
		for k := range m {
			a, _ := json.Marshal(old[k])
			b, _ := json.Marshal(cur[k])
			if string(a) != string(b) {
				out[k] = [2]any{old[k], cur[k]}
			}
		}
	}
	b, err := json.Marshal(out)
	return string(b), err
}
