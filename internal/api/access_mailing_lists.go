package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// MailingList is a list that people join and leave on their account page. The
// list itself lives in Mailman or another program, which asks here who wants it.
type MailingList struct {
	ID          int64  `json:"id"`
	Handle      string `json:"handle"` // its name in the addresses for scripts, and in Mailman 2
	Name        string `json:"name"`
	Description string `json:"description"`
	Address     string `json:"address"`
	Archive     string `json:"archive"`
	Associates  bool   `json:"associates"` // people of associate members may join too
	Subscribers int    `json:"subscribers"`
	Version     int64  `json:"version"` // see fresh
}

// accessReach says that mail of a list may go to the person u: they may sign in
// and belong to a member that has not left.
func accessReach(at string) string { return accessHas(`1`, at) }

// accessListColumns take the present time as ?1.
var accessListColumns = `l.id, l.handle, l.name, l.description, l.address, l.archive, l.associates,
	(SELECT count(*) FROM mailing_list_answers x JOIN users u ON u.id = x.user_id WHERE x.list_id = l.id AND x.wanted = 1 AND ` + accessReach(`?1`) + `), l.version`

func (l *MailingList) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&l.ID, &l.Handle, &l.Name, &l.Description, &l.Address, &l.Archive, &l.Associates, &l.Subscribers, &l.Version)
}

func (a *API) accessGetList(ctx context.Context, q rowQuerier, id int64) (l MailingList, err error) {
	err = l.scan(q.QueryRowContext(ctx, `SELECT `+accessListColumns+` FROM mailing_lists l WHERE l.id = ?2`, peopleStamp(a.peopleNow()), id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Mailing list")
	}
	return l, err
}

func (a *API) accessListRoutes(operator, viewer chi.Router) {
	handle(operator, "GET", "/mailing-lists", func(w http.ResponseWriter, r *http.Request) error {
		q := parseList(r, map[string]string{"name": "l.name COLLATE NOCASE", "handle": "l.handle", "subscribers": "8"}, "name")
		const where = ` FROM mailing_lists l WHERE l.name LIKE ?2 ESCAPE '\' OR l.handle LIKE ?2 ESCAPE '\' OR l.address LIKE ?2 ESCAPE '\' OR l.description LIKE ?2 ESCAPE '\'`
		page, now := Page[MailingList]{}, peopleStamp(a.peopleNow())
		if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+where, now, q.Search).Scan(&page.Total); err != nil {
			return err
		}
		rs, err := a.DB.QueryContext(r.Context(), `SELECT `+accessListColumns+where+` ORDER BY `+q.Order+`, l.id LIMIT ?3 OFFSET ?4`, now, q.Search, q.Limit, q.Offset)
		if page.Items, err = collect(rs, err, func(rs *sql.Rows, l *MailingList) error { return l.scan(rs) }); err != nil {
			return err
		}
		return httpx.JSON(w, 200, page)
	})
	handle(operator, "GET", "/mailing-lists/script", a.accessScript)
	handle(operator, "GET", "/mailing-lists/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		l, err := a.accessGetList(r.Context(), a.DB, id)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, l)
	})
	handle(operator, "GET", "/mailing-lists/{id}/people", a.accessListPeople)
	handle(operator, "POST", "/mailing-lists", func(w http.ResponseWriter, r *http.Request) error { return a.accessSaveList(w, r, 0) })
	handle(operator, "PUT", "/mailing-lists/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.accessSaveList(w, r, id)
	})
	handle(operator, "DELETE", "/mailing-lists/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		ctx := r.Context()
		return peopleNoContent(w, a.tx(ctx, func(tx *sql.Tx) error {
			old, err := a.accessGetList(ctx, tx, id)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM mailing_lists WHERE id = ?`, id); err != nil {
				return err
			}
			return audit(ctx, tx, "delete", "mailing_list", id, 0, old.Name, old, nil)
		}))
	})
	handle(viewer, "GET", "/account/mailing-lists", func(w http.ResponseWriter, r *http.Request) error {
		list, err := a.accessOwnLists(r.Context(), a.DB, identity.From(r.Context()).UserID)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, map[string]any{"items": list})
	})
	handle(viewer, "PUT", "/account/mailing-lists", peopleSelf(a.accessAnswerLists))
}

// accessHandle is a name that is safe in an address, in a file name and as the
// argument of a command: it never begins with a dash.
var accessHandle = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,99}$`)

func (l *MailingList) check() check {
	c := check{}
	c.line("name", &l.Name, true, 100)
	c.line("description", &l.Description, false, 1000)
	if l.Handle = strings.ToLower(strings.TrimSpace(l.Handle)); l.Handle == "" {
		c["handle"] = "required"
	} else if !accessHandle.MatchString(l.Handle) {
		c["handle"] = "handle"
	}
	l.Address = strings.ToLower(l.Address)
	c.email("address", &l.Address)
	if c.line("archive", &l.Archive, false, 255); l.Archive != "" && c["archive"] == "" {
		if u, err := url.Parse(l.Archive); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
			c["archive"] = "url"
		}
	}
	return c
}

func (a *API) accessSaveList(w http.ResponseWriter, r *http.Request, id int64) error {
	var in MailingList
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, ctx := in.check(), r.Context()
	var out MailingList
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var before any
		var known check
		action := "create"
		if id != 0 {
			old, err := a.accessGetList(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "mailing_list", id, in.Version, old.Version, old); err != nil {
				return err
			}
			before, action = old, "update"
			known = old.check()
		}
		if err := c.keep(known, before, in); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO mailing_lists (id, handle, name, description, address, archive, associates) VALUES (nullif(?1,0),?2,?3,?4,?5,?6,?7)
			ON CONFLICT (id) DO UPDATE SET handle=?2, name=?3, description=?4, address=?5, archive=?6, associates=?7 RETURNING id`, id, in.Handle, in.Name, in.Description, in.Address, in.Archive, in.Associates).Scan(&id)
		if err != nil {
			return taken(taken(err, "mailing_lists.handle", "handle"), "mailing_lists.address", "address")
		}
		if out, err = a.accessGetList(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "mailing_list", id, 0, out.Name, before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// MailingListPerson is somebody and what they said about a list.
type MailingListPerson struct {
	ID        int64   `json:"id"`
	Username  string  `json:"username"`
	Name      string  `json:"name"`
	Email     string  `json:"email"`
	Members   string  `json:"members"`
	Answer    string  `json:"answer"` // yes, no, unknown, or gone: said yes once and gets no mail any more
	ChangedAt *string `json:"changedAt"`
}

// accessPeopleOf lists the people of the list ?2 at the time ?1. Whoever may not
// sign in and never answered has nothing to do with it.
var accessPeopleOf = `(SELECT u.id, u.username, u.name, u.email, x.changed_at,
	CASE WHEN x.wanted = 0 THEN 'no' WHEN NOT (` + accessReach(`?1`) + `) THEN 'gone' WHEN x.wanted = 1 THEN 'yes' ELSE 'unknown' END AS answer,
	coalesce((SELECT group_concat(name, ', ') FROM (SELECT m.display_name AS name FROM memberships ms JOIN members m ON m.id = ms.member_id WHERE ms.user_id = u.id ORDER BY m.display_name COLLATE NOCASE)), '') AS members
	FROM users u LEFT JOIN mailing_list_answers x ON x.user_id = u.id AND x.list_id = ?2 WHERE x.wanted IS NOT NULL OR ` + accessReach(`?1`) + `)`

func (a *API) accessListPeople(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	if _, err := a.accessGetList(ctx, a.DB, id); err != nil {
		return err
	}
	now := peopleStamp(a.peopleNow())
	q := parseList(r, map[string]string{"name": "lower(coalesce(nullif(p.name,''), p.username))", "email": "lower(p.email)", "answer": "p.answer", "changed": "p.changed_at"}, "name")
	where := ` FROM ` + accessPeopleOf + ` p WHERE (?3 = '' OR p.answer = ?3) AND (p.username LIKE ?4 ESCAPE '\' OR p.name LIKE ?4 ESCAPE '\' OR p.email LIKE ?4 ESCAPE '\' OR p.members LIKE ?4 ESCAPE '\')`
	out := struct {
		Page[MailingListPerson]
		Counts map[string]int `json:"counts"` // by answer, without the filters
	}{Counts: map[string]int{}}
	args := []any{now, id, r.URL.Query().Get("answer"), q.Search}
	if err := a.DB.QueryRowContext(ctx, `SELECT count(*)`+where, args...).Scan(&out.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT p.id, p.username, p.name, p.email, p.members, p.answer, p.changed_at`+where+` ORDER BY `+q.Order+`, p.id LIMIT ?5 OFFSET ?6`, append(args, q.Limit, q.Offset)...)
	if out.Items, err = collect(rs, err, func(rs *sql.Rows, p *MailingListPerson) error {
		return rs.Scan(&p.ID, &p.Username, &p.Name, &p.Email, &p.Members, &p.Answer, &p.ChangedAt)
	}); err != nil {
		return err
	}
	type count struct {
		answer string
		n      int
	}
	rs, err = a.DB.QueryContext(ctx, `SELECT answer, count(*) FROM `+accessPeopleOf+` GROUP BY answer`, now, id)
	counts, err := collect(rs, err, func(rs *sql.Rows, c *count) error { return rs.Scan(&c.answer, &c.n) })
	if err != nil {
		return err
	}
	for _, c := range counts {
		out.Counts[c.answer] = c.n
	}
	return httpx.JSON(w, 200, out)
}

// OwnMailingList is a list as somebody sees it who can join it.
type OwnMailingList struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Address     string `json:"address"`
	Archive     string `json:"archive"`
	Wanted      *bool  `json:"wanted"` // null: never asked
}

// accessOwnLists leaves out lists that are closed to associate members, for
// people who belong to no other. Whoever is on one all the same can leave it.
func (a *API) accessOwnLists(ctx context.Context, q platformQuery, user int64) ([]OwnMailingList, error) {
	rs, err := q.QueryContext(ctx, `SELECT l.id, l.name, l.description, l.address, l.archive, x.wanted FROM mailing_lists l LEFT JOIN mailing_list_answers x ON x.list_id = l.id AND x.user_id = ?2
		WHERE l.associates OR x.wanted = 1 OR EXISTS (SELECT 1 FROM memberships ms JOIN members m ON m.id = ms.member_id WHERE ms.user_id = ?2 AND m.kind <> 'associate' AND `+accessUsable(`?1`)+`) ORDER BY l.name COLLATE NOCASE, l.id`,
		peopleStamp(a.peopleNow()), user)
	return collect(rs, err, func(rs *sql.Rows, l *OwnMailingList) error {
		return rs.Scan(&l.ID, &l.Name, &l.Description, &l.Address, &l.Archive, &l.Wanted)
	})
}

// accessAnswerLists stores what somebody said. Lists that the page did not show
// are not touched.
func (a *API) accessAnswerLists(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Wanted map[string]bool } // by the number of the list
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var out []OwnMailingList
	err := a.accessOwn(ctx, func(tx *sql.Tx, user int64) error {
		old, err := a.accessOwnLists(ctx, tx, user)
		if err != nil {
			return err
		}
		changed := false
		for key, wanted := range in.Wanted {
			id, _ := strconv.ParseInt(key, 10, 64)
			i := slices.IndexFunc(old, func(l OwnMailingList) bool { return l.ID == id })
			if i < 0 {
				return httpx.Invalid(map[string]string{"wanted": "missing"}) // deleted since the page was opened
			}
			if old[i].Wanted != nil && *old[i].Wanted == wanted {
				continue
			}
			changed = true
			if _, err := tx.ExecContext(ctx, `INSERT INTO mailing_list_answers (list_id, user_id, wanted, changed_at) VALUES (?1,?2,?3,?4) ON CONFLICT (list_id, user_id) DO UPDATE SET wanted = ?3, changed_at = ?4`,
				id, user, wanted, peopleStamp(a.peopleNow())); err != nil {
				return err
			}
		}
		if out, err = a.accessOwnLists(ctx, tx, user); err != nil || !changed {
			return err
		}
		names := func(all []OwnMailingList) map[string]string {
			var joined []string
			for _, l := range all {
				if l.Wanted != nil && *l.Wanted {
					joined = append(joined, l.Name)
				}
			}
			return map[string]string{"mailingLists": strings.Join(joined, ", ")}
		}
		return audit(ctx, tx, "update", "user", user, 0, identity.From(ctx).Username, names(old), names(out))
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"items": out})
}

// accessMatchResult says what a comparison with the real list did, by address.
type accessMatchResult struct {
	Skipped      []string `json:"skipped"`      // on the list, and wanted
	Subscribed   []string `json:"subscribed"`   // on the list, and nobody had been asked: they count as wanting it
	Unsubscribed []string `json:"unsubscribed"` // on the list and may not sign in, or the other people: never asked, or they said no
	Unknown      []string `json:"unknown"`      // on the list, and nobody here has the address
}

// accessMatch learns from the addresses on the real list who joined it there.
// Somebody who has said no here is never taken for a subscriber again.
func (a *API) accessMatch(ctx context.Context, tx *sql.Tx, list int64, addresses []string) (out accessMatchResult, err error) {
	out = accessMatchResult{[]string{}, []string{}, []string{}, []string{}}
	on := map[string]bool{} // and whether somebody here has the address
	for _, s := range addresses {
		if a, ok := accessAddress(s); ok {
			on[a] = false
		} else if s = accessNote(s); s != "" { // such as a remark of Mailman
			out.Unknown = append(out.Unknown, s)
		}
	}
	type person struct {
		id      int64
		address string
		wanted  *bool
		here    bool // may sign in, and so get mail
	}
	now := peopleStamp(a.peopleNow())
	rs, err := tx.QueryContext(ctx, `SELECT u.id, u.email, x.wanted, `+accessReach(`?1`)+` AS here FROM users u LEFT JOIN mailing_list_answers x ON x.user_id = u.id AND x.list_id = ?2 ORDER BY here DESC, u.id`, now, list)
	people, err := collect(rs, err, func(rs *sql.Rows, p *person) error {
		err := rs.Scan(&p.id, &p.address, &p.wanted, &p.here)
		p.address, _ = accessAddress(p.address)
		return err
	})
	if err != nil {
		return out, err
	}
	// Two accounts can have one address. The no of one counts for the mailbox.
	refused := map[string]bool{}
	for _, p := range people {
		if p.wanted != nil && !*p.wanted {
			refused[p.address] = true
		}
	}
	for _, p := range people {
		known, there := on[p.address]
		if there {
			on[p.address] = true
		}
		switch {
		case p.address == "":
		case !p.here:
			if there && !known {
				out.Unsubscribed = append(out.Unsubscribed, p.address)
			}
		case p.wanted != nil && *p.wanted:
			if there {
				out.Skipped = append(out.Skipped, p.address)
			}
		case p.wanted == nil && there && !refused[p.address]:
			if _, err := tx.ExecContext(ctx, `INSERT INTO mailing_list_answers (list_id, user_id, wanted, changed_at) VALUES (?,?,1,?)`, list, p.id, now); err != nil {
				return out, err
			}
			out.Subscribed = append(out.Subscribed, p.address)
		default:
			out.Unsubscribed = append(out.Unsubscribed, p.address)
		}
	}
	for address, known := range on {
		if !known {
			out.Unknown = append(out.Unknown, address)
		}
	}
	for _, group := range []*[]string{&out.Skipped, &out.Subscribed, &out.Unsubscribed, &out.Unknown} {
		slices.Sort(*group)
		*group = slices.Compact(*group)
	}
	if len(on) == 0 {
		return out, nil // rather a Mailman that did not answer than an empty list, so nobody is forgotten
	}
	// Whoever is off the list has left.
	still, err := json.Marshal(slices.Collect(maps.Keys(on)))
	if err != nil {
		return out, err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM mailing_list_leavers WHERE list_id = ? AND lower(address) NOT IN (SELECT value FROM json_each(?))`, list, string(still))
	return out, err
}
