package api

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// accessMailman registers what the program behind the lists asks. The paths and
// the lines of the answers are those of the older system.
func (a *API) accessMailman(r chi.Router) {
	for path, wanted := range map[string]bool{"/mailing-list/subscribers": true, "/mailing-list/unsubscribed": false} {
		for _, form := range []string{"", "/json"} {
			handle(r, "GET", path+form+"/{list}", func(w http.ResponseWriter, r *http.Request) error {
				l, err := a.accessFindList(r.Context(), a.DB, chi.URLParam(r, "list"))
				if err != nil {
					return err
				}
				all, err := a.accessAddresses(r.Context(), a.DB, l.ID, wanted)
				if err != nil {
					return err
				}
				if form != "" {
					return httpx.JSON(w, 200, all)
				}
				return platformPlain(w, strings.Join(all, "\n")+"\n")
			})
		}
	}
	for _, form := range []string{"", "/json"} {
		handle(r, "POST", "/mailing-list/init"+form+"/{list}", func(w http.ResponseWriter, r *http.Request) error {
			r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
			err := r.ParseForm()
			if err == nil { // curl -F sends the other kind
				err = r.ParseMultipartForm(8 << 20)
			}
			if err != nil && !errors.Is(err, http.ErrNotMultipart) {
				return &httpx.Error{Status: 400, Code: "bad_form", Message: "The form cannot be read"}
			}
			// curl leaves the field out when the list is empty.
			out, err := a.MatchMailingList(r.Context(), chi.URLParam(r, "list"), strings.Split(r.Form.Get("addresses"), "\n"))
			if err != nil {
				return err
			}
			if form != "" {
				return httpx.JSON(w, 200, out)
			}
			return platformPlain(w, out.String())
		})
	}
}

// String gives one line for each address: "subscribed: ada@example.net".
func (m accessMatchResult) String() string {
	var b strings.Builder
	for _, group := range []struct {
		name string
		all  []string
	}{{"skipped", m.Skipped}, {"subscribed", m.Subscribed}, {"unsubscribed", m.Unsubscribed}, {"unknown", m.Unknown}} {
		for _, address := range group.all {
			fmt.Fprintf(&b, "%s: %s\n", group.name, address)
		}
	}
	return b.String()
}

// accessAddress returns the address in "Ada <Ada@example.net>" the way lists are
// compared, in small letters. What needs quotes keeps them.
func accessAddress(s string) (string, bool) {
	a, err := mail.ParseAddress(strings.TrimSpace(s))
	if err != nil {
		return "", false
	}
	s = (&mail.Address{Address: a.Address}).String()
	return strings.ToLower(s[1 : len(s)-1]), true
}

// accessFindList tells an exchange without any list from a wrong name.
func (a *API) accessFindList(ctx context.Context, q rowQuerier, handle string) (l MailingList, err error) {
	err = l.scan(q.QueryRowContext(ctx, `SELECT `+accessListColumns+` FROM mailing_lists l WHERE l.handle = ?2`, peopleStamp(a.peopleNow()), handle))
	if !errors.Is(err, sql.ErrNoRows) {
		return l, err
	}
	var some bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM mailing_lists)`).Scan(&some); err != nil {
		return l, err
	}
	if !some {
		return l, &httpx.Error{Status: 503, Code: "no_mailing_lists", Message: "There are no mailing lists here. Add them under Administration, Mailing lists"}
	}
	return l, httpx.NotFound("Mailing list")
}

// accessAddresses lists who belongs on a list, or who must not be on it: people
// who said no, accounts that may not sign in, whether anybody asked them or not,
// and addresses that nobody has any more. An address can belong to two accounts:
// it stays while one of them wants mail there, and only a no takes it away from
// somebody who may sign in and was never asked.
func (a *API) accessAddresses(ctx context.Context, q platformQuery, list int64, wanted bool) ([]string, error) {
	read := func(query string, args ...any) ([]string, error) {
		rs, err := q.QueryContext(ctx, query, args...)
		all, err := collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) })
		if err != nil {
			return nil, err
		}
		out := []string{}
		for _, s := range all {
			if s, ok := accessAddress(s); ok {
				out = append(out, s)
			}
		}
		slices.Sort(out)
		return slices.Compact(out), nil
	}
	now := peopleStamp(a.peopleNow())
	const answers = `SELECT u.email FROM mailing_list_answers x JOIN users u ON u.id = x.user_id WHERE x.list_id = ?1 AND `
	yes, err := read(answers+`x.wanted = 1 AND `+accessReach(`?2`), list, now)
	if err != nil || wanted {
		return yes, err
	}
	no, err := read(answers+`x.wanted = 0`, list)
	if err != nil {
		return nil, err
	}
	gone, err := read(`SELECT address FROM mailing_list_leavers WHERE list_id = ?1 UNION SELECT u.email FROM users u WHERE NOT (`+accessReach(`?2`)+`)`, list, now)
	if err != nil {
		return nil, err
	}
	here, err := read(`SELECT u.email FROM users u WHERE `+accessReach(`?1`), now)
	if err != nil {
		return nil, err
	}
	without := func(all, stay []string) []string {
		return slices.DeleteFunc(all, func(s string) bool { _, stays := slices.BinarySearch(stay, s); return stays })
	}
	out := append(without(no, yes), without(gone, here)...)
	slices.Sort(out)
	return slices.Compact(out), nil
}

// MailingListAddresses is accessAddresses for the shell.
func (a *API) MailingListAddresses(ctx context.Context, handle string, wanted bool) ([]string, error) {
	l, err := a.accessFindList(ctx, a.DB, handle)
	if err != nil {
		return nil, err
	}
	return a.accessAddresses(ctx, a.DB, l.ID, wanted)
}

// MatchMailingList compares a list with the addresses that are really on it.
func (a *API) MatchMailingList(ctx context.Context, handle string, addresses []string) (out accessMatchResult, err error) {
	err = a.tx(ctx, func(tx *sql.Tx) error {
		l, err := a.accessFindList(ctx, tx, handle)
		if err != nil {
			return err
		}
		if out, err = a.accessMatch(ctx, tx, l.ID, addresses); err != nil || len(out.Subscribed) == 0 {
			return err // scripts do this several times a day, and mostly it changes nothing
		}
		learned := map[string]int{"subscribed": len(out.Subscribed)}
		if identity.From(ctx) != nil {
			return audit(ctx, tx, "match", "mailing_list", l.ID, 0, l.Name, nil, learned)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_log (action, entity, entity_id, summary, changes) VALUES ('match', 'mailing_list', ?, ?, json_object('subscribed', json_array(NULL, ?)))`, l.ID, l.Name, len(out.Subscribed))
		return err
	})
	return out, err
}

//go:embed access_sync.sh
var accessSync string
var accessSyncTemplate = template.Must(template.New("sync").Parse(accessSync))

// MailingListScript writes the script that keeps the lists of Mailman in step.
// Mailman 2 knows a list by its handle, Mailman 3 by its address.
func (a *API) MailingListScript(ctx context.Context, mailman int) (string, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT handle, address FROM mailing_lists ORDER BY handle`)
	type list struct{ Handle, At string }
	lists, err := collect(rs, err, func(rs *sql.Rows, l *list) error { return rs.Scan(&l.Handle, &l.At) })
	if err != nil {
		return "", err
	}
	if len(lists) == 0 {
		return "", &httpx.Error{Status: 409, Code: "no_mailing_lists", Message: "There are no mailing lists yet"}
	}
	var without []string
	for i, l := range lists {
		at := l.Handle
		if mailman == 3 {
			if at = l.At; at == "" {
				without = append(without, l.Handle)
			}
		}
		lists[i].At = accessQuoted(at)
		lists[i].Handle = accessQuoted(l.Handle)
	}
	if len(without) > 0 {
		return "", &httpx.Error{Status: 409, Code: "no_list_address", Message: "Mailman 3 knows a list by its address. Enter one for: " + strings.Join(without, ", "), Details: without}
	}
	var b strings.Builder
	err = accessSyncTemplate.Execute(&b, map[string]any{"Mailman": mailman, "URL": a.BaseURL, "Lists": lists})
	return b.String(), err
}

// accessQuoted writes a word the way a shell has to be given it.
func accessQuoted(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// accessScript is for the page, which offers the text as a file.
func (a *API) accessScript(w http.ResponseWriter, r *http.Request) error {
	mailman, _ := strconv.Atoi(cmp.Or(r.URL.Query().Get("mailman"), "3"))
	if mailman != 2 && mailman != 3 {
		return httpx.Invalid(map[string]string{"mailman": "invalid"})
	}
	text, err := a.MailingListScript(r.Context(), mailman)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]string{"script": text})
}
