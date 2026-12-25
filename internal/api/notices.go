package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// Notice is a text of the exchange at a fixed place of the interface, which
// draws the Markdown and never passes on HTML. An empty one shows nothing.
type Notice struct {
	ID        int64  `json:"id"`
	Place     string `json:"place"`
	UpdatedAt string `json:"updatedAt"` // empty as long as nobody has written one
	NoticeText
}

// NoticeText is what people change, and what the activity log holds.
type NoticeText struct {
	TextEn  string `json:"textEn"`
	TextZh  string `json:"textZh"`
	Shown   bool   `json:"shown"`
	Version int64  `json:"version"` // see fresh
}

const (
	noticeHome   = "home"   // the home page of members
	noticeSignIn = "signIn" // above the form for signing in
	noticeRules  = "rules"  // above the rules of a member on the route servers
	noticeMacs   = "macs"   // on the page of a port, where members enter MAC addresses
	noticeFooter = "footer" // below every page
)

// check keeps the form for signing in within reach and the footer to one line.
func (n *NoticeText) check(place string) check {
	c := check{}
	for field, v := range map[string]*string{"textEn": &n.TextEn, "textZh": &n.TextZh} {
		noticesVisible(v)
		switch place {
		case noticeFooter:
			c.line(field, v, false, 300)
		case noticeSignIn:
			c.text(field, v, false, 1000)
		default:
			c.text(field, v, false, 10_000)
		}
	}
	return c
}

// noticesVisible empties a text without a visible character. Copied text can leave
// a space of no width behind, and an empty frame would stand on the page.
func noticesVisible(v *string) {
	if !strings.ContainsFunc(*v, func(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) }) {
		*v = ""
	}
}

// MenuLink is a link of the exchange in the menu of those who may see it.
type MenuLink struct {
	ID      int64  `json:"id"`
	LabelEn string `json:"labelEn"`
	LabelZh string `json:"labelZh"`
	URL     string `json:"url"`
	MinRole string `json:"minRole"`
	Version int64  `json:"version"` // see fresh
}

func (l *MenuLink) check() check {
	c := check{}
	noticesVisible(&l.LabelEn)
	noticesVisible(&l.LabelZh)
	c.line("labelEn", &l.LabelEn, false, 60)
	c.line("labelZh", &l.LabelZh, false, 60)
	if l.LabelEn+l.LabelZh == "" {
		c["labelEn"] = "one_language"
	}
	c.line("url", &l.URL, true, 500)
	if c["url"] == "" && !noticesAddress(&l.URL) {
		c["url"] = "link"
	}
	if !slices.Contains(documentRank, l.MinRole) {
		c["minRole"] = "choice"
	}
	return c
}

// noticesAddress accepts a page of this site, a mail address and a website. It
// adds the scheme that people tend to leave out. An address with a name before
// the host only pretends to lead to that name.
func noticesAddress(v *string) bool {
	if strings.ContainsAny(*v, " <>\"\\") {
		return false
	}
	if strings.HasPrefix(*v, "/") {
		// Browsers read "/.//example.net" as "//example.net", which is another website.
		u, err := url.Parse(*v)
		return err == nil && u.Host == "" && !strings.Contains(u.Path, "//")
	}
	if to, ok := strings.CutPrefix(*v, "mailto:"); ok {
		a, err := mail.ParseAddress(to)
		return err == nil && a.Address == to
	}
	if !strings.Contains(*v, "://") {
		*v = "https://" + *v
		if u, err := url.Parse(*v); err != nil || !strings.Contains(u.Hostname(), ".") {
			return false
		}
	}
	u, err := url.Parse(*v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && noticesHost(u) && u.User == nil
}

// noticesHost refuses what no browser opens, such as a mistyped IP address: the
// menu would leave the link out without a word.
func noticesHost(u *url.URL) bool {
	if port, err := strconv.Atoi(cmp.Or(u.Port(), "1")); err != nil || port > 65535 {
		return false
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	return !strings.Contains(host, ":") && strings.Trim(host[strings.LastIndex(host, ".")+1:], "0123456789") != ""
}

const (
	noticeColumns   = `SELECT id, place, text_en, text_zh, shown, coalesce(updated_at,''), version FROM notices`
	menuLinkColumns = `SELECT id, label_en, label_zh, url, min_role, version FROM menu_links`
)

func (n *Notice) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&n.ID, &n.Place, &n.TextEn, &n.TextZh, &n.Shown, &n.UpdatedAt, &n.Version)
}
func (l *MenuLink) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&l.ID, &l.LabelEn, &l.LabelZh, &l.URL, &l.MinRole, &l.Version)
}

func getNotice(ctx context.Context, q rowQuerier, id int64) (n Notice, err error) {
	err = n.scan(q.QueryRowContext(ctx, noticeColumns+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Notice")
	}
	return n, err
}

func getMenuLink(ctx context.Context, q rowQuerier, id int64) (l MenuLink, err error) {
	err = l.scan(q.QueryRowContext(ctx, menuLinkColumns+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Link")
	}
	return l, err
}

func (a *API) allNotices(ctx context.Context) ([]Notice, error) {
	rs, err := a.DB.QueryContext(ctx, noticeColumns+` ORDER BY id`)
	return collect(rs, err, func(rs *sql.Rows, n *Notice) error { return n.scan(rs) })
}

func (a *API) allMenuLinks(ctx context.Context) ([]MenuLink, error) {
	rs, err := a.DB.QueryContext(ctx, menuLinkColumns+` ORDER BY position, id`)
	return collect(rs, err, func(rs *sql.Rows, l *MenuLink) error { return l.scan(rs) })
}

// noticesRoutes registers the texts of the exchange on pages and its links in
// the menu.
func (a *API) noticesRoutes(operator, public chi.Router) {
	handle(public, "GET", "/notices", a.noticesRead)
	handle(operator, "GET", "/notices/all", a.noticesAll)
	handle(operator, "PUT", "/notices/{id}", a.noticeSave)
	handle(operator, "POST", "/menu-links", func(w http.ResponseWriter, r *http.Request) error { return a.menuLinkSave(w, r, 0) })
	handle(operator, "PUT", "/menu-links/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.menuLinkSave(w, r, id)
	})
	handle(operator, "DELETE", "/menu-links/{id}", a.menuLinkDelete)
	handle(operator, "POST", "/menu-links/{id}/move", a.menuLinkMove)
}

func (a *API) noticesAll(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	out := struct {
		Notices []Notice   `json:"notices"`
		Links   []MenuLink `json:"links"`
		Unseen  []string   `json:"unseen"` // places that members do not have at the moment
	}{Unseen: []string{}}
	var err error
	if out.Notices, err = a.allNotices(ctx); err != nil {
		return err
	}
	if out.Links, err = a.allMenuLinks(ctx); err != nil {
		return err
	}
	manager := &identity.Principal{Role: identity.Manager}
	if ok, err := a.has(ctx, manager, fnRules); err != nil {
		return err
	} else if !ok {
		out.Unseen = append(out.Unseen, noticeRules)
	}
	ports, err := portsSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	if !ports.memberMACs(manager.Role) {
		out.Unseen = append(out.Unseen, noticeMacs)
	}
	return httpx.JSON(w, 200, out)
}

// noticesRead answers with what this reader finds on pages. Visitors get no
// text that is meant for members.
func (a *API) noticesRead(w http.ResponseWriter, r *http.Request) error {
	type text struct {
		En string `json:"en"`
		Zh string `json:"zh"`
	}
	type link struct {
		ID    int64  `json:"id"`
		URL   string `json:"url"`
		Label text   `json:"label"`
	}
	ctx, p := r.Context(), platformUser(r)
	out := struct {
		Notices map[string]text `json:"notices"` // by place
		Links   []link          `json:"links"`
	}{map[string]text{}, []link{}}
	notices, err := a.allNotices(ctx)
	if err != nil {
		return err
	}
	rules, err := a.has(ctx, p, fnRules)
	if err != nil {
		return err
	}
	for _, n := range notices {
		if !n.Shown || n.TextEn+n.TextZh == "" || n.Place == noticeRules && !rules {
			continue
		}
		if n.Place == noticeFooter || (p == nil) == (n.Place == noticeSignIn) {
			out.Notices[n.Place] = text{n.TextEn, n.TextZh}
		}
	}
	links, err := a.allMenuLinks(ctx)
	if err != nil {
		return err
	}
	for _, l := range links {
		if slices.Contains(documentRoles(p), l.MinRole) {
			out.Links = append(out.Links, link{l.ID, l.URL, text{l.LabelEn, l.LabelZh}})
		}
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) noticeSave(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in NoticeText
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var out Notice
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := getNotice(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := fresh(ctx, tx, "notice", id, in.Version, old.Version, old); err != nil {
			return err
		}
		if err := in.check(old.Place).err(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE notices SET text_en = ?2, text_zh = ?3, shown = ?4, updated_at = ?5 WHERE id = ?1`, id, in.TextEn, in.TextZh, in.Shown, platformStamp(platformNow())); err != nil {
			return err
		}
		if out, err = getNotice(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "notice", id, 0, out.Place, old.NoticeText, out.NoticeText)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) menuLinkSave(w http.ResponseWriter, r *http.Request, id int64) error {
	var in MenuLink
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, ctx := in.check(), r.Context()
	var out MenuLink
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var before any
		action, key := "create", any(nil)
		if id != 0 {
			old, err := getMenuLink(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "menu_link", id, in.Version, old.Version, old); err != nil {
				return err
			}
			before, action, key = old, "update", id
		}
		if err := c.err(); err != nil {
			return err
		}
		// A new link comes last.
		err := tx.QueryRowContext(ctx, `INSERT INTO menu_links (id, label_en, label_zh, url, min_role, position) VALUES (?1,?2,?3,?4,?5,(SELECT 1 + coalesce(max(position), 0) FROM menu_links))
			ON CONFLICT (id) DO UPDATE SET label_en=?2, label_zh=?3, url=?4, min_role=?5 RETURNING id`, key, in.LabelEn, in.LabelZh, in.URL, in.MinRole).Scan(&id)
		if err != nil {
			return err
		}
		if out, err = getMenuLink(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "menu_link", id, 0, cmp.Or(out.LabelEn, out.LabelZh), before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) menuLinkDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := getMenuLink(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM menu_links WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "menu_link", id, 0, cmp.Or(old.LabelEn, old.LabelZh), old, nil)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// menuLinkMove changes places with the link before or after it.
func (a *API) menuLinkMove(w http.ResponseWriter, r *http.Request) error {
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
		link, err := getMenuLink(ctx, tx, id)
		if err != nil {
			return err
		}
		from, to, err := changePlaces(ctx, tx, "menu_links", id, in.Up)
		if err != nil || to == 0 {
			return err
		}
		return audit(ctx, tx, "update", "menu_link", id, 0, cmp.Or(link.LabelEn, link.LabelZh), map[string]int{"menuOrder": from}, map[string]int{"menuOrder": to})
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
