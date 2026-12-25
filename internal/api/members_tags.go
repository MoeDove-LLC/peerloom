package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// MemberTag groups members for filtering. Internal tags never leave the
// exchange, so exports must skip them.
type MemberTag struct {
	ID          int64  `json:"id"`
	Slug        string `json:"slug"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Internal    bool   `json:"internal"`
	Members     int    `json:"members"` // read only
	Version     int64  `json:"version"` // see fresh
}

const membersTagColumns = `t.id, t.slug, t.label, coalesce(t.description,''), t.internal, (SELECT count(*) FROM member_tags WHERE tag_id = t.id), t.version`

func (t *MemberTag) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&t.ID, &t.Slug, &t.Label, &t.Description, &t.Internal, &t.Members, &t.Version)
}

func membersGetTag(ctx context.Context, q membersQuerier, id int64) (t MemberTag, err error) {
	err = t.scan(q.QueryRowContext(ctx, `SELECT `+membersTagColumns+` FROM tags t WHERE t.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Tag")
	}
	return t, err
}

var membersNotSlug = regexp.MustCompile(`[^a-z0-9]+`)

// membersSlug runs before the uniqueness check, so "Content CDN" and
// "content-cdn" are recognised as the same tag.
func membersSlug(v string) string {
	return strings.Trim(membersNotSlug.ReplaceAllString(strings.ToLower(v), "-"), "-")
}

func (a *API) membersTagRoutes(r chi.Router) {
	handle(r, "GET", "/member-tags", func(w http.ResponseWriter, r *http.Request) error {
		q := parseList(r, map[string]string{"label": "t.label COLLATE NOCASE", "slug": "t.slug", "members": "6"}, "label")
		const where = ` FROM tags t WHERE t.label LIKE ?1 ESCAPE '\' OR t.slug LIKE ?1 ESCAPE '\' OR t.description LIKE ?1 ESCAPE '\'`
		page := Page[MemberTag]{}
		if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+where, q.Search).Scan(&page.Total); err != nil {
			return err
		}
		rs, err := a.DB.QueryContext(r.Context(), `SELECT `+membersTagColumns+where+` ORDER BY `+q.Order+`, t.id LIMIT ?2 OFFSET ?3`, q.Search, q.Limit, q.Offset)
		if page.Items, err = collect(rs, err, func(rs *sql.Rows, t *MemberTag) error { return t.scan(rs) }); err != nil {
			return err
		}
		return httpx.JSON(w, 200, page)
	})
	handle(r, "POST", "/member-tags", func(w http.ResponseWriter, r *http.Request) error { return a.membersSaveTag(w, r, 0) })
	handle(r, "PUT", "/member-tags/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.membersSaveTag(w, r, id)
	})
	handle(r, "DELETE", "/member-tags/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		err = a.tx(r.Context(), func(tx *sql.Tx) error {
			old, err := membersGetTag(r.Context(), tx, id)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(r.Context(), `DELETE FROM tags WHERE id = ?`, id); err != nil {
				return err
			}
			return audit(r.Context(), tx, "delete", "tag", id, 0, old.Label, old, nil)
		})
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	handle(r, "PUT", "/members/{id}/tags", a.membersSetTags)
}

func (a *API) membersSaveTag(w http.ResponseWriter, r *http.Request, id int64) error {
	var in struct {
		Slug        string `json:"slug"`
		Label       string `json:"label"`
		Description string `json:"description"`
		Internal    bool   `json:"internal"`
		Version     int64  `json:"version"` // see fresh
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	c.line("label", &in.Label, true, 60)
	if strings.TrimSpace(in.Slug) == "" {
		in.Slug = in.Label
	}
	in.Slug = membersSlug(in.Slug)
	c.text("slug", &in.Slug, true, 60)
	c.line("description", &in.Description, false, 255)
	ctx := r.Context()
	var out MemberTag
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var before any
		action := "create"
		if id != 0 {
			old, err := membersGetTag(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "tag", id, in.Version, old.Version, old); err != nil {
				return err
			}
			before, action = old, "update"
		}
		if err := c.keepLines(before, in); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO tags (id, slug, label, description, internal) VALUES (nullif(?1,0),?2,?3,nullif(?4,''),?5)
			ON CONFLICT (id) DO UPDATE SET slug=?2, label=?3, description=nullif(?4,''), internal=?5 RETURNING id`, id, in.Slug, in.Label, in.Description, in.Internal).Scan(&id)
		if err != nil {
			return taken(err, "tags.slug", "slug")
		}
		if out, err = membersGetTag(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "tag", id, 0, out.Label, before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// membersSetTags replaces the whole set of tags on one member.
func (a *API) membersSetTags(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		TagIDs  []int64
		Version int64 // of the member
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	slices.Sort(in.TagIDs)
	in.TagIDs = append([]int64{}, slices.Compact(in.TagIDs)...) // never null
	ctx := r.Context()
	reader := identity.From(ctx).UserID
	var out Member
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := membersGet(ctx, tx, id, reader)
		if err != nil {
			return err
		}
		if err := fresh(ctx, tx, "member", id, in.Version, old.Version, old); err != nil {
			return err
		}
		want, err := json.Marshal(in.TagIDs)
		if err != nil {
			return err
		}
		var known int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tags WHERE id IN (SELECT value FROM json_each(?))`, string(want)).Scan(&known); err != nil {
			return err
		}
		if known != len(in.TagIDs) {
			return httpx.Invalid(map[string]string{"tagIds": "missing"})
		}
		// Only what differs is written, so an unchanged set does not count as a change.
		for _, q := range []string{`DELETE FROM member_tags WHERE member_id = ?1 AND tag_id NOT IN (SELECT value FROM json_each(?2))`,
			`INSERT INTO member_tags (member_id, tag_id) SELECT ?1, value FROM json_each(?2) WHERE value NOT IN (SELECT tag_id FROM member_tags WHERE member_id = ?1)`} {
			if _, err := tx.ExecContext(ctx, q, id, string(want)); err != nil {
				return err
			}
		}
		if out, err = membersGet(ctx, tx, id, reader); err != nil {
			return err
		}
		names := func(m Member) map[string]any {
			var s []string
			for _, t := range m.Tags {
				s = append(s, t.Label)
			}
			return map[string]any{"tags": strings.Join(s, ", "), "version": m.Version}
		}
		if slices.Equal(old.Tags, out.Tags) {
			return nil
		}
		return audit(ctx, tx, "update", "member", id, id, out.Name, names(old), names(out))
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}
