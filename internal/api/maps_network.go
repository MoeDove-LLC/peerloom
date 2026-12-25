package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
	"peerloom/internal/traffic"
)

// NetworkMap is what the map of the exchange is drawn from: buildings, their
// switches, and the core links between them with what they carry now.
type NetworkMap struct {
	Facilities []MapFacility `json:"facilities"`
	Switches   []MapSwitch   `json:"switches"`
	Links      []MapLink     `json:"links"`
	MapPlaces
	SwitchTraffic bool  `json:"switchTraffic"` // whether the reader may open that of a switch
	LastAt        int64 `json:"lastAt"`        // when the newest of the values is from, 0 for none
	Now           int64 `json:"now"`
}

type MapFacility struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	City string `json:"city"`
}

type MapSwitch struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	FacilityID int64  `json:"facilityId"`
}

// MapLink is a core link. A to B is what side A sends.
type MapLink struct {
	ID       int64         `json:"id"`
	Name     string        `json:"name"`
	A        int64         `json:"a"` // switches
	B        int64         `json:"b"`
	State    string        `json:"state"`    // up, partly, down, unknown or off
	Links    int           `json:"links"`    // that are switched on
	Down     int           `json:"down"`     // of these, as one of the switches reports
	Capacity trafficNumber `json:"capacity"` // bit/s of those that are not down
	Full     trafficNumber `json:"full"`     // of all of them
	AToB     trafficNumber `json:"aToB"`     // bit/s now, null when nothing was measured
	BToA     trafficNumber `json:"bToA"`
	UseAToB  trafficNumber `json:"useAToB"` // percent of the capacity
	UseBToA  trafficNumber `json:"useBToA"`
}

// MapPlace is where the middle of a switch stands on the map. A switch without
// one finds its place by itself.
type MapPlace struct {
	ID int64 `json:"id"` // of the switch
	X  int   `json:"x"`
	Y  int   `json:"y"`
}

// MapPlaces are saved together as one setting.
type MapPlaces struct {
	Places  []MapPlace `json:"places"`
	Version int64      `json:"version,omitempty"` // see fresh; not stored
}

const (
	mapSetting = "map"
	mapReach   = 50_000 // how far from the middle something can stand
)

func (a *API) mapsRoutes(operator, public chi.Router) {
	handle(public.With(a.needs(fnMap)), "GET", "/maps/network", a.mapNetwork)
	handle(operator, "PUT", "/maps/network", a.mapSavePlaces)

	handle(public, "GET", "/maps", a.mapMenu)
	handle(public, "GET", "/maps/{id}/frame", a.mapFrame)
	handle(operator, "GET", "/external-maps", a.mapList)
	handle(operator, "POST", "/external-maps", func(w http.ResponseWriter, r *http.Request) error { return a.mapSave(w, r, 0) })
	handle(operator, "PUT", "/external-maps/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.mapSave(w, r, id)
	})
	handle(operator, "DELETE", "/external-maps/{id}", a.mapDelete)
	handle(operator, "POST", "/external-maps/{id}/move", a.mapMove)
}

func mapLoadPlaces(ctx context.Context, q rowQuerier) (out MapPlaces, err error) {
	var raw string
	if err = q.QueryRowContext(ctx, `SELECT coalesce((SELECT value FROM settings WHERE key = ?), '{}')`, mapSetting).Scan(&raw); err == nil {
		err = json.Unmarshal([]byte(raw), &out)
	}
	if err == nil {
		out.Places = append([]MapPlace{}, out.Places...) // never null
		out.Version, err = settingVersion(ctx, q, mapSetting)
	}
	return out, err
}

func (a *API) mapNetwork(w http.ResponseWriter, r *http.Request) error {
	ctx, p := r.Context(), platformUser(r)
	var audience trafficAudience
	if err := settings.Read(ctx, a.DB, "traffic", &audience); err != nil {
		return err
	}
	if !audience.open(p, traffic.CoreA) { // needs has turned away everybody but visitors who could sign in
		return identity.ErrSignedOut
	}
	now := platformNow()
	out := NetworkMap{SwitchTraffic: audience.open(p, traffic.Switch), Now: now.Unix()}
	var err error
	if out.MapPlaces, err = mapLoadPlaces(ctx, a.DB); err != nil {
		return err
	}
	if out.Links, out.LastAt, err = a.mapLinks(ctx, p != nil && p.Role == identity.Operator, now); err != nil {
		return err
	}
	joined := map[int64]bool{}
	for _, l := range out.Links {
		joined[l.A], joined[l.B] = true, true
	}
	// A switch out of service stays as long as a link leads to it.
	used := map[int64]bool{}
	rs, err := a.DB.QueryContext(ctx, `SELECT s.id, s.name, r.facility_id, s.active FROM switches s JOIN racks r ON r.id = s.rack_id ORDER BY s.name COLLATE NOCASE`)
	out.Switches = []MapSwitch{}
	if _, err = collect(rs, err, func(rs *sql.Rows, s *MapSwitch) error {
		var active bool
		err := rs.Scan(&s.ID, &s.Name, &s.FacilityID, &active)
		if active || joined[s.ID] {
			out.Switches, used[s.FacilityID] = append(out.Switches, *s), true
		}
		return err
	}); err != nil {
		return err
	}
	rs, err = a.DB.QueryContext(ctx, `SELECT id, name, coalesce(city,'') FROM facilities ORDER BY name COLLATE NOCASE, id`)
	if out.Facilities, err = collect(rs, err, func(rs *sql.Rows, f *MapFacility) error { return rs.Scan(&f.ID, &f.Name, &f.City) }); err != nil {
		return err
	}
	out.Facilities = slices.DeleteFunc(out.Facilities, func(f MapFacility) bool { return !used[f.ID] })
	return httpx.JSON(w, 200, out)
}

// mapLinks reads the core links with their newest five minutes. Those that are
// switched off are for operators, as in the choice of the traffic page.
func (a *API) mapLinks(ctx context.Context, all bool, now time.Time) ([]MapLink, int64, error) {
	type row struct {
		MapLink
		enabled, on bool
		upA, upB    sql.NullBool
		mbps        int64
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT b.id, b.graph_title, b.enabled, sa.switch_id, sb.switch_id, c.enabled, sa.oper_state = 1, sb.oper_state = 1,
			coalesce(nullif(sa.speed_mbps,0), nullif(sb.speed_mbps,0), la.speed_mbps, lb.speed_mbps, 0)
		FROM core_bundles b JOIN core_links c ON c.bundle_id = b.id JOIN port_links la ON la.id = c.link_a_id JOIN port_links lb ON lb.id = c.link_b_id
			JOIN switch_ports sa ON sa.id = la.switch_port_id JOIN switch_ports sb ON sb.id = lb.switch_port_id
		WHERE b.enabled = 1 OR ? ORDER BY b.graph_title COLLATE NOCASE, b.id, c.id`, all)
	rows, err := collect(rs, err, func(rs *sql.Rows, x *row) error {
		return rs.Scan(&x.ID, &x.Name, &x.enabled, &x.A, &x.B, &x.on, &x.upA, &x.upB, &x.mbps)
	})
	if err != nil {
		return nil, 0, err
	}
	out, up, off := []MapLink{}, 0, trafficNumber(0)
	for i, x := range rows {
		if i == 0 || rows[i-1].ID != x.ID {
			out, up, off = append(out, x.MapLink), 0, 0
		}
		l, speed := &out[len(out)-1], trafficNumber(x.mbps*1e6)
		if x.enabled && x.on {
			l.Links++
			l.Full += speed
			if x.upA.Valid && !x.upA.Bool || x.upB.Valid && !x.upB.Bool {
				l.Down++
			} else {
				l.Capacity += speed
				if x.upA.Bool && x.upB.Bool {
					up++
				}
			}
		} else {
			off += speed
		}
		switch {
		case l.Links == 0:
			l.State, l.Full = "off", off
		case l.Down == l.Links:
			l.State = "down"
		case l.Down > 0:
			l.State = "partly"
		case up == l.Links:
			l.State = "up"
		default:
			l.State = "unknown"
		}
	}
	// Both ends count the same traffic. Side A speaks for both unless it is silent.
	a1, err := a.Traffic.Current(ctx, traffic.CoreA, traffic.Bits, now, trafficStale*time.Second)
	if err != nil {
		return nil, 0, err
	}
	b1, err := a.Traffic.Current(ctx, traffic.CoreB, traffic.Bits, now, trafficStale*time.Second)
	if err != nil {
		return nil, 0, err
	}
	last := int64(0)
	for i := range out {
		l, nan := &out[i], math.NaN()
		sent, received := nan, nan // seen from A
		if p, ok := a1[traffic.Subject{Kind: traffic.CoreA, Ref: l.ID}]; ok {
			sent, received, last = p.Out, p.In, max(last, p.Time)
		}
		if p, ok := b1[traffic.Subject{Kind: traffic.CoreB, Ref: l.ID}]; ok {
			if math.IsNaN(sent) {
				sent = p.In
			}
			if math.IsNaN(received) {
				received = p.Out
			}
			last = max(last, p.Time)
		}
		use := func(rate float64) trafficNumber {
			if l.Capacity <= 0 {
				return trafficNumber(nan)
			}
			return trafficNumber(math.Round(1000*rate/float64(l.Capacity)) / 10)
		}
		l.AToB, l.BToA, l.UseAToB, l.UseBToA = trafficNumber(sent), trafficNumber(received), use(sent), use(received)
	}
	return out, last, nil
}

// mapSavePlaces stores where the switches stand. An empty list gives all of them
// back to the automatic arrangement.
func (a *API) mapSavePlaces(w http.ResponseWriter, r *http.Request) error {
	var in, out MapPlaces
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	bad := check{}
	for _, p := range in.Places {
		if max(p.X, p.Y) > mapReach || min(p.X, p.Y) < -mapReach {
			bad["places"] = "range"
		}
	}
	slices.SortStableFunc(in.Places, func(x, y MapPlace) int { return cmp.Compare(x.ID, y.ID) })
	in.Places = slices.CompactFunc(in.Places, func(x, y MapPlace) bool { return x.ID == y.ID })
	ctx := r.Context()
	err := a.tx(ctx, func(tx *sql.Tx) error {
		before, err := mapLoadPlaces(ctx, tx)
		if err != nil {
			return err
		}
		if err := freshSetting(ctx, tx, in.Version, before, mapSetting); err != nil {
			return err
		}
		if err := bad.err(); err != nil {
			return err
		}
		// A switch may have gone while somebody moved it around.
		known, err := traffic.ResolveAll(ctx, tx, traffic.Switch)
		if err != nil {
			return err
		}
		out.Places = slices.DeleteFunc(append([]MapPlace{}, in.Places...), func(p MapPlace) bool { _, ok := known[p.ID]; return !ok })
		b, err := json.Marshal(out)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_by) VALUES (?1,?2,?3) ON CONFLICT (key) DO UPDATE SET value = ?2, updated_by = ?3, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE value IS NOT ?2`,
			mapSetting, string(b), identity.From(ctx).UserID); err != nil {
			return err
		}
		if out.Version, err = settingVersion(ctx, tx, mapSetting); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "network_map", 0, 0, "", nil, nil)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}
