package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
)

// Facility is a building where the exchange has racks.
type Facility struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	ShortName   string `json:"shortName"`
	Tag         string `json:"tag"` // appears in generated configs and graph labels
	Address     string `json:"address"`
	City        string `json:"city"`
	Country     string `json:"country"`
	NOCPhone    string `json:"nocPhone"`
	NOCEmail    string `json:"nocEmail"`
	OfficePhone string `json:"officePhone"`
	OfficeEmail string `json:"officeEmail"`
	PeeringDBID *int64 `json:"peeringdbId"`
	Notes       string `json:"notes"`
	Racks       int    `json:"racks"`   // read only
	Version     int64  `json:"version"` // counts changes; a save names the one its form was opened with
}

func (f *Facility) check() check {
	c := check{}
	c.line("name", &f.Name, true, 255)
	c.line("shortName", &f.ShortName, true, 255)
	c.line("tag", &f.Tag, true, 255)
	c.line("address", &f.Address, false, 255)
	c.line("city", &f.City, true, 50)
	c.country("country", &f.Country)
	if f.Country == "" {
		c["country"] = "required"
	}
	c.line("nocPhone", &f.NOCPhone, false, 64)
	c.line("officePhone", &f.OfficePhone, false, 64)
	c.email("nocEmail", &f.NOCEmail)
	c.email("officeEmail", &f.OfficeEmail)
	c.text("notes", &f.Notes, false, 65535)
	return c
}

const facilityColumns = `f.id, f.name, f.short_name, f.tag, coalesce(f.address,''), coalesce(f.city,''), coalesce(f.country,''), coalesce(f.noc_phone,''), coalesce(f.noc_email,''),
	coalesce(f.office_phone,''), coalesce(f.office_email,''), f.peeringdb_id, coalesce(f.notes,''), (SELECT count(*) FROM racks WHERE facility_id = f.id), f.version`

func (f *Facility) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&f.ID, &f.Name, &f.ShortName, &f.Tag, &f.Address, &f.City, &f.Country, &f.NOCPhone, &f.NOCEmail, &f.OfficePhone, &f.OfficeEmail, &f.PeeringDBID, &f.Notes, &f.Racks, &f.Version)
}

func getFacility(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id int64) (f Facility, err error) {
	err = f.scan(q.QueryRowContext(ctx, `SELECT `+facilityColumns+` FROM facilities f WHERE f.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Facility")
	}
	return f, err
}

func (a *API) facilities(r chi.Router) {
	handle(r, "GET", "/facilities", func(w http.ResponseWriter, r *http.Request) error {
		q := parseList(r, map[string]string{"name": "f.name", "city": "f.city, f.name", "racks": "14"}, "name")
		const where = ` FROM facilities f WHERE f.name LIKE ?1 ESCAPE '\' OR f.short_name LIKE ?1 ESCAPE '\' OR f.city LIKE ?1 ESCAPE '\'`
		page := Page[Facility]{}
		if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+where, q.Search).Scan(&page.Total); err != nil {
			return err
		}
		rs, err := a.DB.QueryContext(r.Context(), `SELECT `+facilityColumns+where+` ORDER BY `+q.Order+`, f.id LIMIT ?2 OFFSET ?3`, q.Search, q.Limit, q.Offset)
		if page.Items, err = collect(rs, err, func(rs *sql.Rows, f *Facility) error { return f.scan(rs) }); err != nil {
			return err
		}
		return httpx.JSON(w, 200, page)
	})
	handle(r, "GET", "/facilities/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		f, err := getFacility(r.Context(), a.DB, id)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, f)
	})
	handle(r, "POST", "/facilities", func(w http.ResponseWriter, r *http.Request) error { return a.saveFacility(w, r, 0) })
	handle(r, "PUT", "/facilities/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.saveFacility(w, r, id)
	})
	handle(r, "DELETE", "/facilities/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		err = a.tx(r.Context(), func(tx *sql.Tx) error {
			old, err := getFacility(r.Context(), tx, id)
			if err != nil {
				return err
			}
			if err := refuseIfUsed(r.Context(), tx, id, `SELECT 'rack', id, name FROM racks WHERE facility_id = ?`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(r.Context(), `DELETE FROM facilities WHERE id = ?`, id); err != nil {
				return err
			}
			return audit(r.Context(), tx, "delete", "facility", id, 0, old.Name, old, nil)
		})
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

// saveFacility creates when id is 0 and replaces otherwise.
func (a *API) saveFacility(w http.ResponseWriter, r *http.Request, id int64) error {
	var in Facility
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, ctx := in.check(), r.Context()
	var out Facility
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var before any
		var known check
		action, key := "create", any(nil)
		if id != 0 {
			old, err := getFacility(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "facility", id, in.Version, old.Version, old); err != nil {
				return err
			}
			before, action, key = old, "update", id
			known = old.check()
		}
		if err := c.keep(known, before, in); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO facilities (id, name, short_name, tag, address, city, country, noc_phone, noc_email, office_phone, office_email, peeringdb_id, notes)
			VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13) ON CONFLICT (id) DO UPDATE SET name=?2, short_name=?3, tag=?4, address=?5, city=?6, country=?7, noc_phone=?8, noc_email=?9,
			office_phone=?10, office_email=?11, peeringdb_id=?12, notes=?13 RETURNING id`, key, in.Name, in.ShortName, in.Tag, in.Address, in.City, in.Country, in.NOCPhone, in.NOCEmail,
			in.OfficePhone, in.OfficeEmail, in.PeeringDBID, in.Notes).Scan(&id)
		if err != nil {
			return taken(err, "facilities.short_name", "shortName")
		}
		if out, err = getFacility(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "facility", id, 0, out.Name, before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}
