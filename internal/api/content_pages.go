package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
)

// OwnPage is a page that the exchange has written itself, at /pages/{slug}. The
// interface draws the Markdown and never passes on HTML.
type OwnPage struct {
	ID        int64  `json:"id"`
	Slug      string `json:"slug"`
	TitleEn   string `json:"titleEn"`
	TitleZh   string `json:"titleZh"`
	BodyEn    string `json:"bodyEn"`
	BodyZh    string `json:"bodyZh"`
	MinRole   string `json:"minRole"`
	InMenu    bool   `json:"inMenu"`
	UpdatedAt string `json:"updatedAt"`
	Version   int64  `json:"version"` // see fresh
}

type PageFile struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

const (
	pageFileLimit  = 5 << 20
	pageFileCount  = 100
	pageTextLength = 100_000
)

var (
	errPage     = httpx.NotFound("Page")
	pageAddress = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	pageMedia   = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}
)

func (p *OwnPage) check() check {
	c := check{}
	if p.Slug = strings.TrimSpace(p.Slug); p.Slug == "" {
		c["slug"] = "required"
	} else if !pageAddress.MatchString(p.Slug) {
		c["slug"] = "page_address"
	}
	c.line("titleEn", &p.TitleEn, false, 100)
	c.line("titleZh", &p.TitleZh, false, 100)
	c.text("bodyEn", &p.BodyEn, false, pageTextLength)
	c.text("bodyZh", &p.BodyZh, false, pageTextLength)
	if p.TitleEn+p.TitleZh == "" {
		c["titleEn"] = "one_language"
	}
	if p.BodyEn+p.BodyZh == "" {
		c["bodyEn"] = "one_language"
	}
	if !slices.Contains(documentRank, p.MinRole) {
		c["minRole"] = "choice"
	}
	return c
}

const pageColumns = `SELECT p.id, p.slug, p.title_en, p.title_zh, p.body_en, p.body_zh, p.min_role, p.in_menu, p.updated_at, p.version FROM pages p WHERE `

func (p *OwnPage) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&p.ID, &p.Slug, &p.TitleEn, &p.TitleZh, &p.BodyEn, &p.BodyZh, &p.MinRole, &p.InMenu, &p.UpdatedAt, &p.Version)
}

func getOwnPage(ctx context.Context, q rowQuerier, where string, arg any) (p OwnPage, err error) {
	err = p.scan(q.QueryRowContext(ctx, pageColumns+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		err = errPage
	}
	return p, err
}

// pageSlug reads the address of a page the way the older system did, which
// left out what does not belong into one.
func pageSlug(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return -1
	}, strings.ToLower(s))
}

// PageContact is what the page "support" shows as long as nobody has written
// one.
type PageContact struct {
	Name         string `json:"name"`
	Website      string `json:"website"`
	SupportEmail string `json:"supportEmail"`
	SupportPhone string `json:"supportPhone"`
	SupportHours string `json:"supportHours"`
	BillingEmail string `json:"billingEmail"`
	BillingPhone string `json:"billingPhone"`
	BillingHours string `json:"billingHours"`
}

const pageSupport = "support"

// pageContact returns nil when a page of its own has taken the place for this
// reader. One above their role does not, or the contacts would be gone while an
// operator is still writing it.
func (a *API) pageContact(ctx context.Context, reader *identity.Principal) (*PageContact, error) {
	var role string
	err := a.DB.QueryRowContext(ctx, `SELECT min_role FROM pages WHERE slug = ?`, pageSupport).Scan(&role)
	if err != nil && !errors.Is(err, sql.ErrNoRows) || slices.Contains(documentRoles(reader), role) {
		return nil, err
	}
	x, err := settings.ReadExchange(ctx, a.DB)
	return &PageContact{x.OrgName, x.Website, x.SupportEmail, x.SupportPhone, x.SupportHours, x.BillingEmail, x.BillingPhone, x.BillingHours}, err
}

// reachable says whether there is anything to do with it.
func (c *PageContact) reachable() bool {
	return c != nil && c.SupportEmail+c.SupportPhone+c.BillingEmail+c.BillingPhone != ""
}

// pageMenu lists what the reader finds in the menu.
func (a *API) pageMenu(w http.ResponseWriter, r *http.Request) error {
	type entry struct {
		Slug    string `json:"slug"`
		TitleEn string `json:"titleEn"`
		TitleZh string `json:"titleZh"`
	}
	p := platformUser(r)
	rs, err := a.DB.QueryContext(r.Context(), `SELECT slug, title_en, title_zh, min_role FROM pages WHERE in_menu = 1 ORDER BY position, id`)
	all, err := collect(rs, err, func(rs *sql.Rows, x *struct {
		entry
		role string
	}) error {
		return rs.Scan(&x.Slug, &x.TitleEn, &x.TitleZh, &x.role)
	})
	if err != nil {
		return err
	}
	out := []entry{}
	for _, x := range all {
		if slices.Contains(documentRoles(p), x.role) {
			out = append(out, x.entry)
		}
	}
	contact, err := a.pageContact(r.Context(), p)
	if err != nil {
		return err
	}
	// Operators are the ones people reach there.
	return httpx.JSON(w, 200, map[string]any{"items": out, "support": contact.reachable() && (p == nil || p.Role != identity.Operator)})
}

// pageFor finds a page for its reader. One above their role looks like one that
// does not exist.
func (a *API) pageFor(r *http.Request) (OwnPage, error) {
	p, err := getOwnPage(r.Context(), a.DB, `p.slug = ?`, pageSlug(chi.URLParam(r, "slug")))
	if err == nil && !slices.Contains(documentRoles(platformUser(r)), p.MinRole) {
		err = errPage
	}
	return p, err
}

func pageFiles(ctx context.Context, q platformQuery, id int64) ([]PageFile, error) {
	rs, err := q.QueryContext(ctx, `SELECT id, name, size FROM page_files WHERE page_id = ? ORDER BY name`, id)
	return collect(rs, err, func(rs *sql.Rows, f *PageFile) error { return rs.Scan(&f.ID, &f.Name, &f.Size) })
}

func (a *API) pageRead(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	type answer struct {
		ID      int64        `json:"id,omitempty"` // for operators, who can change it
		Slug    string       `json:"slug"`
		TitleEn string       `json:"titleEn"`
		TitleZh string       `json:"titleZh"`
		BodyEn  string       `json:"bodyEn"`
		BodyZh  string       `json:"bodyZh"`
		Files   []PageFile   `json:"files"`
		Contact *PageContact `json:"contact"` // instead of a text, see pageContact
	}
	p, err := a.pageFor(r)
	if errors.Is(err, errPage) && pageSlug(chi.URLParam(r, "slug")) == pageSupport {
		contact, failed := a.pageContact(ctx, platformUser(r))
		if failed != nil {
			return failed
		}
		if contact != nil {
			return httpx.JSON(w, 200, answer{Slug: pageSupport, Files: []PageFile{}, Contact: contact})
		}
	}
	if err != nil {
		return err
	}
	files, err := pageFiles(ctx, a.DB, p.ID)
	if err != nil {
		return err
	}
	if who := platformUser(r); who == nil || who.Role != identity.Operator {
		p.ID = 0
	}
	return httpx.JSON(w, 200, answer{p.ID, p.Slug, p.TitleEn, p.TitleZh, p.BodyEn, p.BodyZh, files, nil})
}

func (a *API) pageDir() string { return filepath.Join(a.FilesDir, "pages") }

func (a *API) pageFile(w http.ResponseWriter, r *http.Request) error {
	p, err := a.pageFor(r)
	if err != nil {
		return err
	}
	var key, media, sum string
	err = a.DB.QueryRowContext(r.Context(), `SELECT storage_key, media_type, sha256 FROM page_files WHERE page_id = ? AND name = ?`, p.ID, chi.URLParam(r, "name")).Scan(&key, &media, &sum)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.NotFound("File")
	}
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(a.pageDir(), key))
	if err != nil {
		return err // logged with the path; the reader is told the server failed
	}
	defer f.Close()
	contentPicture(w, media, "private, no-cache")
	w.Header().Set("ETag", `"`+sum+`"`)
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

func (a *API) pageList(w http.ResponseWriter, r *http.Request) error {
	type row struct {
		ID        int64  `json:"id"`
		Slug      string `json:"slug"`
		TitleEn   string `json:"titleEn"`
		TitleZh   string `json:"titleZh"`
		HasEn     bool   `json:"hasEn"` // a text in this language
		HasZh     bool   `json:"hasZh"`
		MinRole   string `json:"minRole"`
		InMenu    bool   `json:"inMenu"`
		UpdatedAt string `json:"updatedAt"`
	}
	ctx := r.Context()
	q := parseList(r, map[string]string{"menu": "p.position", "slug": "p.slug", "updated": "p.updated_at"}, "menu")
	const where = ` FROM pages p WHERE p.slug LIKE ?1 ESCAPE '\' OR p.title_en LIKE ?1 ESCAPE '\' OR p.title_zh LIKE ?1 ESCAPE '\' OR p.body_en LIKE ?1 ESCAPE '\' OR p.body_zh LIKE ?1 ESCAPE '\'`
	out := struct {
		Page[row]
		Contact bool `json:"contact"` // whether the page "support" shows the contacts from the settings
	}{}
	if err := a.DB.QueryRowContext(ctx, `SELECT count(*)`+where, q.Search).Scan(&out.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT p.id, p.slug, p.title_en, p.title_zh, p.body_en <> '', p.body_zh <> '', p.min_role, p.in_menu, p.updated_at`+where+` ORDER BY `+q.Order+`, p.id LIMIT ?2 OFFSET ?3`, q.Search, q.Limit, q.Offset)
	if out.Items, err = collect(rs, err, func(rs *sql.Rows, x *row) error {
		return rs.Scan(&x.ID, &x.Slug, &x.TitleEn, &x.TitleZh, &x.HasEn, &x.HasZh, &x.MinRole, &x.InMenu, &x.UpdatedAt)
	}); err != nil {
		return err
	}
	contact, err := a.pageContact(ctx, platformUser(r))
	if err != nil {
		return err
	}
	out.Contact = contact != nil
	return httpx.JSON(w, 200, out)
}

func (a *API) pageOne(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	p, err := getOwnPage(r.Context(), a.DB, `p.id = ?`, id)
	if err != nil {
		return err
	}
	files, err := pageFiles(r.Context(), a.DB, id)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, struct {
		OwnPage
		Files []PageFile `json:"files"` // each is saved by itself
	}{p, files})
}

func (a *API) pageSave(w http.ResponseWriter, r *http.Request, id int64) error {
	var in OwnPage
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, ctx := in.check(), r.Context()
	var out OwnPage
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var before any
		action, key := "create", any(nil)
		if id != 0 {
			old, err := getOwnPage(ctx, tx, `p.id = ?`, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "page", id, in.Version, old.Version, old); err != nil {
				return err
			}
			before, action, key = old, "update", id
		}
		if err := c.err(); err != nil {
			return err
		}
		// A new page comes last in the menu.
		err := tx.QueryRowContext(ctx, `INSERT INTO pages (id, slug, title_en, title_zh, body_en, body_zh, min_role, in_menu, updated_at, position) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,(SELECT 1 + coalesce(max(position), 0) FROM pages))
			ON CONFLICT (id) DO UPDATE SET slug=?2, title_en=?3, title_zh=?4, body_en=?5, body_zh=?6, min_role=?7, in_menu=?8, updated_at=?9 RETURNING id`,
			key, in.Slug, in.TitleEn, in.TitleZh, in.BodyEn, in.BodyZh, in.MinRole, in.InMenu, platformStamp(platformNow())).Scan(&id)
		if err != nil {
			return taken(err, "pages.slug", "slug")
		}
		if out, err = getOwnPage(ctx, tx, `p.id = ?`, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "page", id, 0, out.Slug, before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) pageDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var keys []string
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := getOwnPage(ctx, tx, `p.id = ?`, id)
		if err != nil {
			return err
		}
		rs, err := tx.QueryContext(ctx, `SELECT storage_key FROM page_files WHERE page_id = ?`, id)
		if keys, err = collect(rs, err, func(rs *sql.Rows, k *string) error { return rs.Scan(k) }); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM pages WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "page", id, 0, old.Slug, old, nil)
	})
	if err != nil {
		return err
	}
	a.pageClear(keys...)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// pageClear removes files whose record is gone. What cannot go now is picked up
// by the nightly clean-up.
func (a *API) pageClear(keys ...string) {
	for _, k := range keys {
		if err := os.Remove(filepath.Join(a.pageDir(), k)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("removing a picture of a page", "err", err)
		}
	}
}

// pageMove changes places with the page before or after it in the menu.
func (a *API) pageMove(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct{ Up bool }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		page, err := getOwnPage(ctx, tx, `p.id = ?`, id)
		if err != nil {
			return err
		}
		from, to, err := changePlaces(ctx, tx, "pages", id, in.Up)
		if err != nil || to == 0 {
			return err
		}
		return audit(ctx, tx, "update", "page", id, 0, page.Slug, map[string]int{"menuOrder": from}, map[string]int{"menuOrder": to})
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// pageFileName makes a name that needs no care inside a Markdown text, with the
// ending that belongs to the content.
func pageFileName(name, ending string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-", r) {
			return r
		}
		return '-'
	}, name)
	base, has := strings.TrimSuffix(name, filepath.Ext(name)), strings.ToLower(filepath.Ext(name))
	if has == ".jpeg" && ending == ".jpg" {
		ending = has
	}
	if base = strings.Trim(base, ".-"); base == "" {
		base = "picture"
	}
	return base + ending
}

func (a *API) pageAddFile(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	page, err := getOwnPage(ctx, a.DB, `p.id = ?`, id)
	if err != nil {
		return err
	}
	name, data, err := contentReceive(w, r, pageFileLimit)
	if err != nil {
		return err
	}
	media := http.DetectContentType(data)
	ending, ok := pageMedia[media]
	if !ok {
		return httpx.Invalid(map[string]string{"file": "picture"})
	}
	f := PageFile{Name: pageFileName(name, ending), Size: int64(len(data))}
	key := strings.ToLower(rand.Text())
	if err := contentStore(a.pageDir(), key, data); err != nil {
		return err
	}
	err = a.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM page_files WHERE page_id = ?`, id).Scan(&n); err != nil {
			return err
		}
		if n >= pageFileCount {
			return httpx.Invalid(map[string]string{"file": "too_many"})
		}
		if _, err := getOwnPage(ctx, tx, `p.id = ?`, id); err != nil {
			return err // deleted while the file was arriving
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO page_files (page_id, name, media_type, size, sha256, storage_key, uploaded_at) VALUES (?,?,?,?,?,?,?) RETURNING id`,
			id, f.Name, media, f.Size, fmt.Sprintf("%x", sha256.Sum256(data)), key, platformStamp(platformNow())).Scan(&f.ID); err != nil {
			return taken(err, "page_files.page_id, page_files.name", "file")
		}
		return audit(ctx, tx, "add_file", "page", id, 0, page.Slug, nil, map[string]string{"file": f.Name})
	})
	if err != nil {
		a.pageClear(key)
		return err
	}
	return httpx.JSON(w, 201, f)
}

func (a *API) pageDeleteFile(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	file, _ := strconv.ParseInt(chi.URLParam(r, "file"), 10, 64)
	ctx := r.Context()
	var key string
	err = a.tx(ctx, func(tx *sql.Tx) error {
		page, err := getOwnPage(ctx, tx, `p.id = ?`, id)
		if err != nil {
			return err
		}
		var name string
		err = tx.QueryRowContext(ctx, `DELETE FROM page_files WHERE id = ? AND page_id = ? RETURNING name, storage_key`, file, id).Scan(&name, &key)
		if errors.Is(err, sql.ErrNoRows) {
			return httpx.NotFound("File")
		}
		if err != nil {
			return err
		}
		return audit(ctx, tx, "delete_file", "page", id, 0, page.Slug, map[string]string{"file": name}, nil)
	})
	if err != nil {
		return err
	}
	a.pageClear(key)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
