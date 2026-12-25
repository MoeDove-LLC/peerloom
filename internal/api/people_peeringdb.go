package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/auth"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
)

// PeeringDB says who somebody is and for which networks they act. Accounts and
// access to members stay here and follow from that at each sign-in. The client
// secret goes to pdbToken and nowhere else, so these are not settings.
const (
	pdbAuthorize = "https://auth.peeringdb.com/oauth2/authorize/"
	pdbToken     = "https://auth.peeringdb.com/oauth2/token/"
	pdbProfile   = "https://auth.peeringdb.com/profile/v1" // no slash at the end

	pdbStart  = "/auth/login/peeringdb" // both as in the older system, so that a registration there keeps working
	pdbReturn = "/auth/login/peeringdb/callback"

	pdbTripLife = 10 * time.Minute // to sign in and agree over there
	pdbTimeout  = 10 * time.Second // for everything asked about one person
	pdbUpdate   = 2                // the bit of "perms" that lets somebody change a network
)

// pdbRefusal ends a sign-in with PeeringDB. The code goes into the address of the
// page that explains it.
type pdbRefusal string

func (r pdbRefusal) Error() string { return "sign-in with PeeringDB refused: " + string(r) }

type pdbSettings struct {
	SignIn    bool
	ClientID  string
	NewPeople string // the role that new access gets at most, or "none"
	secret    string
}

// role is what PeeringDB gives. Without new accounts, people who connected theirs
// still get access to their networks, but the least there is.
func (s pdbSettings) role(mayUpdate bool) identity.Role {
	if s.NewPeople == string(identity.Manager) && mayUpdate {
		return identity.Manager
	}
	return identity.Viewer
}

// pdbSettings also says whether sign-in with PeeringDB works at all. The settings
// page refuses to switch it on while something is missing, but the import does
// not know the address of this site, and a key can get lost.
func (a *API) pdbSettings(ctx context.Context, q settings.Queryer) (s pdbSettings, on bool, err error) {
	if err := settings.Read(ctx, q, "peeringdb", &s); err != nil || !s.SignIn || s.ClientID == "" || !a.pdbHTTPS() {
		return s, false, err
	}
	if s.secret, err = settings.OpenSecret(ctx, q, a.Box, "peeringdb.clientSecret"); err != nil {
		slog.WarnContext(ctx, "sign-in with PeeringDB is off until its client secret is entered again", "err", err)
		return s, false, nil
	}
	return s, s.secret != "", nil
}

func (a *API) pdbHTTPS() bool { return strings.HasPrefix(a.BaseURL, "https://") }

// pdbRule refuses settings with which nobody could sign in with PeeringDB.
func (a *API) pdbRule(ctx context.Context, tx *sql.Tx, changes map[string]json.RawMessage) error {
	const on, id, secret = "peeringdb.signIn", "peeringdb.clientId", "peeringdb.clientSecret"
	if changes[on] == nil && changes[id] == nil && changes[secret] == nil {
		return nil
	}
	c, s := check{}, pdbSettings{}
	if err := settings.Read(ctx, tx, "peeringdb", &s); err != nil {
		return err
	}
	if s.SignIn {
		if s.ClientID == "" {
			c[id] = "required"
		}
		if stored, err := settings.OpenSecret(ctx, tx, a.Box, secret); err != nil || stored == "" {
			c[secret] = "required"
		}
		if !a.pdbHTTPS() {
			c[on] = "needs_https"
		}
	}
	var given string
	if _ = json.Unmarshal(changes[secret], &given); strings.HasPrefix(strings.TrimSpace(given), "pbkdf2_") {
		c[secret] = "hashed_secret" // what PeeringDB shows once the registration is saved
	}
	return c.err()
}

// PeeringDBLinks registers the addresses that a browser goes through. The caller
// loads sessions. Both always answer with a redirect.
func (a *API) PeeringDBLinks(r chi.Router) {
	gate := &pdbGate{each: peopleLimiter{max: 30, window: 10 * time.Minute}, seats: make(chan struct{}, 4), used: map[string]int64{}}
	handle(r, "GET", pdbStart, a.pdbBegin)
	handle(r, "GET", pdbReturn, func(w http.ResponseWriter, r *http.Request) error {
		trip := a.pdbTrip(r)
		http.SetCookie(w, a.pdbCookie("", -1))
		if err := a.pdbFinish(w, r, gate, trip); err != nil {
			return a.pdbRefuse(w, r, trip, err)
		}
		if trip.Connect {
			trip.Next += "?peeringdb=connected"
		}
		// A file to keep would leave the browser at PeeringDB. The interface opens the page of documents first.
		if strings.HasPrefix(trip.Next, "/docstore/file/") || strings.HasPrefix(trip.Next, "/api/documents/") {
			trip.Next = "/login?" + url.Values{"next": {trip.Next}}.Encode()
		}
		return pdbRedirect(w, r, trip.Next)
	})
}

// pdbWays tells the sign-in page what it can offer besides the password.
func (a *API) pdbWays(w http.ResponseWriter, r *http.Request) error {
	_, on, err := a.pdbSettings(r.Context(), a.DB)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]bool{"peeringdb": on})
}

// pdbSession is the person who is signed in here. People who still owe a code
// count as visitors, and so do API keys.
func pdbSession(ctx context.Context) *identity.Principal {
	if p := identity.From(ctx); p.Settled() && p.SessionDigest() != "" {
		return p
	}
	return nil
}

func pdbRedirect(w http.ResponseWriter, r *http.Request, to string) error {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, to, http.StatusFound)
	return nil
}

// pdbRefuse leads to a page that explains what went wrong: the sign-in page, or
// the account of somebody who is signed in.
func (a *API) pdbRefuse(w http.ResponseWriter, r *http.Request, t pdbTrip, err error) error {
	code := pdbRefusal("failed")
	var e *httpx.Error
	switch {
	case errors.As(err, &code):
	case errors.As(err, &e) && (e.Code == "no_member" || e.Code == "disabled"):
		code = pdbRefusal(e.Code)
	case errors.Is(err, identity.ErrSignedOut):
		code = "again"
	default:
		slog.ErrorContext(r.Context(), "sign-in with PeeringDB failed", "err", err)
	}
	q := url.Values{"peeringdb": {string(code)}}
	// The first two mean that this person has no session left either.
	if p := pdbSession(r.Context()); p != nil && (code != "no_member" && code != "disabled" || p.UserID != t.User) {
		return pdbRedirect(w, r, "/account/security?"+q.Encode())
	}
	if t.Next != "" && t.Next != "/" {
		q.Set("next", t.Next)
	}
	return pdbRedirect(w, r, "/login?"+q.Encode())
}

// pdbNext keeps the way back inside this site, by the rule of the sign-in page.
// A browser drops tabs and line breaks from an address, so that "/\t/host" would
// lead to host; url.Parse refuses them. It also reads "/\host" like "//host", and
// http.Redirect makes that out of "/./\host", so no backslash at all.
func pdbNext(s string) string {
	if _, err := url.Parse(s); err != nil || len(s) > 600 || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.Contains(s, `\`) {
		return "/"
	}
	return s
}

// The way there and back ------------------------------------------------------

// pdbTrip is what the browser keeps while its owner is at PeeringDB, sealed. The
// server remembers nothing about visitors who only set out.
type pdbTrip struct {
	State    string `json:"s"`
	Verifier string `json:"v"`
	Next     string `json:"n"`
	Language string `json:"l,omitempty"` // of the page
	User     int64  `json:"u,omitempty"` // who was signed in here: nobody else may come back
	Member   int64  `json:"m,omitempty"` // for whom User acted
	Connect  bool   `json:"c,omitempty"` // the account of User, rather than sign in
	Instead  bool   `json:"i,omitempty"` // of anybody who is signed in here by then, see pdbAgain
	Ends     int64  `json:"e"`
}

const pdbPlace = "peeringdb:trip"

func (a *API) pdbCookie(value string, maxAge int) *http.Cookie {
	name := "peerloom-pdb"
	if a.ID.Secure {
		name = "__Host-" + name
	}
	return &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: a.ID.Secure, SameSite: http.SameSiteLaxMode}
}

// pdbDepart gives the browser its cookie and returns where it has to go.
func (a *API) pdbDepart(w http.ResponseWriter, s pdbSettings, t pdbTrip) (string, error) {
	var err error
	if t.State, _, err = auth.NewToken(); err != nil {
		return "", err
	}
	if t.Verifier, _, err = auth.NewToken(); err != nil {
		return "", err
	}
	t.Ends = a.peopleNow().Add(pdbTripLife).Unix()
	b, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	http.SetCookie(w, a.pdbCookie(a.Box.Seal(pdbPlace, string(b)), int(pdbTripLife.Seconds())))
	sum := sha256.Sum256([]byte(t.Verifier))
	return pdbAuthorize + "?" + url.Values{"response_type": {"code"}, "client_id": {s.ClientID}, "redirect_uri": {a.BaseURL + pdbReturn}, "scope": {"profile email networks"},
		"state": {t.State}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}.Encode(), nil
}

// pdbTrip reads the cookie. Without a good one there is no state.
func (a *API) pdbTrip(r *http.Request) (t pdbTrip) {
	c, err := r.Cookie(a.pdbCookie("", 0).Name)
	if err != nil {
		return t
	}
	b, err := a.Box.Open(pdbPlace, c.Value)
	if err != nil || json.Unmarshal([]byte(b), &t) != nil {
		return pdbTrip{}
	}
	return t
}

// pdbLanguage is that of the page with the link, or the one in which the interface
// shows itself to this browser.
func pdbLanguage(r *http.Request) string {
	if l := r.URL.Query().Get("lang"); l == "en" || l == "zh" {
		return l
	}
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "zh") {
		return "zh"
	}
	return "en"
}

func (a *API) pdbBegin(w http.ResponseWriter, r *http.Request) error {
	t := pdbTrip{Next: pdbNext(r.URL.Query().Get("next")), Language: pdbLanguage(r)}
	s, on, err := a.pdbSettings(r.Context(), a.DB)
	p := pdbSession(r.Context())
	switch {
	case err != nil:
	case !on:
		err = pdbRefusal("off")
	case p != nil && p.ActorID != 0:
		err = pdbRefusal("other_session")
	case p != nil:
		t.User, t.Member = p.UserID, p.MemberID
	}
	var to string
	if err == nil {
		to, err = a.pdbDepart(w, s, t)
	}
	if err != nil {
		return a.pdbRefuse(w, r, t, err)
	}
	return pdbRedirect(w, r, to)
}

// pdbAgain is the way for a page that stays while its person signs in again. The
// session may have ended, or be somebody else's by now. That one ends as well, but
// not before PeeringDB has vouched for the person of the page. Whoever could send
// people here with a link could change the account they work in, so this is no
// link: the server refuses such a request when another site makes it.
func (a *API) pdbAgain(w http.ResponseWriter, r *http.Request) error {
	var in struct{ UserID, MemberID int64 }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.UserID < 1 {
		return httpx.Invalid(map[string]string{"userId": "required"}) // or it would mean anybody
	}
	s, on, err := a.pdbSettings(r.Context(), a.DB)
	if err != nil {
		return err
	}
	if !on {
		return errPDBOff
	}
	to, err := a.pdbDepart(w, s, pdbTrip{Next: "/", Language: pdbLanguage(r), User: in.UserID, Member: in.MemberID, Instead: true})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]string{"url": to})
}

// pdbFinish does what the browser set out for.
func (a *API) pdbFinish(w http.ResponseWriter, r *http.Request, gate *pdbGate, t pdbTrip) error {
	ctx, q, now := r.Context(), r.URL.Query(), a.peopleNow()
	s, on, err := a.pdbSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	p := pdbSession(ctx)
	switch {
	case !on:
		return pdbRefusal("off")
	case t.State == "" || t.Ends <= now.Unix() || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(t.State)) != 1:
		return pdbRefusal("again")
	case !gate.each.allow(a.ID.ClientIP(r), now):
		return pdbRefusal("busy")
	case !gate.first(t, now):
		return pdbRefusal("again")
	case p != nil && !t.Instead && (p.UserID != t.User || p.ActorID != 0):
		return pdbRefusal("other_session")
	case t.Connect && p == nil:
		return pdbRefusal("again")
	case q.Get("error") == "access_denied":
		return pdbRefusal("cancelled")
	case q.Get("error") != "":
		slog.ErrorContext(ctx, "PeeringDB refused to sign people in for this site", "answer", pdbCode(q.Get("error")))
		return pdbRefusal("rejected")
	case q.Get("code") == "" || len(q.Get("code")) > 1000:
		return pdbRefusal("again") // nothing to ask about
	}
	leave, err := gate.enter(ctx)
	if err != nil {
		return err
	}
	who, err := a.pdbAsk(ctx, s, t, q.Get("code"))
	leave()
	if err != nil {
		return err
	}
	if !who.VerifiedUser || !who.VerifiedEmail {
		return pdbRefusal("unverified")
	}
	if t.Connect {
		return a.pdbConnect(ctx, who)
	}
	user, err := a.pdbAccount(ctx, who, t.User, t.Language)
	if err != nil {
		return err
	}
	return a.ID.EnterPeeringDB(w, r, user, t.Member, t.Language)
}

// pdbGate limits how much strangers can make this server ask PeeringDB.
type pdbGate struct {
	each  peopleLimiter // for one address
	seats chan struct{} // for everybody at the same time
	mu    sync.Mutex
	used  map[string]int64 // states that came back, with the time when they would have ended anyway
}

// first reports whether nobody has come back with this cookie before.
func (g *pdbGate) first(t pdbTrip, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for state, ends := range g.used {
		if ends <= now.Unix() {
			delete(g.used, state)
		}
	}
	_, again := g.used[t.State]
	g.used[t.State] = t.Ends
	return !again
}

func (g *pdbGate) enter(ctx context.Context) (leave func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, pdbTimeout)
	defer cancel()
	select {
	case g.seats <- struct{}{}:
		return func() { <-g.seats }, nil
	case <-ctx.Done():
		return nil, pdbRefusal("busy")
	}
}

// Asking PeeringDB ------------------------------------------------------------

type pdbPerson struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Email         string `json:"email"`
	VerifiedUser  bool   `json:"verified_user"`
	VerifiedEmail bool   `json:"verified_email"`
	Networks      []struct {
		ASN   int64 `json:"asn"`
		Perms int64 `json:"perms"`
	} `json:"networks"`
}

// asns lists the networks as JSON for a query, and says which the person may
// change.
func (p pdbPerson) asns() (list string, mayUpdate map[int64]bool) {
	all := []int64{}
	mayUpdate = map[int64]bool{}
	for _, n := range p.Networks {
		if n.ASN > 0 {
			all = append(all, n.ASN)
			mayUpdate[n.ASN] = mayUpdate[n.ASN] || n.Perms&pdbUpdate != 0
		}
	}
	b, _ := json.Marshal(all)
	return string(b), mayUpdate
}

var pdbPlain = regexp.MustCompile(`^[a-z_]{1,40}$`)

// pdbCode keeps anything but an error code of OAuth out of the log.
func pdbCode(s string) string {
	if pdbPlain.MatchString(s) {
		return s
	}
	return "unknown"
}

// pdbAsk changes the code for the profile. The access token is not kept: it has
// no use afterwards. Errors never quote what was sent or received.
func (a *API) pdbAsk(ctx context.Context, s pdbSettings, t pdbTrip, code string) (who pdbPerson, err error) {
	ctx, cancel := context.WithTimeout(ctx, pdbTimeout)
	defer cancel()
	var given struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	// As the older system did, which is known to work: everything in the form.
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {a.BaseURL + pdbReturn}, "client_id": {s.ClientID}, "client_secret": {s.secret}, "code_verifier": {t.Verifier}}
	status, err := a.pdbCall(ctx, http.MethodPost, pdbToken, form, "", 64<<10, &given)
	switch {
	case given.Error == "invalid_grant":
		return who, pdbRefusal("again")
	case given.Error != "" || status == http.StatusUnauthorized:
		slog.ErrorContext(ctx, "PeeringDB does not accept this site. Compare the client ID and the client secret in the settings with the registration there", "answer", pdbCode(given.Error), "status", status)
		return who, pdbRefusal("rejected")
	case err == nil && (status != http.StatusOK || given.AccessToken == ""):
		err = errors.New("status " + strconv.Itoa(status) + " and no token")
	}
	if err == nil {
		status, err = a.pdbCall(ctx, http.MethodGet, pdbProfile, nil, given.AccessToken, 4<<20, &who)
	}
	switch {
	case err != nil:
	case status != http.StatusOK:
		err = errors.New("status " + strconv.Itoa(status))
	case who.ID < 1 || who.Networks == nil:
		// Without the list nobody can tell whether the person has left a network.
		err = errors.New("the profile lacks a number or the networks")
	}
	if err != nil {
		slog.WarnContext(ctx, "PeeringDB could not be asked who signs in", "err", err)
		return who, pdbRefusal("unavailable")
	}
	return who, nil
}

func (a *API) pdbCall(ctx context.Context, method, address string, form url.Values, token string, most int64, into any) (status int, err error) {
	req, err := http.NewRequestWithContext(ctx, method, address, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Peerloom")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := http.Client{Transport: a.PeeringDB, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return 0, err // names the address, which holds no secret
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, most)) // what is longer can no longer be read
	if err != nil {
		return res.StatusCode, err
	}
	if json.Unmarshal(body, into) != nil && res.StatusCode == http.StatusOK {
		return res.StatusCode, errors.New("the answer cannot be read") // the reason would quote it
	}
	return res.StatusCode, nil
}

// Accounts and access ---------------------------------------------------------

// pdbAccount finds the account of a person, or creates it, and brings its access
// up to date. only is the account it has to be, or 0.
func (a *API) pdbAccount(ctx context.Context, who pdbPerson, only int64, language string) (id int64, err error) {
	ended := false
	err = a.tx(ctx, func(tx *sql.Tx) error {
		s, on, err := a.pdbSettings(ctx, tx)
		if err != nil {
			return err
		}
		if !on {
			return pdbRefusal("off")
		}
		var username string
		var disabled, follows bool
		err = tx.QueryRowContext(ctx, `SELECT id, username, disabled, follows_peeringdb FROM users WHERE peeringdb_id = ?`, who.ID).Scan(&id, &username, &disabled, &follows)
		created := errors.Is(err, sql.ErrNoRows)
		switch {
		case err != nil && !created:
			return err
		case only != 0 && only != id:
			return pdbRefusal("not_yours")
		case disabled:
			return identity.ErrDisabled
		case created:
			if id, username, err = a.pdbCreate(ctx, tx, s, who, language); err != nil {
				return err
			}
		}
		ctx := identity.With(ctx, &identity.Principal{UserID: id, Username: username})
		if created {
			if err := audit(ctx, tx, "peeringdb_account", "user", id, 0, username, nil, map[string]any{"username": username, "name": pdbName(who), "email": strings.ToLower(who.Email)}); err != nil {
				return err
			}
		} else if follows {
			if err := a.pdbFollow(ctx, tx, id, who); err != nil {
				return err
			}
		}
		if err := a.pdbAccess(ctx, tx, s, id, who, !created); err != nil {
			return err
		}
		u, err := a.peopleGet(ctx, tx, id)
		if err != nil || len(u.Memberships) > 0 {
			return err
		}
		if created {
			return pdbRefusal("no_network") // and nothing was created
		}
		// As when the last member of an account is deleted: nobody could use it.
		ended = true
		if err := audit(ctx, tx, "peeringdb_account_ended", "user", id, 0, username, u, nil); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
		return err
	})
	if err != nil {
		return 0, err
	}
	a.post().Soon()
	if ended {
		return 0, pdbRefusal("no_member")
	}
	return id, nil
}

// pdbName is the name PeeringDB knows, or nothing if it is no name.
func pdbName(who pdbPerson) string {
	c := check{}
	if c.line("name", &who.Name, true, 255); len(c) > 0 {
		return ""
	}
	return who.Name
}

var (
	pdbNotInUsername = regexp.MustCompile(`[^a-z0-9._-]`)
	pdbNotLegible    = regexp.MustCompile(`[^a-z0-9]`)
)

// pdbUsername makes a username like the older system did. A name with too few
// letters for that, such as a Chinese one, gives way to the number.
func pdbUsername(who pdbPerson) string {
	name := strings.ToLower(pdbName(who))
	if len(pdbNotLegible.ReplaceAllString(name, "")) < 3 {
		return "peeringdb-" + strconv.FormatInt(who.ID, 10)
	}
	name = strings.Trim(pdbNotInUsername.ReplaceAllString(name, "."), ".")
	return name[:min(len(name), 200)]
}

func (a *API) pdbCreate(ctx context.Context, tx *sql.Tx, s pdbSettings, who pdbPerson, language string) (id int64, username string, err error) {
	c := check{}
	if c.peopleEmail(&who.Email); c.err() != nil {
		slog.WarnContext(ctx, "PeeringDB sent a mail address that cannot be used", "person", who.ID)
		return 0, "", pdbRefusal("unavailable")
	}
	var known, former bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = ? COLLATE NOCASE), EXISTS (SELECT 1 FROM users WHERE former_peeringdb_id = ?)`, who.Email, who.ID).Scan(&known, &former); err != nil {
		return 0, "", err
	}
	if known {
		return 0, "", pdbRefusal("known_address")
	}
	if former {
		return 0, "", pdbRefusal("disconnected") // or a new account would get around a block of the old one
	}
	if s.NewPeople == "none" {
		return 0, "", pdbRefusal("no_new_accounts")
	}
	base := pdbUsername(who)
	for n := 1; ; n++ {
		username = base
		if n > 1 {
			username += strconv.Itoa(n)
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO users (username, name, email, prefs, peeringdb_id, follows_peeringdb) VALUES (?,?,?,json_object('language',?),?,1) ON CONFLICT (username) DO NOTHING RETURNING id`,
			username, pdbName(who), who.Email, language, who.ID).Scan(&id)
		if !errors.Is(err, sql.ErrNoRows) {
			return id, username, err
		}
	}
}

// pdbFollow keeps name and address of an account that came from PeeringDB like
// they are there.
func (a *API) pdbFollow(ctx context.Context, tx *sql.Tx, id int64, who pdbPerson) error {
	old, err := a.peopleGet(ctx, tx, id)
	if err != nil {
		return err
	}
	c := check{}
	name, email := cmp.Or(pdbName(who), old.Name), who.Email
	if c.peopleEmail(&email); c.err() != nil || strings.EqualFold(email, old.Email) {
		email = old.Email
	}
	if name == old.Name && email == old.Email {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET name = ?, email = ?, updated_at = ? WHERE id = ?`, name, email, peopleStamp(a.peopleNow()), id); err != nil {
		return err
	}
	if email != old.Email {
		// Links already sent to the old address must stop working.
		if err := peopleDropLinks(ctx, tx, id); err != nil {
			return err
		}
		if err := a.peopleTell(ctx, tx, peopleLetter{To: old.Email, Language: old.Language, Kind: "moved", Data: map[string]any{"Username": old.Username}}); err != nil {
			return err
		}
	}
	u, err := a.peopleGet(ctx, tx, id)
	if err != nil {
		return err
	}
	return audit(ctx, tx, "update", "user", id, 0, u.Username, old, u)
}

// pdbAccess takes and gives access the way PeeringDB lists the networks of the
// person now. Access given by hand is never touched, and neither are the
// exchange's own member and the role of an operator.
func (a *API) pdbAccess(ctx context.Context, tx *sql.Tx, s pdbSettings, id int64, who pdbPerson, tell bool) error {
	asns, mayUpdate := who.asns()
	u, err := a.peopleGet(ctx, tx, id)
	if err != nil {
		return err
	}
	scan := func(rs *sql.Rows, m *Membership) error { return rs.Scan(&m.ID, &m.MemberID, &m.MemberName, &m.Role) }
	rs, err := tx.QueryContext(ctx, `SELECT ms.id, m.id, m.display_name, ms.role FROM memberships ms JOIN members m ON m.id = ms.member_id
		WHERE ms.user_id = ? AND ms.source = 'peeringdb' AND ms.role <> 'operator' AND m.kind <> 'internal' AND (m.allow_peeringdb_login = 0 OR m.asn IS NULL OR m.asn NOT IN (SELECT value FROM json_each(?))) ORDER BY m.id`, id, asns)
	gone, err := collect(rs, err, scan)
	if err != nil {
		return err
	}
	for _, m := range gone {
		m.FromPeeringDB = true
		// An invitation to an address of their own would be a way back in.
		rs, err := tx.QueryContext(ctx, `SELECT id FROM invitations WHERE invited_by = ? AND member_id = ?`, id, m.MemberID)
		open, err := collect(rs, err, func(rs *sql.Rows, n *int64) error { return rs.Scan(n) })
		if err != nil {
			return err
		}
		if err := a.peopleWithdraw(ctx, tx, id, open); err != nil {
			return err
		}
		if err := peopleDropMembership(ctx, tx, id, m.MemberID); err != nil {
			return err
		}
		if err := audit(ctx, tx, "peeringdb_access_ended", "membership", m.ID, m.MemberID, u.Username+" @ "+m.MemberName, m, nil); err != nil {
			return err
		}
	}
	// Somebody gave by hand again what had been taken away.
	if _, err := tx.ExecContext(ctx, `DELETE FROM peeringdb_refused WHERE peeringdb_id = ? AND member_id IN (SELECT member_id FROM memberships WHERE user_id = ? AND (role <> 'viewer' OR rest IS NULL))`, who.ID, id); err != nil {
		return err
	}
	type member struct {
		Membership
		asn     int64
		lowered bool
	}
	rs, err = tx.QueryContext(ctx, `SELECT m.id, m.display_name, m.asn, r.rest IS NOT NULL FROM members m LEFT JOIN peeringdb_refused r ON r.peeringdb_id = ?4 AND r.member_id = m.id
		WHERE m.asn IN (SELECT value FROM json_each(?1)) AND m.kind IN ('full','probono') AND m.status = 'normal' AND m.allow_peeringdb_login = 1
		AND (m.joined_on IS NULL OR m.joined_on <= `+settings.DayAt(`?2`)+`) AND (m.left_on IS NULL OR m.left_on >= `+settings.DayAt(`?2`)+`)
		AND NOT EXISTS (SELECT 1 FROM memberships WHERE user_id = ?3 AND member_id = m.id) AND (r.member_id IS NULL OR r.rest IS NOT NULL) ORDER BY m.id`,
		asns, peopleStamp(a.peopleNow()), id, who.ID)
	found, err := collect(rs, err, func(rs *sql.Rows, m *member) error { return rs.Scan(&m.MemberID, &m.MemberName, &m.asn, &m.lowered) })
	if err != nil {
		return err
	}
	for _, m := range found {
		m.Role, m.FromPeeringDB = s.role(mayUpdate[m.asn] && !m.lowered), true
		if err := tx.QueryRowContext(ctx, `INSERT INTO memberships (user_id, member_id, role, source) VALUES (?,?,?,'peeringdb') RETURNING id`, id, m.MemberID, m.Role).Scan(&m.ID); err != nil {
			return err
		}
		if err := audit(ctx, tx, "peeringdb_access", "membership", m.ID, m.MemberID, u.Username+" @ "+m.MemberName, nil, m.Membership); err != nil {
			return err
		}
		if tell {
			if err := a.peopleNotice(ctx, tx, id, "added", map[string]any{"Member": m.MemberName}); err != nil {
				return err
			}
		}
	}
	return nil
}

// pdbKeepAway remembers that somebody took access away by hand, so that PeeringDB
// does not give it back at the next sign-in. member 0 means all of them, when the
// account is deleted: the person could come back with a new one. Whoever has
// disconnected before is meant as well, or connecting again would undo it. rest is
// the role they keep when theirs was only lowered, otherwise empty.
func pdbKeepAway(ctx context.Context, tx *sql.Tx, user, member int64, rest identity.Role) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO peeringdb_refused (peeringdb_id, member_id, rest) SELECT p.value, ms.member_id, nullif(?3,'') FROM users u JOIN memberships ms ON ms.user_id = u.id JOIN json_each(json_array(u.peeringdb_id, u.former_peeringdb_id)) p
		WHERE u.id = ?1 AND p.value IS NOT NULL AND (?2 = 0 OR ms.member_id = ?2) ON CONFLICT DO UPDATE SET rest = excluded.rest`, user, member, rest)
	return err
}

// Connecting an account that exists already -------------------------------------

var errPDBOff = &httpx.Error{Status: 409, Code: "pdb_off", Message: "Sign-in with PeeringDB is switched off"}

// pdbAskToConnect asks for the password, because whoever controls the PeeringDB
// account can sign in here afterwards. The browser then goes to the address.
func (a *API) pdbAskToConnect(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Password string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	me := identity.From(ctx)
	s, on, err := a.pdbSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	if !on {
		return errPDBOff
	}
	if err := a.ID.ConfirmPassword(ctx, me, in.Password); err != nil {
		return err
	}
	to, err := a.pdbDepart(w, s, pdbTrip{Next: "/account/security", User: me.UserID, Connect: true})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]string{"url": to})
}

func (a *API) pdbConnect(ctx context.Context, who pdbPerson) error {
	_, err := a.peopleChange(ctx, "connect_peeringdb", func(tx *sql.Tx, id int64) error {
		s, on, err := a.pdbSettings(ctx, tx)
		if err != nil {
			return err
		}
		if !on {
			return pdbRefusal("off")
		}
		n, err := peopleAffected(tx.ExecContext(ctx, `UPDATE users SET peeringdb_id = ?, updated_at = ? WHERE id = ? AND peeringdb_id IS NULL`, who.ID, peopleStamp(a.peopleNow()), id))
		if taken(err, "users.peeringdb_id", "") != err {
			return pdbRefusal("taken")
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return pdbRefusal("already")
		}
		// It is a way in that a new password does not close, so the owner hears of it.
		if err := a.peopleNotice(ctx, tx, id, "peeringdb-on", nil); err != nil {
			return err
		}
		// Not in the name of the session, which sees no more than the member it acts for.
		ctx := identity.With(ctx, &identity.Principal{UserID: id})
		if err := a.pdbAccess(ctx, tx, s, id, who, true); err != nil {
			return err
		}
		// What an earlier connection had given may have ended just now.
		u, err := a.peopleGet(ctx, tx, id)
		if err == nil && len(u.Memberships) == 0 {
			err = pdbRefusal("no_network")
		}
		return err
	})
	if err == nil {
		a.post().Soon()
	}
	return err
}

// pdbDisconnect is for the owner. Without a password nobody could sign in again.
func (a *API) pdbDisconnect(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	out, err := a.peopleChange(ctx, "disconnect_peeringdb", func(tx *sql.Tx, id int64) error {
		var password bool
		if err := tx.QueryRowContext(ctx, `SELECT password_hash <> '' FROM users WHERE id = ?`, id).Scan(&password); err != nil {
			return err
		}
		if !password {
			return &httpx.Error{Status: 409, Code: "no_password", Message: "Choose a password first, or you could not sign in any more"}
		}
		return a.pdbForget(ctx, tx, id, identity.From(ctx).SessionDigest())
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) pdbDisconnectUser(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var u User
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := a.peopleGet(ctx, tx, id)
		if err != nil {
			return err
		}
		if me := identity.From(ctx); me.UserID == id || me.ActorID == id {
			return errPeopleOwn // the account page sees to it that there is a password
		}
		if err := a.pdbForget(ctx, tx, id, ""); err != nil {
			return err
		}
		if u, err = a.peopleGet(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "disconnect_peeringdb", "user", id, 0, u.Username, old, u)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, u)
}

// pdbForget separates an account from PeeringDB and ends the sessions that came
// from there, except the one with the given digest. Access stays: whoever looks
// after a member can take it away.
func (a *API) pdbForget(ctx context.Context, tx *sql.Tx, id int64, except string) error {
	n, err := peopleAffected(tx.ExecContext(ctx, `UPDATE users SET former_peeringdb_id = peeringdb_id, peeringdb_id = NULL, follows_peeringdb = 0, updated_at = ? WHERE id = ? AND peeringdb_id IS NOT NULL`, peopleStamp(a.peopleNow()), id))
	if err != nil {
		return err
	}
	if n == 0 {
		return &httpx.Error{Status: 409, Code: "not_connected", Message: "This account is not connected to PeeringDB"}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE (user_id = ?1 OR actor_id = ?1) AND peeringdb_until IS NOT NULL AND digest <> ?2`, id, except)
	return err
}
