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
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/atlas"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
)

// atlasRoutes registers the measurements with RIPE Atlas. Members read the paths
// from and to themselves, where the exchange shows them.
func (a *API) atlasRoutes(operator, viewer chi.Router) {
	handle(operator, "GET", "/atlas/state", a.atlasState)
	handle(operator, "GET", "/atlas/probes", a.atlasProbes)
	handle(operator, "GET", "/atlas/options", a.atlasOptions)
	handle(operator, "GET", "/atlas/runs", a.atlasRuns)
	handle(operator, "POST", "/atlas/runs", a.atlasCreate)
	handle(operator, "GET", "/atlas/runs/{id}", a.atlasRun)
	handle(operator, "POST", "/atlas/runs/{id}/stop", a.atlasStop)
	handle(operator, "DELETE", "/atlas/runs/{id}", a.atlasDelete)
	shown := viewer.With(a.needs(fnAtlas))
	handle(shown, "GET", "/members/{id}/atlas-paths", a.atlasOfMember)
	handle(shown, "GET", "/atlas/paths/{id}", a.atlasPath)
}

type atlasSettings struct {
	MaxCredits int
	MembersSee bool
}

// atlasSettings returns the key as well, "" when there is none.
func (a *API) atlasSettings(ctx context.Context, q settings.Queryer) (s atlasSettings, key string, err error) {
	if err = settings.Read(ctx, q, "atlas", &s); err != nil {
		return s, "", err
	}
	if key, err = settings.OpenSecret(ctx, q, a.Box, "atlas.apiKey"); err != nil {
		slog.WarnContext(ctx, "RIPE Atlas is off until its key is entered again", "err", err)
		return s, "", nil
	}
	return s, key, nil
}

var errAtlasOff = &httpx.Error{Status: 409, Code: "atlas_off", Message: "There is no key for RIPE Atlas, so nothing is asked there"}

func (a *API) atlasClient(ctx context.Context) (*atlas.Client, error) {
	_, key, err := a.atlasSettings(ctx, a.DB)
	if err == nil && key == "" {
		err = errAtlasOff
	}
	return &atlas.Client{Key: key, Via: a.Atlas}, err
}

// AtlasRun is one round of measurements between some members on a VLAN.
type AtlasRun struct {
	ID          int64  `json:"id"`
	VLANID      *int64 `json:"vlanId"` // nil once the VLAN is gone
	VLAN        string `json:"vlan"`
	Family      int    `json:"family"`
	CreatedAt   string `json:"createdAt"`
	CreatedBy   string `json:"createdBy"`
	ScheduledAt string `json:"scheduledAt"`
	StartedAt   string `json:"startedAt"`
	StoppedAt   string `json:"stoppedAt"`
	FinishedAt  string `json:"finishedAt"`
	// State is scheduled, waiting (for the next round of the job), running,
	// stopping, stopped or finished.
	State   string `json:"state"`
	Problem string `json:"problem,omitempty"` // why the last round got nowhere
	Detail  string `json:"detail,omitempty"`
	Members int    `json:"members"`
	Total   int    `json:"total"` // measurements
	Sent    int    `json:"sent"`  // that RIPE has taken
	Over    int    `json:"over"`
	// Pairs of members, by what is known of both directions.
	Both    int `json:"both"`    // across the exchange
	OneWay  int `json:"oneWay"`  // only one of the two
	Outside int `json:"outside"` // neither
	Unknown int `json:"unknown"` // one of them has no result
}

const atlasOpen = `state IN ('waiting','sent','running')`

var atlasRunSelect = `SELECT r.id, r.vlan_id, coalesce(v.name, r.vlan), r.family, r.created_at, r.created_by, r.scheduled_at, coalesce(r.started_at,''), coalesce(r.stopped_at,''), coalesce(r.finished_at,''),
	CASE WHEN r.finished_at IS NOT NULL THEN iif(r.stopped_at IS NULL, 'finished', 'stopped') WHEN r.stopped_at IS NOT NULL THEN 'stopping' WHEN r.started_at IS NOT NULL THEN 'running' WHEN r.scheduled_at > strftime('%Y-%m-%dT%H:%M:%SZ','now') THEN 'scheduled' ELSE 'waiting' END AS state,
	iif(r.finished_at IS NULL, r.problem, ''), r.detail, (SELECT count(*) FROM (SELECT source_id FROM atlas_measurements WHERE run_id = r.id UNION SELECT target_id FROM atlas_measurements WHERE run_id = r.id)),
	(SELECT count(*) FROM atlas_measurements WHERE run_id = r.id), (SELECT count(atlas_id) FROM atlas_measurements WHERE run_id = r.id), (SELECT count(*) FROM atlas_measurements WHERE run_id = r.id AND NOT ` + atlasOpen + `)
	FROM atlas_runs r LEFT JOIN vlans v ON v.id = r.vlan_id`

func (x *AtlasRun) scan(row interface{ Scan(...any) error }) error {
	err := row.Scan(&x.ID, &x.VLANID, &x.VLAN, &x.Family, &x.CreatedAt, &x.CreatedBy, &x.ScheduledAt, &x.StartedAt, &x.StoppedAt, &x.FinishedAt, &x.State, &x.Problem, &x.Detail, &x.Members, &x.Total, &x.Sent, &x.Over)
	if x.Problem == "" {
		x.Detail = ""
	}
	return err
}

// pairs counts them. across is how many directions go over the exchange, known
// how many say anything.
func (x *AtlasRun) pairs(ctx context.Context, q platformQuery) error {
	return q.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE known = 2 AND across = 2), count(*) FILTER (WHERE known = 2 AND across = 1), count(*) FILTER (WHERE known = 2 AND across = 0), count(*) FILTER (WHERE known < 2)
		FROM (SELECT count(*) FILTER (WHERE verdict IN ('lan','exchange')) AS across, count(*) FILTER (WHERE verdict <> 'silent') AS known FROM atlas_measurements WHERE run_id = ? GROUP BY min(source_id, target_id), max(source_id, target_id))`, x.ID).
		Scan(&x.Both, &x.OneWay, &x.Outside, &x.Unknown)
}

func atlasGetRun(ctx context.Context, q platformQuery, id int64) (x AtlasRun, err error) {
	if err = x.scan(q.QueryRowContext(ctx, atlasRunSelect+` WHERE r.id = ?`, id)); errors.Is(err, sql.ErrNoRows) {
		return x, httpx.NotFound("Run")
	} else if err != nil {
		return x, err
	}
	return x, x.pairs(ctx, q)
}

func (a *API) atlasRuns(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	q := parseList(r, map[string]string{"when": "r.scheduled_at", "newest": "r.scheduled_at DESC", "vlan": "coalesce(v.name, r.vlan) COLLATE NOCASE", "members": "14", "total": "15"}, "newest")
	page := Page[AtlasRun]{}
	if err := a.DB.QueryRowContext(ctx, `SELECT count(*) FROM atlas_runs`).Scan(&page.Total); err != nil {
		return err
	}
	var err error
	if page.Items, err = a.atlasList(ctx, q); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

func (a *API) atlasList(ctx context.Context, q listQuery) ([]AtlasRun, error) {
	rs, err := a.DB.QueryContext(ctx, atlasRunSelect+` ORDER BY `+q.Order+`, r.id DESC LIMIT ? OFFSET ?`, q.Limit, q.Offset)
	out, err := collect(rs, err, func(rs *sql.Rows, x *AtlasRun) error { return x.scan(rs) })
	for i := range out {
		err = errors.Join(err, out[i].pairs(ctx, a.DB))
	}
	return out, err
}

// AtlasList returns the latest runs, for the shell.
func (a *API) AtlasList(ctx context.Context, most int) ([]AtlasRun, error) {
	return a.atlasList(ctx, listQuery{Order: "r.scheduled_at DESC", Limit: most})
}

// AtlasMember is a member that can take part in a run, or does.
type AtlasMember struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	ShortName string `json:"shortName"`
	ASN       int64  `json:"asn"`
	Probes    int    `json:"probes,omitempty"`
	Idle      bool   `json:"idle,omitempty"` // no port of it is in service
}

// atlasCanJoin lists the members on a VLAN with a probe that works for the
// protocol. Without an address there the paths of a member could not be read.
func atlasCanJoin(ctx context.Context, q platformQuery, vlan int64, family int) ([]AtlasMember, error) {
	f := "ipv" + strconv.Itoa(family)
	on := `FROM ports p JOIN port_vlans pv ON pv.port_id = p.id WHERE p.member_id = m.id AND pv.vlan_id = ?1 AND pv.` + f + `_enabled = 1`
	rs, err := q.QueryContext(ctx, `SELECT m.id, m.display_name, m.short_name, m.asn, count(*), NOT EXISTS (SELECT 1 `+on+` AND EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = 'connected'))
		FROM members m JOIN atlas_probes b ON b.member_id = m.id AND b.`+f+` = 1 WHERE `+atlasAsked+` AND EXISTS (SELECT 1 `+on+`) GROUP BY m.id ORDER BY m.display_name COLLATE NOCASE, m.id`, vlan)
	return collect(rs, err, func(rs *sql.Rows, x *AtlasMember) error {
		return rs.Scan(&x.ID, &x.Name, &x.ShortName, &x.ASN, &x.Probes, &x.Idle)
	})
}

// atlasOptions fills the form of a new run: the peering LANs, and who can take
// part on the one that was chosen.
func (a *API) atlasOptions(w http.ResponseWriter, r *http.Request) error {
	type lan struct {
		ID             int64  `json:"id"`
		Name           string `json:"name"`
		Infrastructure string `json:"infrastructure"`
		IPv4           bool   `json:"ipv4"` // somebody uses the protocol there
		IPv6           bool   `json:"ipv6"`
	}
	ctx := r.Context()
	out := struct {
		VLANs   []lan         `json:"vlans"`
		Members []AtlasMember `json:"members"`
		Without int           `json:"without"` // members on the VLAN that have no probe for the protocol
	}{Members: []AtlasMember{}}
	rs, err := a.DB.QueryContext(ctx, `SELECT v.id, v.name, i.name, coalesce(max(pv.ipv4_enabled),0), coalesce(max(pv.ipv6_enabled),0) FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id LEFT JOIN port_vlans pv ON pv.vlan_id = v.id
		WHERE v.private = 0 GROUP BY v.id ORDER BY i.is_primary DESC, i.name COLLATE NOCASE, v.name COLLATE NOCASE, v.id`)
	if out.VLANs, err = collect(rs, err, func(rs *sql.Rows, x *lan) error { return rs.Scan(&x.ID, &x.Name, &x.Infrastructure, &x.IPv4, &x.IPv6) }); err != nil {
		return err
	}
	vlan, _ := strconv.ParseInt(r.URL.Query().Get("vlan"), 10, 64)
	family, _ := strconv.Atoi(r.URL.Query().Get("family"))
	if slices.ContainsFunc(out.VLANs, func(x lan) bool { return x.ID == vlan }) && (family == 4 || family == 6) {
		if out.Members, err = atlasCanJoin(ctx, a.DB, vlan, family); err != nil {
			return err
		}
		if err := a.DB.QueryRowContext(ctx, `SELECT count(DISTINCT p.member_id) FROM ports p JOIN port_vlans pv ON pv.port_id = p.id JOIN members m ON m.id = p.member_id WHERE pv.vlan_id = ? AND pv.ipv`+strconv.Itoa(family)+`_enabled = 1 AND `+atlasAsked, vlan).Scan(&out.Without); err != nil {
			return err
		}
		out.Without -= len(out.Members)
	}
	return httpx.JSON(w, 200, out)
}

// AtlasStart asks for a run. At is empty for "now".
type AtlasStart struct {
	VLANID  int64   `json:"vlanId"`
	Family  int     `json:"family"`
	Members []int64 `json:"members"`
	At      string  `json:"at"`
}

// AtlasPlan is what a run would be.
type AtlasPlan struct {
	VLAN    string
	Members []AtlasMember
	Pairs   [][2]AtlasMember // who to whom, in the order in which they are sent
	Credits int
	At      time.Time
}

// atlasPairs gives both directions of every pair one after the other, because
// they are compared and routes change. Neighbours in the list come first and
// those further apart later, so that no network gets many paths at once.
func atlasPairs(members []AtlasMember) (out [][2]AtlasMember) {
	n := len(members)
	for far := 1; far <= n/2; far++ {
		for i, x := range members {
			if 2*far == n && i >= far {
				break // these have been met from the other side
			}
			y := members[(i+far)%n]
			if x.ASN != y.ASN { // a path inside one network says nothing
				out = append(out, [2]AtlasMember{x, y}, [2]AtlasMember{y, x})
			}
		}
	}
	return out
}

// AtlasPrepare checks a run without starting it. The limit on credits is that
// of the settings.
func (a *API) AtlasPrepare(ctx context.Context, q platformQuery, in AtlasStart) (p AtlasPlan, err error) {
	set, key, err := a.atlasSettings(ctx, q)
	if err != nil {
		return p, err
	}
	if key == "" {
		return p, errAtlasOff
	}
	c := check{}
	if in.Family != 4 && in.Family != 6 {
		c["family"] = "required"
	}
	err = q.QueryRowContext(ctx, `SELECT name FROM vlans WHERE id = ? AND private = 0`, in.VLANID).Scan(&p.VLAN)
	if errors.Is(err, sql.ErrNoRows) {
		c["vlanId"] = "required"
	} else if err != nil {
		return p, err
	}
	now := platformNow()
	if p.At = now; in.At != "" {
		if p.At, err = time.Parse(time.RFC3339, in.At); err != nil {
			c["at"] = "atlas_time"
		} else if p.At.Before(now.Add(-5 * time.Minute)) {
			c["at"] = "atlas_past"
		} else if p.At.After(now.AddDate(1, 0, 0)) {
			c["at"] = "atlas_far"
		}
	}
	if err := c.err(); err != nil {
		return p, err
	}
	can, err := atlasCanJoin(ctx, q, in.VLANID, in.Family)
	if err != nil {
		return p, err
	}
	for _, x := range can {
		if slices.Contains(in.Members, x.ID) {
			p.Members = append(p.Members, x)
		}
	}
	p.Pairs = atlasPairs(p.Members)
	p.Credits = len(p.Pairs) * atlas.Credits
	wanted := slices.Clone(in.Members)
	slices.Sort(wanted)
	switch {
	case len(p.Members) < len(slices.Compact(wanted)):
		c["members"] = "atlas_no_probe"
	case len(p.Pairs) == 0:
		c["members"] = "atlas_two"
	case p.Credits > set.MaxCredits:
		c["members"] = "atlas_expensive"
	default:
		// The same paths at the same time, because two people press at once: that
		// would cost twice as much and say nothing more.
		var same bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM atlas_runs r WHERE finished_at IS NULL AND stopped_at IS NULL AND vlan_id = ?1 AND family = ?2 AND max(scheduled_at, ?3) = max(?4, ?3)
			AND (SELECT count(*) FROM atlas_measurements WHERE run_id = r.id AND source_id IN (SELECT value FROM json_each(?5)) AND target_id IN (SELECT value FROM json_each(?5))) = ?6 AND (SELECT count(*) FROM atlas_measurements WHERE run_id = r.id) = ?6)`,
			in.VLANID, in.Family, platformStamp(now), platformStamp(p.At), peeringJSON(in.Members), len(p.Pairs)).Scan(&same); err != nil {
			return p, err
		}
		if same {
			c["members"] = "atlas_same"
		}
	}
	return p, c.err()
}

// AtlasBegin stores a run. The job sends its measurements when their time comes.
// Without somebody signed in, by names the shell.
func (a *API) AtlasBegin(ctx context.Context, in AtlasStart, by string) (id int64, p AtlasPlan, err error) {
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if p, err = a.AtlasPrepare(ctx, tx, in); err != nil {
			return err
		}
		now, me := platformStamp(platformNow()), identity.From(ctx)
		if me != nil {
			by = me.Username
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO atlas_runs (vlan_id, vlan, family, created_at, created_by, scheduled_at) VALUES (?,?,?,?,?,?) RETURNING id`, in.VLANID, p.VLAN, in.Family, now, by, platformStamp(p.At)).Scan(&id); err != nil {
			return err
		}
		add, err := tx.PrepareContext(ctx, `INSERT INTO atlas_measurements (run_id, source_id, target_id) VALUES (?,?,?)`)
		if err != nil {
			return err
		}
		defer add.Close()
		for _, x := range p.Pairs {
			if _, err := add.ExecContext(ctx, id, x[0].ID, x[1].ID); err != nil {
				return err
			}
		}
		names := []string{}
		for _, x := range p.Members {
			names = append(names, x.Name)
		}
		record := map[string]any{"vlan": p.VLAN, "family": in.Family, "members": names, "measurements": len(p.Pairs), "credits": p.Credits, "scheduledAt": platformStamp(p.At)}
		what := atlasName(p.VLAN, in.Family)
		if me == nil {
			b, err := diff(nil, record)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO audit_log (action, entity, entity_id, summary, changes) VALUES ('create','atlas_run',?,?,?)`, id, what, b); err != nil {
				return err
			}
			return atlasSoon(ctx, tx, 0)
		}
		if err := audit(ctx, tx, "create", "atlas_run", id, 0, what, nil, record); err != nil {
			return err
		}
		return atlasSoon(ctx, tx, me.UserID)
	})
	return id, p, err
}

func atlasName(vlan string, family int) string { return fmt.Sprintf("%s, IPv%d", vlan, family) }

// atlasSoon has the job run in a moment. A round that is under way may have missed
// what has changed, so the job then runs once more after it, which jobs.Request
// would refuse. user is 0 for the shell.
func atlasSoon(ctx context.Context, tx *sql.Tx, user int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE jobs SET requested_at = ?, requested_by = nullif(?, 0) WHERE name = 'atlas-runs' AND requested_at IS NULL`, platformNow().Format("2006-01-02T15:04:05.000Z"), user)
	return err
}

func (a *API) atlasCreate(w http.ResponseWriter, r *http.Request) error {
	var in AtlasStart
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id, _, err := a.AtlasBegin(r.Context(), in, "")
	if err != nil {
		return err
	}
	x, err := atlasGetRun(r.Context(), a.DB, id)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 201, x)
}

// AtlasMeasurement is one direction in the matrix.
type AtlasMeasurement struct {
	ID      int64  `json:"id"`
	From    int64  `json:"from"`
	To      int64  `json:"to"`
	State   string `json:"state"`
	Verdict string `json:"verdict,omitempty"`
}

func (a *API) atlasRun(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var out struct {
		AtlasRun
		With         []AtlasMember      `json:"with"`
		Measurements []AtlasMeasurement `json:"measurements"`
	}
	if out.AtlasRun, err = atlasGetRun(ctx, tx, id); err != nil {
		return err
	}
	rs, err := tx.QueryContext(ctx, `SELECT id, display_name, short_name, coalesce(asn,0) FROM members WHERE id IN (SELECT source_id FROM atlas_measurements WHERE run_id = ?1 UNION SELECT target_id FROM atlas_measurements WHERE run_id = ?1) ORDER BY asn, id`, id)
	if out.With, err = collect(rs, err, func(rs *sql.Rows, x *AtlasMember) error { return rs.Scan(&x.ID, &x.Name, &x.ShortName, &x.ASN) }); err != nil {
		return err
	}
	rs, err = tx.QueryContext(ctx, `SELECT id, source_id, target_id, state, coalesce(verdict,'') FROM atlas_measurements WHERE run_id = ? ORDER BY id`, id)
	if out.Measurements, err = collect(rs, err, func(rs *sql.Rows, x *AtlasMeasurement) error {
		return rs.Scan(&x.ID, &x.From, &x.To, &x.State, &x.Verdict)
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// atlasStop ends a run. What waits is not sent any more. What RIPE has already
// taken, or may have, is stopped there by the job, because that can take a while.
func (a *API) atlasStop(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var x AtlasRun
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if x, err = atlasGetRun(ctx, tx, id); err != nil {
			return err
		}
		if x.FinishedAt != "" {
			return &httpx.Error{Status: 409, Code: "atlas_over", Message: "This run is over already"}
		}
		if x.StoppedAt != "" {
			return nil // somebody was faster
		}
		now := platformStamp(platformNow())
		for _, q := range []string{`UPDATE atlas_measurements SET state = 'cancelled', finished_at = ?2 WHERE run_id = ?1 AND state = 'waiting' AND asked_at IS NULL`,
			`UPDATE atlas_runs SET stopped_at = ?2, problem = '', detail = '', finished_at = iif(EXISTS (SELECT 1 FROM atlas_measurements WHERE run_id = ?1 AND ` + atlasOpen + `), NULL, ?2) WHERE id = ?1`} {
			if _, err := tx.ExecContext(ctx, q, id, now); err != nil {
				return err
			}
		}
		if err := audit(ctx, tx, "stop", "atlas_run", id, 0, atlasName(x.VLAN, x.Family), nil, nil); err != nil {
			return err
		}
		if err := atlasSoon(ctx, tx, identity.From(ctx).UserID); err != nil {
			return err
		}
		x, err = atlasGetRun(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, x)
}

func (a *API) atlasDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		x, err := atlasGetRun(ctx, tx, id)
		if err != nil {
			return err
		}
		if x.FinishedAt == "" {
			return &httpx.Error{Status: 409, Code: "atlas_running", Message: "Stop this run before you delete it"}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM atlas_runs WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "atlas_run", id, 0, atlasName(x.VLAN, x.Family), map[string]any{"vlan": x.VLAN, "family": x.Family, "createdAt": x.CreatedAt, "measurements": x.Total}, nil)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// AtlasPath is one direction with the way it takes.
type AtlasPath struct {
	AtlasMeasurement
	RunID      int64       `json:"runId"`
	VLANID     *int64      `json:"vlanId"`
	VLAN       string      `json:"vlan"`
	Family     int         `json:"family"`
	Source     AtlasMember `json:"source"`
	Target     AtlasMember `json:"target"`
	AtlasID    int64       `json:"atlasId"` // 0 as long as RIPE has none
	Address    string      `json:"address"` // of the probe the path leads to
	SentAt     string      `json:"sentAt"`
	FinishedAt string      `json:"finishedAt"`
	Detail     string      `json:"detail,omitempty"` // the words of RIPE or of the probe
	Hops       []atlas.Hop `json:"hops"`
}

// atlasPath returns a measurement together with the way back in the same run.
func (a *API) atlasPath(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx, me := r.Context(), identity.From(r.Context())
	rs, err := a.DB.QueryContext(ctx, `SELECT x.id, x.source_id, x.target_id, x.state, coalesce(x.verdict,''), r.id, r.vlan_id, coalesce(v.name, r.vlan), r.family, s.display_name, s.short_name, coalesce(s.asn,0), t.display_name, t.short_name, coalesce(t.asn,0),
			coalesce(x.atlas_id,0), x.address, coalesce(x.sent_at,''), coalesce(x.finished_at,''), x.detail, coalesce(x.hops,'[]')
		FROM atlas_measurements w JOIN atlas_measurements x ON x.run_id = w.run_id AND (x.id = w.id OR x.source_id = w.target_id AND x.target_id = w.source_id) JOIN atlas_runs r ON r.id = x.run_id LEFT JOIN vlans v ON v.id = r.vlan_id
		JOIN members s ON s.id = x.source_id JOIN members t ON t.id = x.target_id WHERE w.id = ? ORDER BY x.id <> w.id`, id)
	both, err := collect(rs, err, func(rs *sql.Rows, x *AtlasPath) error {
		var hops string
		if err := rs.Scan(&x.ID, &x.From, &x.To, &x.State, &x.Verdict, &x.RunID, &x.VLANID, &x.VLAN, &x.Family, &x.Source.Name, &x.Source.ShortName, &x.Source.ASN, &x.Target.Name, &x.Target.ShortName, &x.Target.ASN, &x.AtlasID, &x.Address, &x.SentAt, &x.FinishedAt, &x.Detail, &hops); err != nil {
			return err
		}
		if x.Source.ID, x.Target.ID = x.From, x.To; me.Role != identity.Operator {
			x.Detail = "" // about our dealings with RIPE
		}
		return json.Unmarshal([]byte(hops), &x.Hops)
	})
	if err != nil {
		return err
	}
	// Somebody else's path looks the same whether it exists or not.
	if len(both) == 0 || !me.CanSee(both[0].From) && !me.CanSee(both[0].To) {
		return httpx.NotFound("Path")
	}
	out := struct {
		AtlasPath
		Back *AtlasPath `json:"back"`
	}{AtlasPath: both[0]}
	if len(both) > 1 {
		out.Back = &both[1]
	}
	return httpx.JSON(w, 200, out)
}

// AtlasPartner is what the latest run with a result says about the paths between
// a member and another one.
type AtlasPartner struct {
	Partner AtlasMember       `json:"partner"`
	RunID   int64             `json:"runId"`
	VLAN    string            `json:"vlan"`
	Family  int               `json:"family"`
	Out     *AtlasMeasurement `json:"out"`
	Back    *AtlasMeasurement `json:"back"`
	At      string            `json:"at"`
}

func (a *API) atlasOfMember(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	if !identity.From(ctx).CanSee(id) {
		return peeringFail(403, "forbidden", "You do not have permission to do that", nil)
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT x.id, x.source_id, x.target_id, x.state, coalesce(x.verdict,''), r.id, coalesce(v.name, r.vlan), r.family, coalesce(x.finished_at,''), m.id, m.display_name, m.short_name, coalesce(m.asn,0)
		FROM atlas_measurements x JOIN atlas_runs r ON r.id = x.run_id LEFT JOIN vlans v ON v.id = r.vlan_id JOIN members m ON m.id = iif(x.source_id = ?1, x.target_id, x.source_id)
		WHERE (x.source_id = ?1 OR x.target_id = ?1) AND EXISTS (SELECT 1 FROM atlas_measurements y WHERE y.run_id = x.run_id AND y.verdict IS NOT NULL AND min(y.source_id, y.target_id) = min(x.source_id, x.target_id) AND max(y.source_id, y.target_id) = max(x.source_id, x.target_id))
		ORDER BY r.id DESC, x.id`, id)
	type key struct {
		partner int64
		vlan    string
		family  int
	}
	out, at := []*AtlasPartner{}, map[key]*AtlasPartner{}
	_, err = collect(rs, err, func(rs *sql.Rows, _ *struct{}) error {
		var x AtlasMeasurement
		var p AtlasPartner
		if err := rs.Scan(&x.ID, &x.From, &x.To, &x.State, &x.Verdict, &p.RunID, &p.VLAN, &p.Family, &p.At, &p.Partner.ID, &p.Partner.Name, &p.Partner.ShortName, &p.Partner.ASN); err != nil {
			return err
		}
		k := key{p.Partner.ID, p.VLAN, p.Family}
		have := at[k]
		if have == nil {
			have = &p
			at[k], out = have, append(out, have)
		} else if have.RunID != p.RunID {
			return nil // an earlier run
		}
		have.At = max(have.At, p.At)
		if x.From == id {
			have.Out = &x
		} else {
			have.Back = &x
		}
		return nil
	})
	if err != nil {
		return err
	}
	slices.SortStableFunc(out, func(x, y *AtlasPartner) int {
		return strings.Compare(strings.ToLower(x.Partner.Name), strings.ToLower(y.Partner.Name))
	})
	return httpx.JSON(w, 200, map[string]any{"items": out})
}
