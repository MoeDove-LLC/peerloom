package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/birdseye"
	"peerloom/internal/crypt"
	"peerloom/internal/httpx"
	"peerloom/internal/routerconf"
	"peerloom/internal/routerops"
	"peerloom/internal/settings"
)

// routingRouter is one BIRD instance: one address family on one VLAN.
type routingRouter struct {
	ID               int64  `json:"id"`
	Handle           string `json:"handle"`
	Name             string `json:"name"`
	ShortName        string `json:"shortName"`
	VLANID           int64  `json:"vlanId"`
	Family           int    `json:"family"`
	Kind             string `json:"kind"`
	ASN              int64  `json:"asn"`
	RouterID         string `json:"routerId"`
	PeeringIP        string `json:"peeringIp"`
	Software         string `json:"software"`
	SoftwareVersion  string `json:"softwareVersion"`
	OS               string `json:"os"`
	OSVersion        string `json:"osVersion"`
	MgmtHost         string `json:"mgmtHost"`
	LGURL            string `json:"lookingGlassUrl"`
	LGAccess         string `json:"lookingGlassAccess"`
	Quarantine       bool   `json:"quarantine"`
	LargeCommunities bool   `json:"largeCommunities"`
	RPKI             bool   `json:"rpki"`
	PassWellKnown    bool   `json:"passWellKnown"`
	SkipMD5          bool   `json:"skipMd5"`
	PairID           *int64 `json:"pairId"`
	Version          int64  `json:"version"` // see fresh

	// Read only.
	VLAN        string `json:"vlan"`
	Pair        string `json:"pair"`
	State       string `json:"state"`
	Paused      bool   `json:"paused"`
	PauseReason string `json:"pauseReason"`
	PausedAt    string `json:"pausedAt"`
	StartedAt   string `json:"startedAt"`
	UpdatedAt   string `json:"updatedAt"`
	LockBy      string `json:"lockBy"`
	LockPairID  *int64 `json:"lockPairId"` // see routingLockPair
	LockPair    string `json:"lockPair"`
	Older       bool   `json:"older"` // see routingOlder
	Error       string `json:"lastError"`
	ErrorStage  string `json:"errorStage"`
	ErrorAt     string `json:"errorAt"`

	LongKeys []routingLongKey `json:"longKeys,omitempty"`
}

// routingLongKey is a port whose session with the router is off, because its
// MD5 key is longer than BIRD can use. The query below selects the sessions as
// routerconf.Load does.
type routingLongKey struct {
	Port  int64  `json:"port"`
	Label string `json:"label"`
}

// portsKeyTooLong is the SQL test for such a key in a sealed column.
func portsKeyTooLong(column string) string {
	return fmt.Sprintf("length(coalesce(%s,'')) > %d", column, crypt.SealedLen(routerconf.MaxMD5))
}

// routingUpdating is true while the router holds the update lock.
const routingUpdating = `(r.update_started_at IS NOT NULL AND (r.updated_at IS NULL OR r.update_started_at > r.updated_at))`

// routingOlder is true while a router takes its configuration from the older
// system. Its last update is one that the import brought along, and fetching a
// configuration from here to look at it changes nothing: only a run of the
// update script confirms one.
const routingOlder = `(r.software IN ('bird2','bird3') AND r.updated_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM router_configs c WHERE c.router_id = r.id AND c.applied_at IS NOT NULL))`

// routingElsewhere is true for a router that does not take its configuration
// from here, or not yet.
const routingElsewhere = `(r.kind = 'other' OR r.software NOT IN ('bird2','bird3') OR ` + routingOlder + `)`

// routingPartners selects from the routers x that share the update lock with r,
// whichever side names the pair, as routerapi.Lock does.
const routingPartners = `FROM routers x WHERE x.id <> r.id AND (x.id = r.pair_id OR x.pair_id = r.id)`

var (
	routingPairUpdating = strings.ReplaceAll(routingUpdating, "r.", "x.")

	// routingLockPair is the router at the other side of an open lock: the one
	// that holds r up, or else the one that waits for r.
	routingLockPair = `(SELECT x.id ` + routingPartners + ` AND (` + routingPairUpdating + ` OR ` + routingUpdating + `) ORDER BY ` + routingPairUpdating + ` DESC, x.id LIMIT 1)`

	// routingHoldsUp is true while the lock of r keeps another router from its
	// updates.
	routingHoldsUp = `(` + routingUpdating + ` AND EXISTS (SELECT 1 ` + routingPartners + ` AND x.paused = 0 AND x.software IN ('bird2','bird3')))`
)

// routingPhase is one word per router, most urgent first, whether or not it is
// paused. A failure counts until the next run begins. A run normally takes
// seconds, and a router that has not confirmed for a day has stopped asking,
// unless it has to wait for its partner.
var routingPhase = `CASE WHEN r.kind = 'other' OR r.software NOT IN ('bird2','bird3') THEN 'manual'
	WHEN r.last_error IS NOT NULL AND NOT (` + routingUpdating + ` AND r.update_started_at > coalesce(r.last_error_at, r.update_started_at)) THEN 'failed'
	WHEN ` + routingUpdating + ` AND r.update_started_at < strftime('%Y-%m-%dT%H:%M:%fZ','now','-15 minutes') THEN 'stuck' WHEN ` + routingUpdating + ` THEN 'updating'
	WHEN r.updated_at IS NULL THEN iif(EXISTS (SELECT 1 FROM router_configs c WHERE c.router_id = r.id), 'fetched', 'never') WHEN ` + routingOlder + ` THEN 'older'
	WHEN EXISTS (SELECT 1 ` + routingPartners + ` AND ` + routingPairUpdating + `) THEN 'waiting' WHEN r.updated_at < strftime('%Y-%m-%dT%H:%M:%fZ','now','-1 day') THEN 'stale' ELSE 'current' END`

// routingState is what every page says about a router.
var routingState = `CASE WHEN r.paused = 1 THEN 'paused' ELSE ` + routingPhase + ` END`

var routingRouterSelect = `SELECT r.id, r.handle, r.name, r.short_name, r.vlan_id, r.family, r.kind, r.asn, r.router_id, r.peering_ip, r.software, coalesce(r.software_version,''), coalesce(r.os,''),
	coalesce(r.os_version,''), coalesce(r.mgmt_host,''), coalesce(r.looking_glass_url,''), r.looking_glass_access, r.quarantine, r.large_communities, r.rpki, r.pass_well_known, r.skip_md5, r.pair_id,
	v.name, coalesce(o.handle,''), ` + routingState + `, r.paused, coalesce(r.pause_reason,''), coalesce(r.paused_at,''), coalesce(r.update_started_at,''), coalesce(r.updated_at,''),
	CASE WHEN ` + routingUpdating + ` THEN coalesce(r.lock_by,'') ELSE '' END, l.id, coalesce(l.handle,''), ` + routingOlder + `, coalesce(r.last_error,''), coalesce(r.last_error_stage,''), coalesce(r.last_error_at,''), r.version,
	(SELECT json_group_array(json_object('port', p.id, 'label', 'AS' || m.asn || ' ' || m.display_name) ORDER BY m.asn, p.id) FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id
		WHERE pv.vlan_id = r.vlan_id AND r.software IN ('bird2','bird3') AND r.skip_md5 = 0 AND (r.kind = 'collector' OR r.kind = 'server' AND pv.rs_client = 1 OR r.kind = 'as112' AND pv.as112_client = 1)
			AND (r.family = 4 AND pv.ipv4_enabled = 1 AND ` + portsKeyTooLong("pv.ipv4_md5_enc") + ` OR r.family = 6 AND pv.ipv6_enabled = 1 AND ` + portsKeyTooLong("pv.ipv6_md5_enc") + `)
			AND m.asn <> r.asn AND m.kind <> 'associate' AND m.status <> 'suspended' AND (m.joined_on IS NULL OR m.joined_on <= ` + settings.Today + `) AND (m.left_on IS NULL OR m.left_on >= ` + settings.Today + `)
			AND EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = iif(r.quarantine, 'quarantine', 'connected')))`

var routingRouterFrom = ` FROM routers r JOIN vlans v ON v.id = r.vlan_id LEFT JOIN routers o ON o.id = r.pair_id LEFT JOIN routers l ON l.id = ` + routingLockPair + ` `

func (x *routingRouter) scan(row interface{ Scan(...any) error }) error {
	var keys string
	err := row.Scan(&x.ID, &x.Handle, &x.Name, &x.ShortName, &x.VLANID, &x.Family, &x.Kind, &x.ASN, &x.RouterID, &x.PeeringIP, &x.Software, &x.SoftwareVersion, &x.OS,
		&x.OSVersion, &x.MgmtHost, &x.LGURL, &x.LGAccess, &x.Quarantine, &x.LargeCommunities, &x.RPKI, &x.PassWellKnown, &x.SkipMD5, &x.PairID,
		&x.VLAN, &x.Pair, &x.State, &x.Paused, &x.PauseReason, &x.PausedAt, &x.StartedAt, &x.UpdatedAt, &x.LockBy, &x.LockPairID, &x.LockPair, &x.Older, &x.Error, &x.ErrorStage, &x.ErrorAt, &x.Version, &keys)
	if err == nil && keys != "[]" {
		err = json.Unmarshal([]byte(keys), &x.LongKeys)
	}
	return err
}

func routingGetRouter(ctx context.Context, q routingQuerier, id int64) (x routingRouter, err error) {
	err = x.scan(q.QueryRowContext(ctx, routingRouterSelect+routingRouterFrom+`WHERE r.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Router")
	}
	return x, err
}

var (
	routingHandle  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)
	routingVersion = regexp.MustCompile(`^(\d{1,3})\.(\d{1,3})(?:\.\d{1,3})?$`)
)

// validate checks what can be judged without the database. at prefixes field
// names when several routers are sent at once.
func (x *routingRouter) validate(c check, at string) {
	x.Handle = strings.ToLower(strings.TrimSpace(x.Handle))
	if c.text(at+"handle", &x.Handle, true, 60); c[at+"handle"] == "" && !routingHandle.MatchString(x.Handle) {
		c[at+"handle"] = "handle"
	}
	c.line(at+"name", &x.Name, true, 255)
	c.line(at+"shortName", &x.ShortName, true, 30)
	c.line(at+"mgmtHost", &x.MgmtHost, false, 255)
	c.line("os", &x.OS, false, 255)
	c.line("osVersion", &x.OSVersion, false, 255)
	if x.Family != 4 && x.Family != 6 {
		c[at+"family"] = "choice"
	} else {
		routingAddress(c, at+"peeringIp", &x.PeeringIP, x.Family)
	}
	routingAddress(c, at+"routerId", &x.RouterID, 4) // a dotted number, for IPv6 routers too
	if c[at+"routerId"] == "family" {
		c[at+"routerId"] = "address"
	}
	if x.ASN < 1 || x.ASN > 4294967295 {
		c["asn"] = "asn"
	}
	routingOneOf(c, "kind", x.Kind, "server", "collector", "as112", "other")
	routingOneOf(c, "software", x.Software, "bird1", "bird2", "bird3", "quagga", "frr", "openbgpd", "cisco", "other")
	if x.LGAccess == "" {
		x.LGAccess = "operator"
	}
	routingOneOf(c, "lookingGlassAccess", x.LGAccess, "public", "viewer", "manager", "operator")
	c.line("softwareVersion", &x.SoftwareVersion, false, 255)
	if major := map[string]int{"bird2": 2, "bird3": 3}[x.Software]; major != 0 && x.SoftwareVersion != "" && c["softwareVersion"] == "" {
		m := routingVersion.FindStringSubmatch(x.SoftwareVersion)
		if m == nil || m[1] != strconv.Itoa(major) {
			c["softwareVersion"] = "version"
		} else if minor, _ := strconv.Atoi(m[2]); major == 2 && minor < 14 {
			c["softwareVersion"] = "version_old"
		}
	}
	x.LGURL = strings.TrimRight(strings.TrimSpace(x.LGURL), "/")
	if c.text(at+"lookingGlassUrl", &x.LGURL, false, 255); x.LGURL != "" && c[at+"lookingGlassUrl"] == "" {
		u, err := url.Parse(x.LGURL)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			c[at+"lookingGlassUrl"] = "url"
		}
	}
	if x.Quarantine && x.Kind == "as112" {
		c["quarantine"] = "choice"
	}
}

// place checks the router against its VLAN and the settings. Values that did
// not change are left alone, so an old record can still be edited.
func (x *routingRouter) place(ctx context.Context, tx *sql.Tx, c check, at string, old *routingRouter) error {
	var private bool
	err := tx.QueryRowContext(ctx, `SELECT private FROM vlans WHERE id = ?`, x.VLANID).Scan(&private)
	if errors.Is(err, sql.ErrNoRows) {
		c["vlanId"] = "missing"
		return nil
	}
	if err != nil {
		return err
	}
	if private && (old == nil || old.VLANID != x.VLANID) {
		c["vlanId"] = "private"
	}
	if x.RPKI && (old == nil || !old.RPKI) {
		set, err := routingLoadSettings(ctx, tx)
		if err != nil {
			return err
		}
		if len(set.RTR) == 0 {
			c["rpki"] = "no_rtr"
		}
	}
	if old != nil && old.VLANID == x.VLANID && old.PeeringIP == x.PeeringIP || c[at+"peeringIp"] != "" {
		return nil
	}
	ip, err := netip.ParseAddr(x.PeeringIP)
	if err != nil {
		return nil // validate has reported it
	}
	var subnet string
	err = tx.QueryRowContext(ctx, `SELECT prefix FROM subnets WHERE vlan_id = ? AND family = ?`, x.VLANID, x.Family).Scan(&subnet)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if p, perr := netip.ParsePrefix(subnet); perr == nil && !p.Contains(ip) {
		c[at+"peeringIp"] = "outside_subnet"
	}
	var used bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM routers WHERE vlan_id = ? AND peering_ip = ? AND id <> ?)`, x.VLANID, x.PeeringIP, x.ID).Scan(&used); err != nil {
		return err
	}
	if used {
		c[at+"peeringIp"] = "taken"
	}
	return nil
}

func (x *routingRouter) store(ctx context.Context, tx *sql.Tx, at string) error {
	id := any(nil)
	if x.ID != 0 {
		id = x.ID
	}
	err := tx.QueryRowContext(ctx, `INSERT INTO routers (id, handle, name, short_name, vlan_id, family, kind, asn, router_id, peering_ip, software, software_version, os, os_version, mgmt_host, looking_glass_url, looking_glass_access,
			quarantine, large_communities, rpki, pass_well_known, skip_md5) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,nullif(?12,''),nullif(?13,''),nullif(?14,''),nullif(?15,''),nullif(?16,''),?17,?18,?19,?20,?21,?22)
		ON CONFLICT (id) DO UPDATE SET handle=?2, name=?3, short_name=?4, vlan_id=?5, family=?6, kind=?7, asn=?8, router_id=?9, peering_ip=?10, software=?11, software_version=nullif(?12,''), os=nullif(?13,''),
			os_version=nullif(?14,''), mgmt_host=nullif(?15,''), looking_glass_url=nullif(?16,''), looking_glass_access=?17, quarantine=?18, large_communities=?19, rpki=?20, pass_well_known=?21, skip_md5=?22 RETURNING id`,
		id, x.Handle, x.Name, x.ShortName, x.VLANID, x.Family, x.Kind, x.ASN, x.RouterID, x.PeeringIP, x.Software, x.SoftwareVersion, x.OS, x.OSVersion, x.MgmtHost, x.LGURL, x.LGAccess,
		x.Quarantine, x.LargeCommunities, x.RPKI, x.PassWellKnown, x.SkipMD5).Scan(&x.ID)
	return taken(err, "routers.handle", at+"handle")
}

// routingSetPair links two routers in both directions, so that neither may
// update while the other does. pair 0 removes the link. It never takes a
// router away from another pair.
func routingSetPair(ctx context.Context, tx *sql.Tx, id, pair int64) error {
	me, err := routingGetRouter(ctx, tx, id)
	if err != nil {
		return err
	}
	bad := func(code string) error { return httpx.Invalid(map[string]string{"pairId": code}) }
	if pair != 0 {
		other, err := routingGetRouter(ctx, tx, pair)
		var e *httpx.Error
		if errors.As(err, &e) {
			return bad("missing")
		}
		if err != nil {
			return err
		}
		if pair == id || other.VLANID != me.VLANID || other.Family != me.Family || other.Kind != me.Kind {
			return bad("pair_unlike")
		}
		var third bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM routers WHERE (id = ?1 AND pair_id <> ?2) OR (pair_id = ?1 AND id <> ?2))`, pair, id).Scan(&third); err != nil {
			return err
		}
		if third {
			return bad("pair_taken")
		}
	}
	type link struct {
		PairID *int64 `json:"pairId"`
	}
	rs, err := tx.QueryContext(ctx, `SELECT id, name, pair_id FROM routers WHERE id <> ?1 AND (pair_id = ?1 OR id IN (SELECT pair_id FROM routers WHERE id = ?1) OR id = ?2)`, id, pair)
	type side struct {
		id   int64
		name string
		old  *int64
	}
	sides, err := collect(rs, err, func(rs *sql.Rows, s *side) error { return rs.Scan(&s.id, &s.name, &s.old) })
	if err != nil {
		return err
	}
	same := func(v *int64, want int64) bool { return v != nil && *v == want }
	if len(sides) == 0 && me.PairID == nil || len(sides) == 1 && same(me.PairID, pair) && same(sides[0].old, id) {
		return nil // so that a save of one router does not count as a change of the other
	}
	if _, err := tx.ExecContext(ctx, `UPDATE routers SET pair_id = NULL WHERE id = ?1 OR pair_id = ?1 OR id = ?2`, id, pair); err != nil {
		return err
	}
	if pair != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE routers SET pair_id = CASE id WHEN ?1 THEN ?2 ELSE ?1 END WHERE id IN (?1, ?2)`, id, pair); err != nil {
			return err
		}
	}
	for _, s := range sides {
		var now *int64
		if s.id == pair {
			now = &id
		}
		if (s.old == nil) == (now == nil) && (now == nil || *s.old == *now) {
			continue
		}
		if err := audit(ctx, tx, "update", "router", s.id, 0, s.name, link{s.old}, link{now}); err != nil {
			return err
		}
	}
	return nil
}

func (a *API) routingRouters(r chi.Router) {
	handle(r, "GET", "/routers", func(w http.ResponseWriter, r *http.Request) error {
		q := parseList(r, map[string]string{"name": "r.name", "handle": "r.handle", "vlan": "v.name, r.name", "family": "r.family, r.name", "kind": "r.kind, r.name", "asn": "r.asn, r.name", "updatedAt": "r.updated_at"}, "name")
		v := r.URL.Query()
		where := routingRouterFrom + `WHERE (r.name LIKE ?1 ESCAPE '\' OR r.handle LIKE ?1 ESCAPE '\' OR r.peering_ip LIKE ?1 ESCAPE '\' OR v.name LIKE ?1 ESCAPE '\')
			AND (?2 = 0 OR r.vlan_id = ?2) AND (?3 = '' OR r.kind = ?3) AND (?4 = '' OR ` + routingState + ` = ?4) AND (?5 = 0 OR r.family = ?5)`
		args := []any{q.Search, routingNumber(r, "vlan"), v.Get("kind"), v.Get("state"), routingNumber(r, "family")}
		page := Page[routingRouter]{}
		if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+where, args...).Scan(&page.Total); err != nil {
			return err
		}
		rs, err := a.DB.QueryContext(r.Context(), routingRouterSelect+where+` ORDER BY `+q.Order+`, r.id LIMIT ?6 OFFSET ?7`, append(args, q.Limit, q.Offset)...)
		if page.Items, err = collect(rs, err, func(rs *sql.Rows, x *routingRouter) error { return x.scan(rs) }); err != nil {
			return err
		}
		return httpx.JSON(w, 200, page)
	})
	handle(r, "GET", "/routers/options", a.routingOptions)
	handle(r, "GET", "/routers/live", a.routingLive)
	handle(r, "GET", "/routers/update-script", func(w http.ResponseWriter, _ *http.Request) error {
		return httpx.JSON(w, 200, map[string]string{"text": routerops.Script})
	})
	handle(r, "GET", "/routers/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		x, err := routingGetRouter(r.Context(), a.DB, id)
		if err != nil {
			return err
		}
		own, err := a.templatesOfRouter(r.Context(), x)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, struct {
			routingRouter
			OwnLines []templateOwnLines `json:"ownLines"`
		}{x, own})
	})
	handle(r, "GET", "/routers/{id}/config", a.routingConfig)
	handle(r, "POST", "/routers", func(w http.ResponseWriter, r *http.Request) error { return a.routingSaveRouter(w, r, 0) })
	handle(r, "POST", "/routers/set", a.routingCreateSet)
	handle(r, "PUT", "/routers/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.routingSaveRouter(w, r, id)
	})
	handle(r, "DELETE", "/routers/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		ctx := r.Context()
		err = a.tx(ctx, func(tx *sql.Tx) error {
			old, err := routingGetRouter(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := refuseIfUsed(ctx, tx, id, `SELECT 'template', id, name FROM templates WHERE router_id = ?`); err != nil {
				return err
			}
			if err := routingSetPair(ctx, tx, id, 0); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM routers WHERE id = ?`, id); err != nil {
				return err
			}
			return audit(ctx, tx, "delete", "router", id, 0, old.Name, old, nil)
		})
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	handle(r, "POST", "/routers/{id}/pause", func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Reason string `json:"reason"`
		}
		if err := httpx.Decode(w, r, &in); err != nil {
			return err
		}
		c := check{}
		if c.line("reason", &in.Reason, true, 255); len(c) > 0 {
			return c.err()
		}
		return a.routingAct(w, r, "pause", `UPDATE routers SET paused = 1, pause_reason = ?2, paused_at = ?3 WHERE id = ?1`, in.Reason, time.Now().UTC().Format(routingStamp))
	})
	handle(r, "POST", "/routers/{id}/resume", func(w http.ResponseWriter, r *http.Request) error {
		return a.routingAct(w, r, "resume", `UPDATE routers SET paused = 0, pause_reason = NULL, paused_at = NULL WHERE id = ?1`)
	})
	// The lock never expires by itself; this is how an operator lets a router
	// and its pair go on after looking at the problem.
	handle(r, "POST", "/routers/{id}/unlock", func(w http.ResponseWriter, r *http.Request) error {
		return a.routingAct(w, r, "unlock", `UPDATE routers SET update_started_at = updated_at, lock_by = NULL, last_error = NULL, last_error_at = NULL, last_error_stage = NULL WHERE id = ?1`)
	})
}

func (a *API) routingAct(w http.ResponseWriter, r *http.Request, action, query string, args ...any) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out routingRouter
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := routingGetRouter(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, query, append([]any{id}, args...)...); err != nil {
			return err
		}
		if out, err = routingGetRouter(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "router", id, 0, out.Name, old, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) routingSaveRouter(w http.ResponseWriter, r *http.Request, id int64) error {
	var in routingRouter
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	in.ID = id
	c := check{}
	in.validate(c, "")
	ctx := r.Context()
	var out routingRouter
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var old *routingRouter
		var before any
		var was routingRouter
		known := check{}
		action := "create"
		if id != 0 {
			cur, err := routingGetRouter(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "router", id, in.Version, cur.Version, cur); err != nil {
				return err
			}
			old, before, action, was = &cur, cur, "update", cur
			was.validate(known, "")
		}
		if err := in.place(ctx, tx, c, "", old); err != nil {
			return err
		}
		if err := c.keep(known, was, in); err != nil {
			return err
		}
		if err := in.store(ctx, tx, ""); err != nil {
			return err
		}
		var pair int64
		if in.PairID != nil {
			pair = *in.PairID
		}
		if err := routingSetPair(ctx, tx, in.ID, pair); err != nil {
			return err
		}
		var err error
		if out, err = routingGetRouter(ctx, tx, in.ID); err != nil {
			return err
		}
		return audit(ctx, tx, action, "router", out.ID, 0, out.Name, before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// routingSet describes one service on one VLAN: one or two servers, each with
// an IPv4 router, an IPv6 router or both.
type routingSet struct {
	VLANID           int64           `json:"vlanId"`
	Kind             string          `json:"kind"`
	ASN              int64           `json:"asn"`
	Software         string          `json:"software"`
	SoftwareVersion  string          `json:"softwareVersion"`
	LGAccess         string          `json:"lookingGlassAccess"`
	Quarantine       bool            `json:"quarantine"`
	LargeCommunities bool            `json:"largeCommunities"`
	RPKI             bool            `json:"rpki"`
	PassWellKnown    bool            `json:"passWellKnown"`
	SkipMD5          bool            `json:"skipMd5"`
	Routers          []routingSetRow `json:"routers"`
}

type routingSetRow struct {
	Server    int    `json:"server"` // 1 or 2
	Family    int    `json:"family"`
	Handle    string `json:"handle"`
	Name      string `json:"name"`
	ShortName string `json:"shortName"`
	RouterID  string `json:"routerId"`
	PeeringIP string `json:"peeringIp"`
	MgmtHost  string `json:"mgmtHost"`
	LGURL     string `json:"lookingGlassUrl"`
}

// routingCreateSet stores all routers and their pairs, or nothing.
func (a *API) routingCreateSet(w http.ResponseWriter, r *http.Request) error {
	var in routingSet
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	if len(in.Routers) < 1 || len(in.Routers) > 4 {
		c["routers"] = "choice"
		return c.err()
	}
	seen := map[[2]int]bool{}
	routers := make([]routingRouter, len(in.Routers))
	for i, x := range in.Routers {
		at := fmt.Sprintf("routers.%d.", i)
		if spot := [2]int{x.Server, x.Family}; x.Server < 1 || x.Server > 2 || seen[spot] {
			c[at+"server"] = "choice"
		} else {
			seen[spot] = true
		}
		routers[i] = routingRouter{Handle: x.Handle, Name: x.Name, ShortName: x.ShortName, Family: x.Family, RouterID: x.RouterID, PeeringIP: x.PeeringIP, MgmtHost: x.MgmtHost, LGURL: x.LGURL,
			VLANID: in.VLANID, Kind: in.Kind, ASN: in.ASN, Software: in.Software, SoftwareVersion: in.SoftwareVersion, LGAccess: in.LGAccess, Quarantine: in.Quarantine,
			LargeCommunities: in.LargeCommunities, RPKI: in.RPKI, PassWellKnown: in.PassWellKnown, SkipMD5: in.SkipMD5}
		routers[i].validate(c, at)
	}
	ctx := r.Context()
	out := []routingRouter{}
	err := a.tx(ctx, func(tx *sql.Tx) error {
		// Report every bad field of the whole set before storing anything.
		for i := range routers {
			if err := routers[i].place(ctx, tx, c, fmt.Sprintf("routers.%d.", i), nil); err != nil {
				return err
			}
			for j := range i {
				if routers[i].PeeringIP != "" && routers[i].PeeringIP == routers[j].PeeringIP {
					c[fmt.Sprintf("routers.%d.peeringIp", i)] = "taken"
				}
			}
		}
		if err := c.err(); err != nil {
			return err
		}
		for i := range routers {
			if err := routers[i].store(ctx, tx, fmt.Sprintf("routers.%d.", i)); err != nil {
				return err
			}
		}
		for i := range routers {
			for j := range i {
				if in.Routers[i].Family == in.Routers[j].Family {
					if _, err := tx.ExecContext(ctx, `UPDATE routers SET pair_id = CASE id WHEN ?1 THEN ?2 ELSE ?1 END WHERE id IN (?1, ?2)`, routers[i].ID, routers[j].ID); err != nil {
						return err
					}
				}
			}
		}
		for _, x := range routers {
			made, err := routingGetRouter(ctx, tx, x.ID)
			if err != nil {
				return err
			}
			if err := audit(ctx, tx, "create", "router", made.ID, 0, made.Name, nil, made); err != nil {
				return err
			}
			out = append(out, made)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"items": out})
}

// routingOptions is what the router forms offer.
func (a *API) routingOptions(w http.ResponseWriter, r *http.Request) error {
	type vlan struct {
		ID             int64  `json:"id"`
		Name           string `json:"name"`
		ConfigName     string `json:"configName"`
		Infrastructure string `json:"infrastructure"`
		Subnet4        string `json:"subnet4"`
		Subnet6        string `json:"subnet6"`
	}
	ctx := r.Context()
	rs, err := a.DB.QueryContext(ctx, `SELECT v.id, v.name, v.config_name, i.name, coalesce((SELECT prefix FROM subnets WHERE vlan_id = v.id AND family = 4), ''), coalesce((SELECT prefix FROM subnets WHERE vlan_id = v.id AND family = 6), '')
		FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id WHERE v.private = 0 ORDER BY i.is_primary DESC, i.name, v.name, v.id`)
	vlans, err := collect(rs, err, func(rs *sql.Rows, v *vlan) error {
		return rs.Scan(&v.ID, &v.Name, &v.ConfigName, &v.Infrastructure, &v.Subnet4, &v.Subnet6)
	})
	if err != nil {
		return err
	}
	type router struct {
		ID     int64  `json:"id"`
		Handle string `json:"handle"`
		VLANID int64  `json:"vlanId"`
		Family int    `json:"family"`
		Kind   string `json:"kind"`
		ASN    int64  `json:"asn"`
		PairID *int64 `json:"pairId"`
	}
	rs, err = a.DB.QueryContext(ctx, `SELECT id, handle, vlan_id, family, kind, asn, pair_id FROM routers ORDER BY handle`)
	routers, err := collect(rs, err, func(rs *sql.Rows, x *router) error {
		return rs.Scan(&x.ID, &x.Handle, &x.VLANID, &x.Family, &x.Kind, &x.ASN, &x.PairID)
	})
	if err != nil {
		return err
	}
	set, err := routingLoadSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"vlans": vlans, "routers": routers, "rtrConfigured": len(set.RTR) > 0})
}

// routingConfig shows what the router would get now and how that differs from
// the config it last confirmed. Looking at it changes nothing.
func (a *API) routingConfig(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	x, err := routingGetRouter(ctx, a.DB, id)
	if err != nil {
		return err
	}
	text, err := routerconf.Load(ctx, a.DB, a.Box, x.Handle, time.Now())
	if err != nil {
		// These messages name the record at fault and hold no passwords.
		return &httpx.Error{Status: 422, Code: "config_invalid", Message: "No configuration can be generated for this router", Details: map[string]string{"detail": err.Error()}}
	}
	type applied struct {
		FetchedAt string `json:"fetchedAt"`
		AppliedAt string `json:"appliedAt"`
	}
	out := struct {
		Text     string          `json:"text"`
		Sessions int             `json:"sessions"`
		Applied  *applied        `json:"applied"`
		Pending  *applied        `json:"pending"` // fetched later, never confirmed
		Same     bool            `json:"same"`    // the router would skip its reload
		Diff     *routerops.Diff `json:"diff"`
		Joined   []string        `json:"joined"` // sessions that the change adds
		Left     []string        `json:"left"`
		Lost     bool            `json:"historyUnreadable"`
	}{Text: routerops.Mask(text), Joined: []string{}, Left: []string{}}
	now := routerops.Sessions(text)
	out.Sessions = len(now)
	last, err := routerops.Applied(ctx, a.DB, a.Box, id)
	if err != nil {
		// The secret key was changed. The new config is still worth showing.
		out.Lost = true
	} else if last != nil {
		out.Applied = &applied{last.FetchedAt, last.AppliedAt}
		d := routerops.Compare(last.Body, text)
		out.Diff, out.Same = &d, routerops.Same(last.Body, text)
		then := routerops.Sessions(last.Body)
		for _, name := range routingKeys(now) {
			if _, had := then[name]; !had {
				out.Joined = append(out.Joined, now[name])
			}
		}
		for _, name := range routingKeys(then) {
			if _, has := now[name]; !has {
				out.Left = append(out.Left, then[name])
			}
		}
	}
	if newest, err := routerops.Latest(ctx, a.DB, a.Box, id); err == nil && newest != nil && newest.AppliedAt == "" {
		out.Pending = &applied{FetchedAt: newest.FetchedAt}
	}
	return httpx.JSON(w, 200, out)
}

// routingLive asks every router that has a looking glass how it is doing.
func (a *API) routingLive(w http.ResponseWriter, r *http.Request) error {
	type live struct {
		ID           int64  `json:"id"`
		Error        string `json:"error"` // a code; empty when the router answered
		Detail       string `json:"detail"`
		Version      string `json:"version"`
		APIVersion   string `json:"apiVersion"`
		LastReboot   string `json:"lastReboot"`
		LastReconfig string `json:"lastReconfig"`
		Sessions     int    `json:"sessions"`
		Up           int    `json:"up"`
	}
	ctx := r.Context()
	type target struct {
		id  int64
		url string
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT id, looking_glass_url FROM routers WHERE looking_glass_url <> '' ORDER BY id`)
	targets, err := collect(rs, err, func(rs *sql.Rows, t *target) error { return rs.Scan(&t.id, &t.url) })
	if err != nil {
		return err
	}
	out := make([]live, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Go(func() {
			out[i].ID = t.id
			st, err := routingLG.Status(ctx, t.url, false)
			if err == nil {
				out[i].Version, out[i].APIVersion, out[i].LastReboot, out[i].LastReconfig = st.Version, st.APIVersion, st.LastReboot, st.LastReconfig
				var list []birdseye.Session
				if list, _, err = routingLG.Sessions(ctx, t.url, false); err == nil {
					out[i].Sessions = len(list)
					for _, s := range list {
						if s.Up {
							out[i].Up++
						}
					}
				}
			}
			var e *birdseye.Error
			if errors.As(err, &e) {
				out[i].Error, out[i].Detail = e.Code, e.Detail
			} else if err != nil {
				out[i].Error = "unreachable"
			}
		})
	}
	wg.Wait()
	return httpx.JSON(w, 200, map[string]any{"items": out})
}
