package api

import (
	"context"
	"database/sql"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
	"peerloom/internal/settings"
)

// MailSender names the interface without importing the package in api.go,
// where "mail" already means net/mail.
type MailSender = mail.Sender

// peopleRoutes covers accounts, memberships, invitations, the account pages
// and the mail server settings.
func (a *API) peopleRoutes(operator, manager, viewer, public chi.Router) {
	a.ID.WeakPassword = a.peopleWeakPassword // the sign-in itself sends no mail
	handle(manager, "GET", "/users", a.peopleList)
	handle(manager, "GET", "/users/{id}", a.peopleShow)
	handle(operator, "GET", "/users/member-options", a.peopleMemberOptions)
	handle(operator, "POST", "/users", a.peopleCreate)
	handle(operator, "PUT", "/users/{id}", a.peopleUpdate)
	handle(operator, "POST", "/users/{id}/block", a.peopleBlock(true))
	handle(operator, "POST", "/users/{id}/unblock", a.peopleBlock(false))
	handle(manager, "DELETE", "/users/{id}", a.peopleDelete)
	handle(manager, "POST", "/users/{id}/unlock", a.peopleUnlock)
	handle(manager, "POST", "/users/{id}/access-mail", a.peopleAccessMail)
	handle(operator, "DELETE", "/users/{id}/second-factor", a.peopleDropSecondFactor)
	handle(operator, "DELETE", "/users/{id}/peeringdb", a.pdbDisconnectUser)
	handle(operator, "GET", "/users/{id}/logins", a.peopleUserLogins)
	handle(operator, "POST", "/users/{id}/memberships", a.peopleAddMembership)
	handle(manager, "PUT", "/memberships/{id}", a.peopleChangeRole)
	handle(manager, "DELETE", "/memberships/{id}", a.peopleRemoveMembership)

	handle(operator, "POST", "/users/{id}/act-as", a.peopleActAs)
	handle(viewer, "DELETE", "/session/acting", a.peopleStopActing)

	limit := peopleLimiter{max: 30, window: 10 * time.Minute}
	limited := func(h httpx.Handler) httpx.Handler {
		return func(w http.ResponseWriter, r *http.Request) error {
			if !limit.allow(a.ID.ClientIP(r), a.peopleNow()) {
				return &httpx.Error{Status: 429, Code: "too_many_requests", Message: "Too many requests from this address. Try again later"}
			}
			return h(w, r)
		}
	}
	handle(manager, "GET", "/invitations", a.peopleInvitations)
	handle(manager, "POST", "/invitations", a.peopleInvite)
	handle(manager, "POST", "/invitations/{id}/resend", a.peopleResendInvitation)
	handle(manager, "DELETE", "/invitations/{id}", a.peopleRevokeInvitation)
	handle(public, "POST", "/invitations/lookup", limited(a.peopleLookupInvitation))
	handle(public, "POST", "/invitations/accept", limited(a.peopleAcceptInvitation))

	handle(public, "GET", "/session/ways", a.pdbWays)
	handle(public, "POST", "/session/peeringdb", a.pdbAgain)
	handle(public, "POST", "/session/recovery-code", a.peopleRecoverySignIn)
	handle(public, "POST", "/password/forgot", limited(a.peopleForgot))
	handle(public, "POST", "/password/reset/check", limited(a.peopleCheckReset))
	handle(public, "POST", "/password/reset", limited(a.peopleReset))

	handle(viewer, "GET", "/account", a.peopleAccount)
	handle(viewer, "PUT", "/account", peopleSelf(a.peopleSaveProfile))
	handle(viewer, "PUT", "/account/username", peopleSelf(a.peopleSaveUsername))
	handle(viewer, "PUT", "/account/password", peopleSelf(a.peopleSavePassword))
	handle(viewer, "POST", "/account/email", peopleSelf(a.peopleRequestEmail))
	handle(viewer, "DELETE", "/account/email", peopleSelf(a.peopleCancelEmail))
	handle(public, "POST", "/account/email/confirm", limited(a.peopleConfirmEmail))
	handle(viewer, "POST", "/account/peeringdb", peopleSelf(a.pdbAskToConnect))
	handle(viewer, "DELETE", "/account/peeringdb", peopleSelf(a.pdbDisconnect))
	handle(viewer, "GET", "/account/sessions", a.peopleSessions)
	handle(viewer, "DELETE", "/account/sessions", peopleSelf(a.peopleEndSessions))
	handle(viewer, "DELETE", "/account/sessions/{sid}", peopleSelf(a.peopleEndSessions))
	handle(viewer, "GET", "/account/logins", a.peopleOwnLogins)
	handle(viewer, "GET", "/account/keys", a.peopleKeys)
	handle(viewer, "GET", "/account/keys/uses", a.peopleKeyUses)
	handle(viewer, "POST", "/account/keys", peopleSelf(a.peopleCreateKey))
	handle(viewer, "PUT", "/account/keys/{id}", peopleSelf(a.peopleUpdateKey))
	handle(viewer, "DELETE", "/account/keys/{id}", peopleSelf(a.peopleDeleteKey))
	// People who have to turn it on can reach nothing but this.
	setup := public.With(identity.RequireForSetup(identity.Viewer))
	handle(setup, "POST", "/account/second-factor", peopleSelf(a.peopleBeginSecondFactor))
	handle(setup, "PUT", "/account/second-factor", peopleSelf(a.peopleEnableSecondFactor))
	handle(viewer, "POST", "/account/second-factor/remove", peopleSelf(a.peopleRemoveSecondFactor))
	handle(viewer, "POST", "/account/second-factor/recovery-codes", peopleSelf(a.peopleNewRecoveryCodes))

	handle(operator, "GET", "/mail-settings", a.peopleMailSettings)
	handle(operator, "PUT", "/mail-settings", a.peopleSaveMailSettings)
	handle(operator, "POST", "/mail-settings/test", a.peopleTestMail)
}

// peopleSelf guards what belongs to the account's owner alone. An operator
// acting as someone may look, but must not leave a password, a key or an
// authenticator behind.
func peopleSelf(h httpx.Handler) httpx.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		if p := identity.From(r.Context()); p.ActorID != 0 || p.SessionDigest() == "" {
			return &httpx.Error{Status: 403, Code: "owner_only", Message: "Only the owner of the account can do that"}
		}
		return h(w, r)
	}
}

func (a *API) peopleNow() time.Time {
	if a.ID.Now != nil {
		return a.ID.Now().UTC()
	}
	return time.Now().UTC()
}

func peopleStamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// peopleScope is the member a manager is held to, or 0 for operators.
func peopleScope(p *identity.Principal) int64 {
	if p.Role == identity.Operator {
		return 0
	}
	return p.MemberID
}

type peopleQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

var peopleUsername = regexp.MustCompile(`^[a-z0-9._-]{3,255}$`)

func (c check) peopleUsername(v *string) {
	*v = strings.ToLower(strings.TrimSpace(*v))
	if *v == "" {
		c["username"] = "required"
	} else if !peopleUsername.MatchString(*v) {
		c["username"] = "username"
	}
}

func (c check) peopleEmail(v *string) {
	*v = strings.ToLower(*v)
	if c.email("email", v); *v == "" {
		c["email"] = "required"
	}
}

// lastDay reads the last day of an API key or an application password, which can
// be a year away at most.
func (c check) lastDay(v string, now time.Time) time.Time {
	today := now.Truncate(24 * time.Hour)
	last, err := time.Parse(time.DateOnly, v)
	switch {
	case v == "":
		c["lastDay"] = "required"
	case err != nil:
		c["lastDay"] = "invalid"
	case !last.After(today) || last.After(today.AddDate(1, 0, 0)):
		c["lastDay"] = "within_year"
	}
	return last
}

func (c check) peopleLanguage(v string) {
	if !slices.Contains([]string{"", "en", "zh"}, v) {
		c["language"] = "invalid"
	}
}

func peopleNoContent(w http.ResponseWriter, err error) error {
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}

func peopleAffected(res sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// peopleLimiter slows down anonymous endpoints that send mail or test tokens.
type peopleLimiter struct {
	max    int
	window time.Duration
	mu     sync.Mutex
	since  time.Time
	hits   map[string]int
}

func (l *peopleLimiter) allow(ip string, now time.Time) bool {
	ip = identity.Source(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hits == nil || now.Sub(l.since) >= l.window {
		l.since, l.hits = now, map[string]int{}
	}
	l.hits[ip]++
	return l.hits[ip] <= l.max
}

// peopleEndAll ends every session the user has, including those in which they
// act as someone else, and voids links that could start a new one. A change of
// address that waits for its click is one of them: whoever knew the old password
// may have asked for it.
func peopleEndAll(ctx context.Context, tx *sql.Tx, user int64, except string) (int64, error) {
	if err := peopleDropLinks(ctx, tx, user); err != nil {
		return 0, err
	}
	return peopleAffected(tx.ExecContext(ctx, `DELETE FROM sessions WHERE (user_id = ?1 OR actor_id = ?1) AND digest <> ?2`, user, except))
}

// peopleReads gives, in a query, the language of the mail to a person. u is
// their row in users; until somebody chose one it is that of the exchange.
func peopleReads(u string) string {
	return `coalesce(nullif(json_extract(` + u + `.prefs, '$.language'), ''), ` + settings.Language + `)`
}
