package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/auth"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/outbox"
	"peerloom/internal/settings"
)

// Invitation is an offer to join a member, sent to an address. The inviter
// sees the same answer whether or not the address has an account.
type Invitation struct {
	ID         int64         `json:"id"`
	MemberID   int64         `json:"memberId"`
	MemberName string        `json:"memberName"`
	Email      string        `json:"email"`
	Name       string        `json:"name"`
	Role       identity.Role `json:"role"`
	Language   string        `json:"language"`
	InvitedBy  string        `json:"invitedBy"` // empty for members and visitors when it was the exchange
	CreatedAt  string        `json:"createdAt"`
	ExpiresAt  string        `json:"expiresAt"`
	Expired    bool          `json:"expired"`
	// Undelivered says that the mail server refused the address or gave up on it.
	Undelivered bool `json:"undelivered"`
	byStaff     bool
}

const (
	peopleInviteLife = 14 * 24 * time.Hour
	peopleInviteMax  = 50 // open invitations per member
)

// Parameters: ?1 the time, ?2 the member a manager is held to, or 0.
const peopleInvitationSelect = `SELECT i.id, i.member_id, m.display_name, i.email, i.name, i.role, i.language, coalesce(nullif(u.name,''), u.username, i.invited_by_name, ''), i.created_at, i.expires_at, i.expires_at <= ?1,
	EXISTS (SELECT 1 FROM outbox_links l JOIN outbox_recipients r ON r.mail_id = l.mail_id WHERE l.kind = 'invitation' AND l.digest = i.digest AND r.status = 'failed'), i.by_staff
	FROM invitations i JOIN members m ON m.id = i.member_id LEFT JOIN users u ON u.id = i.invited_by WHERE (?2 = 0 OR i.member_id = ?2)`

func (i *Invitation) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&i.ID, &i.MemberID, &i.MemberName, &i.Email, &i.Name, &i.Role, &i.Language, &i.InvitedBy, &i.CreatedAt, &i.ExpiresAt, &i.Expired, &i.Undelivered, &i.byStaff)
}

// forMembers takes out the name of staff: members deal with the exchange.
func (i *Invitation) forMembers() {
	if i.byStaff {
		i.InvitedBy = ""
	}
}

func (a *API) peopleGetInvitation(ctx context.Context, tx *sql.Tx, id int64) (i Invitation, err error) {
	err = i.scan(tx.QueryRowContext(ctx, peopleInvitationSelect+` AND i.id = ?3`, peopleStamp(a.peopleNow()), peopleScope(identity.From(ctx)), id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Invitation")
	}
	if peopleScope(identity.From(ctx)) != 0 {
		i.forMembers()
	}
	return i, err
}

func (a *API) peopleInvitations(w http.ResponseWriter, r *http.Request) error {
	q := parseList(r, map[string]string{"created": "i.created_at"}, "created")
	// by asks for the open ones that somebody issued, before that person goes.
	by, _ := strconv.ParseInt(r.URL.Query().Get("by"), 10, 64)
	const issued = ` AND (?3 = 0 OR i.invited_by = ?3 AND i.expires_at > ?1)`
	args := []any{peopleStamp(a.peopleNow()), peopleScope(identity.From(r.Context())), by}
	rs, err := a.DB.QueryContext(r.Context(), peopleInvitationSelect+issued+` ORDER BY i.created_at DESC, i.id DESC LIMIT ?4 OFFSET ?5`, append(args, q.Limit, q.Offset)...)
	page := Page[Invitation]{}
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, i *Invitation) error { return i.scan(rs) }); err != nil {
		return err
	}
	if args[1] != int64(0) {
		for n := range page.Items {
			page.Items[n].forMembers()
		}
	}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM invitations i WHERE (?2 = 0 OR i.member_id = ?2)`+issued, args...).Scan(&page.Total); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

func (a *API) peopleInviteLetter(i Invitation, token string) peopleLetter {
	i.forMembers()
	return peopleLetter{To: i.Email, Language: i.Language, Kind: "invite", Member: i.MemberID, Links: []outbox.Link{{Kind: outbox.Invitation, Digest: auth.Digest(token)}}, Life: peopleInviteLife, Data: map[string]any{"Member": i.MemberName, "Inviter": i.InvitedBy, "Link": a.BaseURL + "/invitation#" + token, "Days": int(peopleInviteLife.Hours() / 24)}}
}

// peopleQueueInvitation sends the link. When no mail server is set up nothing
// left, so nobody has to wait before trying again.
func (a *API) peopleQueueInvitation(ctx context.Context, tx *sql.Tx, i Invitation, token string) (peopleTicket, error) {
	t, err := a.peopleQueue(ctx, tx, a.peopleInviteLetter(i, token))
	if err == nil && t.id == 0 {
		_, err = tx.ExecContext(ctx, `UPDATE invitations SET sent_at = '' WHERE id = ?`, i.ID)
	}
	return t, err
}

type peopleInvitationReply struct {
	Invitation Invitation `json:"invitation"`
	peopleDelivery
}

func (a *API) peopleInvite(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		MemberID              int64 // operators only; managers invite to their own member
		Email, Name, Language string
		Role                  identity.Role
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if scope := peopleScope(identity.From(ctx)); scope != 0 {
		in.MemberID = scope
	}
	c := check{}
	c.peopleEmail(&in.Email)
	c.line("name", &in.Name, false, 255)
	c.peopleLanguage(in.Language)
	if in.MemberID < 1 {
		c["memberId"] = "required"
	}
	if in.Role != identity.Viewer && in.Role != identity.Manager {
		c["role"] = "invalid"
	}
	if err := c.err(); err != nil {
		return err
	}
	if in.Language == "" {
		if err := a.DB.QueryRowContext(ctx, `SELECT `+settings.Language).Scan(&in.Language); err != nil {
			return err
		}
	}
	token, digest, err := auth.NewToken()
	if err != nil {
		return err
	}
	now := a.peopleNow()
	var i Invitation
	var ticket peopleTicket
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if err := peopleCheckRole(ctx, tx, in.MemberID, in.Role); err != nil {
			return err
		}
		// Whoever may invite sees the people of this member anyway.
		var known bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users u JOIN memberships ms ON ms.user_id = u.id WHERE ms.member_id = ? AND ms.role <> 'operator' AND u.email = ? COLLATE NOCASE)`, in.MemberID, in.Email).Scan(&known); err != nil {
			return err
		}
		if known {
			return httpx.Invalid(map[string]string{"email": "already_member"})
		}
		var open int
		var last string
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE email <> ?2), coalesce((SELECT sent_at FROM invitations WHERE member_id = ?1 AND email = ?2), '') FROM invitations WHERE member_id = ?1 AND expires_at > ?3`, in.MemberID, in.Email, peopleStamp(now)).Scan(&open, &last); err != nil {
			return err
		}
		if peopleJustSent(last, now) {
			return errPeopleTooSoon
		}
		if open >= peopleInviteMax {
			return &httpx.Error{Status: 409, Code: "too_many_invitations", Message: "Too many invitations are open. Withdraw some first"}
		}
		var id int64
		// Inviting an address again replaces the older invitation and its link.
		if err := tx.QueryRowContext(ctx, `INSERT INTO invitations (member_id, email, name, role, language, digest, invited_by, created_at, sent_at, expires_at, by_staff) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?8,?9,?10)
			ON CONFLICT (member_id, email) DO UPDATE SET name = ?3, role = ?4, language = ?5, digest = ?6, invited_by = ?7, created_at = ?8, sent_at = ?8, expires_at = ?9, by_staff = ?10 RETURNING id`,
			in.MemberID, in.Email, in.Name, in.Role, in.Language, digest, identity.From(ctx).UserID, peopleStamp(now), peopleStamp(now.Add(peopleInviteLife)), identity.From(ctx).Role == identity.Operator).Scan(&id); err != nil {
			return err
		}
		if i, err = a.peopleGetInvitation(ctx, tx, id); err != nil {
			return err
		}
		if ticket, err = a.peopleQueueInvitation(ctx, tx, i, token); err != nil {
			return err
		}
		return audit(ctx, tx, "create", "invitation", id, i.MemberID, i.Email+" @ "+i.MemberName, nil, i)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, peopleInvitationReply{i, a.peopleDeliver(ctx, ticket)})
}

func (a *API) peopleResendInvitation(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	token, digest, err := auth.NewToken()
	if err != nil {
		return err
	}
	ctx := r.Context()
	now := a.peopleNow()
	var i Invitation
	var ticket peopleTicket
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if _, err := a.peopleGetInvitation(ctx, tx, id); err != nil {
			return err
		}
		// From now on it is an invitation of whoever renewed it. It stays when the
		// first inviter goes and theirs are withdrawn.
		n, err := peopleAffected(tx.ExecContext(ctx, `UPDATE invitations SET digest = ?1, sent_at = ?2, expires_at = ?3, invited_by = ?6, by_staff = ?7 WHERE id = ?4 AND (sent_at <= ?5 OR sent_at > ?2)`, digest, peopleStamp(now), peopleStamp(now.Add(peopleInviteLife)), id, peopleStamp(now.Add(-time.Minute)), identity.From(ctx).UserID, identity.From(ctx).Role == identity.Operator))
		if err != nil {
			return err
		}
		if n == 0 {
			return errPeopleTooSoon
		}
		if i, err = a.peopleGetInvitation(ctx, tx, id); err != nil {
			return err
		}
		if ticket, err = a.peopleQueueInvitation(ctx, tx, i, token); err != nil {
			return err
		}
		return audit(ctx, tx, "resend", "invitation", id, i.MemberID, i.Email+" @ "+i.MemberName, nil, nil)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, peopleInvitationReply{i, a.peopleDeliver(ctx, ticket)})
}

func (a *API) peopleRevokeInvitation(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	return peopleNoContent(w, a.tx(ctx, func(tx *sql.Tx) error {
		i, err := a.peopleGetInvitation(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM invitations WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "invitation", id, i.MemberID, i.Email+" @ "+i.MemberName, i, nil)
	}))
}

// peopleWithdrawals reads which invitations go together with a person's access,
// as in ?withdraw=3,5. The dialog that asks names them and lets the reader choose:
// some may be for colleagues who are welcome, others a way back in.
func peopleWithdrawals(r *http.Request) (ids []int64, err error) {
	for _, s := range strings.Split(r.URL.Query().Get("withdraw"), ",") {
		if s == "" {
			continue
		}
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id < 1 {
			return nil, httpx.Invalid(map[string]string{"withdraw": "invalid"})
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// peopleWithdraw deletes invitations that user issued. Call it while the account
// is still there. One that was accepted, withdrawn or renewed by somebody else in
// the meantime is no longer theirs and stays as it is.
func (a *API) peopleWithdraw(ctx context.Context, tx *sql.Tx, user int64, ids []int64) error {
	for _, id := range ids {
		i, err := a.peopleGetInvitation(ctx, tx, id)
		if e := (*httpx.Error)(nil); errors.As(err, &e) && e.Status == http.StatusNotFound {
			continue
		}
		if err != nil {
			return err
		}
		n, err := peopleAffected(tx.ExecContext(ctx, `DELETE FROM invitations WHERE id = ? AND invited_by = ?`, id, user))
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		if err := audit(ctx, tx, "delete", "invitation", id, i.MemberID, i.Email+" @ "+i.MemberName, i, nil); err != nil {
			return err
		}
	}
	return nil
}

// Accepting -------------------------------------------------------------------

var errPeopleInvitation = &httpx.Error{Status: 410, Code: "invitation_gone", Message: "This invitation has expired, was withdrawn or was used already"}

// peopleOpenInvitation finds an invitation by the token from the link. The
// token is the only proof needed: it was sent to the address and nowhere else.
func (a *API) peopleOpenInvitation(ctx context.Context, q peopleQuerier, token string) (i Invitation, err error) {
	now := a.peopleNow()
	err = i.scan(q.QueryRowContext(ctx, peopleInvitationSelect+` AND i.digest = ?3 AND i.expires_at > ?1 AND m.status <> 'suspended' AND (m.left_on IS NULL OR m.left_on >= `+settings.DayAt(`?1`)+`)`,
		peopleStamp(now), 0, auth.Digest(token)))
	if errors.Is(err, sql.ErrNoRows) {
		err = errPeopleInvitation
	}
	return i, err
}

func (a *API) peopleLookupInvitation(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Token string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	i, err := a.peopleOpenInvitation(r.Context(), a.DB, in.Token)
	if err != nil {
		return err
	}
	i.forMembers()
	var known bool
	if err := a.DB.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE email = ? COLLATE NOCASE)`, i.Email).Scan(&known); err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"memberName": i.MemberName, "role": i.Role, "email": i.Email, "name": i.Name, "invitedBy": i.InvitedBy, "hasAccount": known})
}

// peopleAcceptInvitation links the signed-in account, or creates one when
// nobody is signed in.
func (a *API) peopleAcceptInvitation(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Token, Username, Name, Password, Language string } // the language of the page
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	me := identity.From(ctx)
	switch {
	case me == nil && r.Header.Get(identity.TabHeader) != "":
		return identity.ErrSignedOut // the page still shows somebody who wants to join with their account
	case me == nil:
	case me.Pending:
		return &httpx.Error{Status: 401, Code: "second_factor_required", Message: "Enter your authenticator code to continue"}
	case me.Setup:
		return identity.ErrSetup
	case me.ActorID != 0:
		return &httpx.Error{Status: 403, Code: "owner_only", Message: "Only the owner of the account can do that"}
	case in.Username != "":
		// The form for a new account, and somebody signed in in another tab since.
		return identity.ErrMemberChanged
	}
	i, err := a.peopleOpenInvitation(ctx, a.DB, in.Token)
	if err != nil {
		return err
	}
	var hash string
	if me == nil {
		c := check{}
		c.peopleUsername(&in.Username)
		c.line("name", &in.Name, true, 255)
		c.peopleLanguage(in.Language)
		if code := identity.CheckNewPassword(in.Password, in.Username, i.Email); code != "" {
			c["password"] = code
		}
		if err := c.err(); err != nil {
			return err
		}
		if err := a.peopleCheckPassword(ctx, "password", in.Password, in.Username, i.Email); err != nil {
			return err
		}
		if hash, err = auth.Hash(ctx, in.Password); err != nil {
			return err
		}
	}
	username := in.Username
	err = a.tx(ctx, func(tx *sql.Tx) error {
		// Look again: two clicks at once must not both succeed.
		if i, err = a.peopleOpenInvitation(ctx, tx, in.Token); err != nil {
			return err
		}
		ctx := ctx
		var user int64
		if me != nil {
			user, username = me.UserID, me.Username
		} else {
			if err := tx.QueryRowContext(ctx, `INSERT INTO users (username, name, email, password_hash, default_member_id, prefs) VALUES (?,?,?,?,?,json_object('language',?)) RETURNING id`,
				in.Username, in.Name, strings.ToLower(i.Email), hash, i.MemberID, cmp.Or(in.Language, i.Language)).Scan(&user); err != nil {
				return taken(err, "users.username", "username")
			}
			ctx = identity.With(ctx, &identity.Principal{UserID: user, Username: in.Username})
			if err := audit(ctx, tx, "create", "user", user, i.MemberID, in.Username, nil, map[string]any{"username": in.Username, "name": in.Name, "email": i.Email}); err != nil {
				return err
			}
		}
		// Someone who is linked already keeps the role they have.
		var id int64
		err := tx.QueryRowContext(ctx, `INSERT INTO memberships (user_id, member_id, role) VALUES (?,?,?) ON CONFLICT DO NOTHING RETURNING id`, user, i.MemberID, i.Role).Scan(&id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM invitations WHERE id = ?`, i.ID); err != nil {
			return err
		}
		if id == 0 {
			return nil
		}
		return audit(ctx, tx, "create", "membership", id, i.MemberID, username+" @ "+i.MemberName, nil, Membership{ID: id, MemberID: i.MemberID, MemberName: i.MemberName, Role: i.Role})
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"username": username, "memberId": i.MemberID, "memberName": i.MemberName})
}
