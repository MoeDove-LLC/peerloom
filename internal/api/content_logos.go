package api

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/logo"
	"peerloom/internal/settings"
)

// MemberLogo is the logo of a member, for those who may change it.
type MemberLogo struct {
	logo.Shown
	Name       string `json:"name"` // of the file that was uploaded
	UploadedAt string `json:"uploadedAt"`
	UploadedBy string `json:"uploadedBy,omitempty"` // for operators only

	id  int64
	key string
}

type logoRules struct {
	Logos                   bool
	LogosTransparent        bool
	LogosTransparentPercent int
}

func logoSettings(ctx context.Context, q settings.Queryer) (set logoRules, err error) {
	return set, settings.Read(ctx, q, "members", &set)
}

// logoAddress keeps the form of the older system, which has a directory for
// each of the first two characters. Other websites point at it.
const logoAddress = `'/logos/' || substr(l.storage_key, 1, 1) || '/' || substr(l.storage_key, 2, 1) || '/' || l.storage_key`

// logoShown is the logo of member m where everybody can see it, as JSON.
const logoShown = `CASE WHEN (SELECT value ->> '$.logos' FROM settings WHERE key = 'members') THEN
	(SELECT json_object('url', ` + logoAddress + `, 'width', l.width, 'height', l.height, 'backdrop', l.backdrop) FROM member_logos l WHERE l.member_id = m.id) END`

type logoScanner struct{ into **logo.Shown }

func scanLogo(into **logo.Shown) sql.Scanner { return logoScanner{into} }

func (s logoScanner) Scan(v any) error {
	*s.into = nil
	if v == nil {
		return nil
	}
	return json.Unmarshal([]byte(fmt.Sprint(v)), s.into)
}

func (a *API) logoDir() string { return filepath.Join(a.FilesDir, "logos") }

// getLogo returns nil for a member without one.
func getLogo(ctx context.Context, q rowQuerier, member int64) (*MemberLogo, error) {
	var l MemberLogo
	err := q.QueryRowContext(ctx, `SELECT l.id, l.storage_key, `+logoAddress+`, l.width, l.height, l.backdrop, l.original_name, l.uploaded_at, coalesce(u.username, l.uploaded_by_username, '')
		FROM member_logos l LEFT JOIN users u ON u.id = l.uploaded_by WHERE l.member_id = ?`, member).Scan(&l.id, &l.key, &l.URL, &l.Width, &l.Height, &l.Backdrop, &l.Name, &l.UploadedAt, &l.UploadedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &l, err
}

// logoOwner is the member an address names, with its name. Everybody who
// belongs to a member may change its logo, as in the older system.
func (a *API) logoOwner(r *http.Request, q rowQuerier) (id int64, name string, err error) {
	if id, err = idParam(r); err != nil {
		return 0, "", err
	}
	if !identity.From(r.Context()).CanSee(id) {
		return 0, "", httpx.NotFound("Member")
	}
	err = q.QueryRowContext(r.Context(), `SELECT display_name FROM members WHERE id = ?`, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Member")
	}
	return id, name, err
}

// logoAsked says whether the pages here show logos and a member has none.
func logoAsked(ctx context.Context, q rowQuerier, member int64) (bool, error) {
	set, err := logoSettings(ctx, q)
	if err != nil || !set.Logos {
		return false, err
	}
	l, err := getLogo(ctx, q, member)
	return l == nil, err
}

func (a *API) logoGet(w http.ResponseWriter, r *http.Request) error {
	id, _, err := a.logoOwner(r, a.DB)
	if err != nil {
		return err
	}
	return a.logoSend(w, r, id)
}

func (a *API) logoSend(w http.ResponseWriter, r *http.Request, member int64) error {
	ctx, staff := r.Context(), identity.From(r.Context()).Role == identity.Operator
	l, err := getLogo(ctx, a.DB, member)
	if err != nil {
		return err
	}
	set, err := logoSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	if l != nil && !staff {
		l.UploadedBy = "" // members deal with the exchange, not with one person
	}
	return httpx.JSON(w, 200, map[string]any{"logo": l, "transparentPercent": set.edge(staff)})
}

// edge is how much of the outermost line of a logo has to be see-through.
// Operators know what they do.
func (s logoRules) edge(staff bool) int {
	if staff || !s.LogosTransparent {
		return 0
	}
	return s.LogosTransparentPercent
}

// logoRefused puts what is wrong with a picture beside the field.
func logoRefused(err error) error {
	for _, known := range []error{logo.ErrPNG, logo.ErrSize, logo.ErrShape} {
		if errors.Is(err, known) {
			return httpx.Invalid(map[string]string{"file": known.Error()})
		}
	}
	return err
}

// One change at a time, or the clearing away of an older logo, here or in the
// nightly job, could take a file that somebody has just stored again.
var logoFiles sync.Mutex

// logoPace is how many pictures the people of one member may send. They are
// drawn one after the other, a large one takes a second or more, and somebody who
// sends many at once would make everybody else wait.
var logoPace = &peopleLimiter{max: 3, window: 20 * time.Second}

func (a *API) logoUpload(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, _, err := a.logoOwner(r, a.DB)
	if err != nil {
		return err
	}
	if identity.From(ctx).Role != identity.Operator && !logoPace.allow(strconv.FormatInt(member, 10), platformNow()) {
		return &httpx.Error{Status: 429, Code: "logo_pace", Message: "Too many pictures at once. Wait a moment", Fields: map[string]string{"file": "too_often"}}
	}
	name, data, err := contentReceive(w, r, logo.MaxBytes)
	if err != nil {
		return err
	}
	set, err := logoSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	pic, err := logo.Member(data)
	if err != nil {
		return logoRefused(err)
	}
	who := identity.From(ctx)
	if want := set.edge(who.Role == identity.Operator); pic.Edge < float64(want)/100 {
		return &httpx.Error{Status: 422, Code: "invalid", Message: "Too little of the edge is transparent", Fields: map[string]string{"file": "edge"}, Details: map[string]int{"found": int(pic.Edge * 100), "needed": want}}
	}
	key := fmt.Sprintf("%x-%d.png", sha1.Sum(pic.PNG), member) // a name, not a protection
	logoFiles.Lock()
	defer logoFiles.Unlock()
	if err := contentStore(a.logoDir(), key, pic.PNG); err != nil {
		return err
	}
	var old *MemberLogo
	err = a.tx(ctx, func(tx *sql.Tx) error {
		_, owner, err := a.logoOwner(r, tx) // the member may have gone in the meantime
		if err != nil {
			return err
		}
		if old, err = getLogo(ctx, tx, member); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO member_logos (member_id, storage_key, sha256, original_name, width, height, backdrop, uploaded_by, uploaded_at) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9)
			ON CONFLICT (member_id) DO UPDATE SET storage_key=?2, sha256=?3, original_name=?4, width=?5, height=?6, backdrop=?7, uploaded_by=?8, uploaded_by_username=NULL, uploaded_at=?9`,
			member, key, fmt.Sprintf("%x", sha256.Sum256(pic.PNG)), name, pic.Width, pic.Height, pic.Backdrop, postMe(ctx), platformStamp(platformNow())); err != nil {
			return err
		}
		now, err := getLogo(ctx, tx, member)
		if err != nil {
			return err
		}
		if old == nil {
			return audit(ctx, tx, "create", "logo", now.id, member, owner, nil, now.logged())
		}
		return audit(ctx, tx, "update", "logo", now.id, member, owner, old.logged(), now.logged())
	})
	if err != nil {
		a.logoClear(ctx, key)
		return err
	}
	if old != nil {
		a.logoClear(ctx, old.key)
	}
	return a.logoSend(w, r, member)
}

// logged leaves out what the entry says anyway: who and when.
func (l *MemberLogo) logged() map[string]any {
	return map[string]any{"file": l.Name, "dimensions": fmt.Sprintf("%d × %d", l.Width, l.Height), "path": l.URL}
}

func (a *API) logoDelete(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, owner, err := a.logoOwner(r, a.DB)
	if err != nil {
		return err
	}
	logoFiles.Lock()
	defer logoFiles.Unlock()
	var old *MemberLogo
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if old, err = getLogo(ctx, tx, member); err != nil {
			return err
		}
		if old == nil {
			return httpx.NotFound("Logo")
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM member_logos WHERE id = ?`, old.id); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "logo", old.id, member, owner, old.logged(), nil)
	})
	if err != nil {
		return err
	}
	a.logoClear(ctx, old.key)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// logoClear removes a file that belongs to no member any more. Imported members
// can share one. What cannot go now is picked up by the nightly clean-up.
func (a *API) logoClear(ctx context.Context, key string) {
	var used bool
	err := a.DB.QueryRowContext(context.WithoutCancel(ctx), `SELECT EXISTS (SELECT 1 FROM member_logos WHERE storage_key = ?)`, key).Scan(&used)
	if err == nil && !used {
		err = os.Remove(filepath.Join(a.logoDir(), key))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("removing a former logo", "err", err)
	}
}

// logoFile is open to everybody, whether or not the pages here show logos: the
// website of the exchange and others point at it.
func (a *API) logoFile(w http.ResponseWriter, r *http.Request) error {
	name := chi.URLParam(r, "file")
	missing := httpx.NotFound("Logo")
	if !strings.HasPrefix(name, chi.URLParam(r, "a")+chi.URLParam(r, "b")) || len(chi.URLParam(r, "a")) != 1 || len(chi.URLParam(r, "b")) != 1 {
		return missing
	}
	var at string
	err := a.DB.QueryRowContext(r.Context(), `SELECT uploaded_at FROM member_logos WHERE storage_key = ? LIMIT 1`, name).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return missing
	}
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(a.logoDir(), name))
	if errors.Is(err, fs.ErrNotExist) {
		slog.Error("stored file is missing", "logo", name)
		return missing
	}
	if err != nil {
		return err
	}
	defer f.Close()
	contentPicture(w, "image/png", contentForGood)
	since, _ := time.Parse(time.RFC3339, at) // without it nobody is told the age
	http.ServeContent(w, r, "", since, f)
	return nil
}

// logoGallery shows the logos of the members that a filter of the member list
// leaves, and says how many of them have none.
func (a *API) logoGallery(w http.ResponseWriter, r *http.Request) error {
	type card struct {
		ID   int64       `json:"id"`
		Name string      `json:"name"`
		Logo *logo.Shown `json:"logo"`
	}
	q := parseList(r, map[string]string{"name": "m.name COLLATE NOCASE"}, "name")
	where, args := membersWhere(r, q.Search)
	out := struct {
		Page[card]
		Without int `json:"without"`
	}{}
	const from = ` FROM members m LEFT JOIN member_logos l ON l.member_id = m.id WHERE `
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(l.id), count(*) - count(l.id)`+from+where, args...).Scan(&out.Total, &out.Without); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT m.id, m.name, `+logoAddress+`, l.width, l.height, l.backdrop`+from+where+` AND l.id IS NOT NULL ORDER BY `+q.Order+`, m.id LIMIT `+strconv.Itoa(q.Limit)+` OFFSET `+strconv.Itoa(q.Offset), args...)
	if out.Items, err = collect(rs, err, func(rs *sql.Rows, c *card) error {
		c.Logo = &logo.Shown{}
		return rs.Scan(&c.ID, &c.Name, &c.Logo.URL, &c.Logo.Width, &c.Logo.Height, &c.Logo.Backdrop)
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}
