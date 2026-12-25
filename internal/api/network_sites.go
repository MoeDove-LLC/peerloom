package api

import (
	"context"
	"database/sql"
	"net/http"

	"peerloom/internal/httpx"
)

// Infrastructure is one peering platform. It owns switches and VLANs.
type Infrastructure struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	ShortName   string `json:"shortName"`
	Primary     bool   `json:"primary"` // exactly one when any exists
	Country     string `json:"country"`
	PeeringDBID *int64 `json:"peeringdbId"`
	IXFID       *int64 `json:"ixfId"`
	HideFromIXF bool   `json:"hideFromIxf"`
	Notes       string `json:"notes"`
	Switches    int    `json:"switches"` // read only
	VLANs       int    `json:"vlans"`    // read only
	Version     int64  `json:"version"`  // see fresh
}

var networkInfrastructures = networkResource[Infrastructure]{
	path: "/infrastructures", entity: "infrastructure",
	from: `SELECT t.id, t.name, t.short_name, t.is_primary, coalesce(t.country,''), t.peeringdb_id, t.ixf_id, t.hide_from_ixf, coalesce(t.notes,''),
		(SELECT count(*) FROM switches WHERE infrastructure_id = t.id) AS switches, (SELECT count(*) FROM vlans WHERE infrastructure_id = t.id) AS vlans, t.version FROM infrastructures t`,
	sorts: map[string]string{"name": "t.name COLLATE NOCASE", "switches": "switches", "vlans": "vlans"}, sort: "name",
	search: `t.name LIKE ?1 ESCAPE '\' OR t.short_name LIKE ?1 ESCAPE '\'`,
	scan: func(rs *sql.Rows, i *Infrastructure) error {
		return rs.Scan(&i.ID, &i.Name, &i.ShortName, &i.Primary, &i.Country, &i.PeeringDBID, &i.IXFID, &i.HideFromIXF, &i.Notes, &i.Switches, &i.VLANs, &i.Version)
	},
	check: func(_ context.Context, _ *sql.Tx, i *Infrastructure, c check) error {
		c.line("name", &i.Name, true, 255)
		c.line("shortName", &i.ShortName, true, 255)
		c.country("country", &i.Country)
		if i.Country == "" {
			c["country"] = "required"
		}
		networkRange(c, "peeringdbId", i.PeeringDBID, 1, 1<<40)
		networkRange(c, "ixfId", i.IXFID, 1, 1<<40)
		c.text("notes", &i.Notes, false, 65535)
		return nil
	},
	save: func(ctx context.Context, tx *sql.Tx, id any, i *Infrastructure) (int64, error) {
		var others, primary int
		if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(is_primary),0) FROM infrastructures WHERE id IS NOT ?`, id).Scan(&others, &primary); err != nil {
			return 0, err
		}
		if !i.Primary && primary == 0 {
			if others > 0 {
				return 0, httpx.Invalid(map[string]string{"primary": "keep_primary"})
			}
			i.Primary = true // graphs and exports need one to start from
		}
		if i.Primary {
			if _, err := tx.ExecContext(ctx, `UPDATE infrastructures SET is_primary = 0 WHERE id IS NOT ?`, id); err != nil {
				return 0, err
			}
		}
		var out int64
		err := tx.QueryRowContext(ctx, `INSERT INTO infrastructures (id, name, short_name, is_primary, country, peeringdb_id, ixf_id, hide_from_ixf, notes) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9)
			ON CONFLICT (id) DO UPDATE SET name=?2, short_name=?3, is_primary=?4, country=?5, peeringdb_id=?6, ixf_id=?7, hide_from_ixf=?8, notes=?9 RETURNING id`,
			id, i.Name, i.ShortName, i.Primary, i.Country, i.PeeringDBID, i.IXFID, i.HideFromIXF, i.Notes).Scan(&out)
		return out, taken(taken(err, "infrastructures.name", "name"), "infrastructures.short_name", "shortName")
	},
	guard: func(ctx context.Context, tx *sql.Tx, i Infrastructure) error {
		if err := refuseIfUsed(ctx, tx, i.ID, `SELECT 'switch', id, name FROM switches WHERE infrastructure_id = ?`, `SELECT 'vlan', id, name FROM vlans WHERE infrastructure_id = ?`); err != nil {
			return err
		}
		var others int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM infrastructures WHERE id <> ?`, i.ID).Scan(&others); err != nil {
			return err
		}
		if i.Primary && others > 0 {
			return &httpx.Error{Status: 409, Code: "network_primary", Message: "Make another infrastructure the primary one first"}
		}
		return nil
	},
	remove: []string{`DELETE FROM infrastructures WHERE id = ?`},
	label:  func(i Infrastructure) (string, int64) { return i.Name, 0 }, version: func(i *Infrastructure) *int64 { return &i.Version },
}

// Rack holds switches, patch panels and other equipment.
type Rack struct {
	ID            int64  `json:"id"`
	FacilityID    int64  `json:"facilityId"`
	Facility      string `json:"facility"` // read only
	Name          string `json:"name"`
	ColoReference string `json:"coloReference"` // what the facility calls it
	Height        *int64 `json:"height"`        // units
	Kind          string `json:"kind"`
	CountsFrom    string `json:"countsFrom"` // where unit 1 is: top or bottom
	Notes         string `json:"notes"`
	Contents      int    `json:"contents"` // read only
	Version       int64  `json:"version"`  // see fresh
}

const networkRackContents = `SELECT 'switch' AS kind, id, name, rack_id, active FROM switches UNION ALL SELECT 'console_server', id, name, rack_id, active FROM console_servers
	UNION ALL SELECT 'patch_panel', id, name, rack_id, active FROM patch_panels UNION ALL SELECT 'equipment', id, name, rack_id, 1 FROM equipment`

var networkRacks = networkResource[Rack]{
	path: "/racks", entity: "rack",
	from: `SELECT t.id, t.facility_id, f.name AS facility, t.name, coalesce(t.colo_reference,''), t.height, coalesce(t.kind,''), coalesce(t.u_from,''), coalesce(t.notes,''),
		(SELECT count(*) FROM (` + networkRackContents + `) c WHERE c.rack_id = t.id) AS contents, t.version FROM racks t JOIN facilities f ON f.id = t.facility_id`,
	sorts:  map[string]string{"name": "t.name COLLATE network_natural", "facility": "f.name COLLATE NOCASE, t.name COLLATE network_natural", "contents": "contents"},
	sort:   "facility",
	search: `t.name LIKE ?1 ESCAPE '\' OR t.colo_reference LIKE ?1 ESCAPE '\' OR f.name LIKE ?1 ESCAPE '\'`,
	filter: map[string]string{"facility": "t.facility_id = ?"},
	scan: func(rs *sql.Rows, k *Rack) error {
		return rs.Scan(&k.ID, &k.FacilityID, &k.Facility, &k.Name, &k.ColoReference, &k.Height, &k.Kind, &k.CountsFrom, &k.Notes, &k.Contents, &k.Version)
	},
	check: func(ctx context.Context, tx *sql.Tx, k *Rack, c check) error {
		c.line("name", &k.Name, true, 255)
		c.line("coloReference", &k.ColoReference, false, 255)
		networkRange(c, "height", k.Height, 1, 100)
		c.line("kind", &k.Kind, false, 255)
		networkOneOf(c, "countsFrom", k.CountsFrom, true, "top", "bottom")
		c.text("notes", &k.Notes, false, 65535)
		return networkExists(ctx, tx, c, "facilityId", "facilities", k.FacilityID)
	},
	save: func(ctx context.Context, tx *sql.Tx, id any, k *Rack) (out int64, err error) {
		err = tx.QueryRowContext(ctx, `INSERT INTO racks (id, facility_id, name, colo_reference, height, kind, u_from, notes) VALUES (?1,?2,?3,?4,?5,?6,nullif(?7,''),?8)
			ON CONFLICT (id) DO UPDATE SET facility_id=?2, name=?3, colo_reference=?4, height=?5, kind=?6, u_from=nullif(?7,''), notes=?8 RETURNING id`,
			id, k.FacilityID, k.Name, k.ColoReference, k.Height, k.Kind, k.CountsFrom, k.Notes).Scan(&out)
		return out, taken(err, "racks.facility_id, racks.name", "name")
	},
	guard: func(ctx context.Context, tx *sql.Tx, k Rack) error {
		return refuseIfUsed(ctx, tx, k.ID, `SELECT kind, id, name FROM (`+networkRackContents+`) WHERE rack_id = ?`)
	},
	remove: []string{`DELETE FROM racks WHERE id = ?`},
	label:  func(k Rack) (string, int64) { return k.Name, 0 }, version: func(k *Rack) *int64 { return &k.Version },
}

func (a *API) networkRackContents(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if _, err := networkGet(r.Context(), a.DB, networkRacks, id); err != nil {
		return err
	}
	type item struct {
		Blocker
		Active bool `json:"active"`
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT kind, id, name, active FROM (`+networkRackContents+`) WHERE rack_id = ? ORDER BY kind, name COLLATE network_natural`, id)
	items, err := collect(rs, err, func(rs *sql.Rows, i *item) error { return rs.Scan(&i.Kind, &i.ID, &i.Label, &i.Active) })
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, Page[item]{items, len(items)})
}

// Vendor makes switches or console servers.
type Vendor struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"` // platform detection selects by this name
	ShortName string `json:"shortName"`
	LAGPrefix string `json:"lagPrefix"` // start of aggregate names; spaces at the end count
	InUse     int    `json:"inUse"`     // read only
	Version   int64  `json:"version"`   // see fresh
}

var networkVendors = networkResource[Vendor]{
	path: "/vendors", entity: "vendor",
	from: `SELECT t.id, t.name, coalesce(t.short_name,''), coalesce(t.lag_prefix,''),
		(SELECT count(*) FROM switches WHERE vendor_id = t.id) + (SELECT count(*) FROM console_servers WHERE vendor_id = t.id) AS in_use, t.version FROM vendors t`,
	sorts: map[string]string{"name": "t.name", "inUse": "in_use"}, sort: "name",
	search: `t.name LIKE ?1 ESCAPE '\' OR t.short_name LIKE ?1 ESCAPE '\'`,
	scan: func(rs *sql.Rows, v *Vendor) error {
		return rs.Scan(&v.ID, &v.Name, &v.ShortName, &v.LAGPrefix, &v.InUse, &v.Version)
	},
	check: func(_ context.Context, _ *sql.Tx, v *Vendor, c check) error {
		c.line("name", &v.Name, true, 255)
		c.line("shortName", &v.ShortName, true, 255)
		prefix := v.LAGPrefix // checked as a copy, because the check trims it
		if c.line("lagPrefix", &prefix, false, 64); prefix == "" {
			v.LAGPrefix = ""
		}
		return nil
	},
	save: func(ctx context.Context, tx *sql.Tx, id any, v *Vendor) (out int64, err error) {
		err = tx.QueryRowContext(ctx, `INSERT INTO vendors (id, name, short_name, lag_prefix) VALUES (?1,?2,?3,nullif(?4,'')) ON CONFLICT (id) DO UPDATE SET name=?2, short_name=?3, lag_prefix=nullif(?4,'') RETURNING id`,
			id, v.Name, v.ShortName, v.LAGPrefix).Scan(&out)
		return out, taken(err, "vendors.name", "name")
	},
	guard: func(ctx context.Context, tx *sql.Tx, v Vendor) error {
		return refuseIfUsed(ctx, tx, v.ID, `SELECT 'switch', id, name FROM switches WHERE vendor_id = ?`, `SELECT 'console_server', id, name FROM console_servers WHERE vendor_id = ?`)
	},
	remove: []string{`DELETE FROM vendors WHERE id = ?`},
	label:  func(v Vendor) (string, int64) { return v.Name, 0 }, version: func(v *Vendor) *int64 { return &v.Version },
}
