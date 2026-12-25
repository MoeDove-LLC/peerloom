package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// The user lists of the older system. Scripts build the configuration of a TACACS
// server from them. They used to carry the password with which people sign in;
// now it is the application password that a person has marked for network devices.

// accessListed is one account as user/json gives it, with the names the older
// system had for its columns. Everything it kept beside them stays here.
type accessListed struct {
	ID       int64   `json:"id"`
	MemberID *int64  `json:"custid"`
	Username string  `json:"username"`
	Name     string  `json:"name"`
	Email    string  `json:"email"`
	Phone    *string `json:"authorisedMobile"`
	Disabled bool    `json:"disabled"`
	Hash     *string `json:"password"` // of the password for network devices, null without one
	Created  string  `json:"created_at"`
	Updated  string  `json:"updated_at"`

	mayEnter bool // may sign in at all
	operator bool // and so can have such a password
}

// accessWanted is what a caller asked for.
type accessWanted struct {
	users        []string // by name; priv then counts for nothing
	usersGiven   string
	priv         string
	allowEmpty   bool
	group, ident string
}

// accessGroup is what a group may be called. Anything else would end the
// statement and break the file for everybody.
var accessGroup = regexp.MustCompile(`^[\w.@-]{1,100}$`)

var accessRoles = map[string]string{"1": "viewer", "2": "manager", "3": "operator"}

func accessReadWanted(w http.ResponseWriter, r *http.Request) (out accessWanted, err error) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		return out, &httpx.Error{Status: 400, Code: "bad_form", Message: "The form cannot be read"}
	}
	c := check{}
	out.usersGiven = r.Form.Get("users")
	for name := range strings.SplitSeq(out.usersGiven, ",") {
		if name = strings.TrimSpace(name); name != "" && !slices.ContainsFunc(out.users, func(x string) bool { return strings.EqualFold(x, name) }) {
			out.users = append(out.users, name)
		}
	}
	if out.priv = chi.URLParam(r, "priv"); out.priv == "" { // the one in the address counts first
		out.priv = strings.TrimSpace(r.Form.Get("priv"))
	}
	if n, err := strconv.Atoi(out.priv); out.priv != "" && (err != nil || n < 0) {
		c["priv"] = "invalid"
	}
	out.allowEmpty = r.Form.Get("allow_empty") == "1"
	if out.group = "admin"; r.Form.Has("group") {
		out.group = r.Form.Get("group")
	}
	if !accessGroup.MatchString(out.group) {
		c["group"] = "invalid"
	}
	if out.ident = "2y"; r.Form.Has("bcrypt") {
		out.ident = r.Form.Get("bcrypt")
	}
	if !slices.Contains([]string{"2a", "2b", "2y"}, out.ident) {
		c["bcrypt"] = "invalid"
	}
	return out, c.err()
}

// accessMissing is somebody who should be in a list and is not.
type accessMissing struct {
	Username string `json:"username"`
	Reason   string `json:"reason"` // missing, blocked, no_password or unusable_name
}

// accessListedWords says it to whoever reads the answer in a terminal.
var accessListedWords = []struct{ reason, text string }{
	{"missing", "no account has this name"}, {"blocked", "may not sign in"}, {"no_password", "has no application password for network devices"}, {"unusable_name", "the name cannot be written in such a file"},
}

func accessTell(gone []accessMissing) string {
	var out []string
	for _, w := range accessListedWords {
		var names []string
		for _, m := range gone {
			if m.Reason == w.reason {
				names = append(names, nagiosText(m.Username))
			}
		}
		if len(names) > 0 {
			out = append(out, strings.Join(names, ", ")+": "+w.text)
		}
	}
	return strings.Join(out, "; ")
}

// accessListEmpty refuses to write a list. An empty one is valid, and whoever
// loads it is locked out of the switches: curl --fail then keeps the older file.
func accessListEmpty(gone []accessMissing) error {
	msg := "No list was written, because nobody would be in it"
	if len(gone) > 0 {
		msg = "No list was written. " + accessTell(gone)
	}
	return &httpx.Error{Status: 422, Code: "list_incomplete", Message: msg + ". Add allow_empty=1 to get the list all the same", Details: gone}
}

func (a *API) accessLoadListed(ctx context.Context, want accessWanted) ([]accessListed, error) {
	names, err := json.Marshal(want.users)
	if err != nil {
		return nil, err
	}
	role := want.priv
	if len(want.users) > 0 || strings.Trim(role, "0") == "" {
		role = ""
	} else if role = accessRoles[strings.TrimLeft(role, "0")]; role == "" {
		role = "nobody"
	}
	on, err := a.has(ctx, identity.From(ctx), fnAppPasswords)
	if err != nil {
		return nil, err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT u.id, u.default_member_id, u.username, u.name, u.email, u.phone, u.disabled, u.created_at, u.updated_at,
		(SELECT p.hash FROM app_passwords p WHERE p.user_id = u.id AND p.devices = 1 AND p.expires_at > ?1 AND ?4), `+accessHas(`1`, `?1`)+`, `+accessHas(`ms.role = 'operator'`, `?1`)+` FROM users u
		WHERE CASE WHEN json_array_length(?2) > 0 THEN u.username IN (SELECT value FROM json_each(?2)) WHEN ?3 = '' THEN 1 ELSE EXISTS (SELECT 1 FROM memberships ms JOIN members m ON m.id = ms.member_id WHERE ms.user_id = u.id AND ms.role = ?3 AND `+accessUsable(`?1`)+`) END
		ORDER BY u.id`, peopleStamp(a.peopleNow()), string(names), role, on)
	return collect(rs, err, func(rs *sql.Rows, u *accessListed) error {
		if err := rs.Scan(&u.ID, &u.MemberID, &u.Username, &u.Name, &u.Email, &u.Phone, &u.Disabled, &u.Created, &u.Updated, &u.Hash, &u.mayEnter, &u.operator); err != nil {
			return err
		}
		if !u.operator {
			u.Hash = nil // blocked, or the exchange's own member is closed
		}
		return nil
	})
}

// accessUserJSON answers with everybody, or with those who have a role somewhere.
func (a *API) accessUserJSON(w http.ResponseWriter, r *http.Request) error {
	want, err := accessReadWanted(w, r)
	if err != nil {
		return err
	}
	want.users = nil // only the text could be asked for by name
	ctx := r.Context()
	list, err := a.accessLoadListed(ctx, want)
	if err != nil {
		return err
	}
	if len(list) == 0 && !want.allowEmpty {
		return accessListEmpty(nil)
	}
	for i := range list {
		if list[i].Hash != nil && accessInBrowser(ctx) {
			*list[i].Hash = accessHidden
		}
	}
	accessLogList(ctx, "json", list)
	return httpx.JSON(w, 200, list)
}

// accessTacacsName is what tac_plus reads as one word.
var accessTacacsName = regexp.MustCompile(`^[^\s"'{}#=\\]+$`)

// accessUserText writes the users of a tac_plus configuration. Scripts put it
// between a head and an end of their own, so the shape is fixed, and what changes
// by itself stands in comments: they compare the rest.
func (a *API) accessUserText(w http.ResponseWriter, r *http.Request) error {
	want, err := accessReadWanted(w, r)
	if err != nil {
		return err
	}
	// The one in the address counts first. An empty parameter is the built-in one, as before.
	o := templateOutputOf("user-list")
	body, err := a.templateNamed(r.Context(), o.name, cmp.Or(chi.URLParam(r, "template"), r.Form.Get("template"), o.builtIn), o.builtIn)
	if err != nil {
		return err
	}
	ctx := r.Context()
	in, gone, err := a.accessChosen(ctx, want)
	if err != nil {
		return err
	}
	accessLogList(ctx, "text", in)
	return a.templateWrite(w, r, cmp.Or(body, o.standard()), accessData(ctx, want, in, gone))
}

// accessChosen are those who come into the list, and those who should and do not.
func (a *API) accessChosen(ctx context.Context, want accessWanted) (in []accessListed, gone []accessMissing, err error) {
	all, err := a.accessLoadListed(ctx, want)
	if err != nil {
		return nil, nil, err
	}
	gone = []accessMissing{}
	for _, name := range want.users {
		if !slices.ContainsFunc(all, func(u accessListed) bool { return strings.EqualFold(u.Username, name) }) {
			gone = append(gone, accessMissing{name, "missing"})
		}
	}
	for _, u := range all {
		switch {
		case !u.mayEnter:
			if len(want.users) > 0 {
				gone = append(gone, accessMissing{u.Username, "blocked"})
			}
		case u.Hash == nil || !strings.HasPrefix(*u.Hash, "$2"):
			// People of members cannot have one, so nobody is waiting for them.
			if u.operator || len(want.users) > 0 {
				gone = append(gone, accessMissing{u.Username, "no_password"})
			}
		case !accessTacacsName.MatchString(u.Username):
			gone = append(gone, accessMissing{u.Username, "unusable_name"})
		default:
			in = append(in, u)
		}
	}
	if !want.allowEmpty && (len(in) == 0 || len(want.users) > 0 && len(gone) > 0) {
		return nil, nil, accessListEmpty(gone)
	}
	return in, gone, nil
}

func accessData(ctx context.Context, want accessWanted, in []accessListed, gone []accessMissing) accessListData {
	d := accessListData{Generated: nagiosNow(), Group: want.group, BCrypt: want.ident, Priv: nagiosText(want.priv), Requested: nagiosText(want.usersGiven), Users: []accessListLine{}}
	if len(gone) > 0 {
		d.LeftOut = accessTell(gone)
	}
	for _, u := range in {
		x := accessListLine{Username: u.Username, Name: nagiosText(u.Name), Email: nagiosText(u.Email), Hash: "$" + want.ident + (*u.Hash)[3:]}
		if u.Phone != nil {
			x.Phone = nagiosText(*u.Phone)
		}
		if accessInBrowser(ctx) {
			x.Hash = accessHidden
		}
		d.Users = append(d.Users, x)
	}
	return d
}

func accessLogList(ctx context.Context, form string, list []accessListed) {
	var names []string
	for _, u := range list {
		if u.Hash != nil {
			names = append(names, u.Username)
		}
	}
	slog.InfoContext(ctx, "list of users delivered", "by", identity.From(ctx).Username, "form", form, "hashes", names)
}
