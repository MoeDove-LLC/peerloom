package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// MemberContact is a person at a member. A contact is not an account; HasLogin
// says whether someone with the same address can sign in for that member.
type MemberContact struct {
	ID         int64                   `json:"id"`
	MemberID   int64                   `json:"memberId"`
	MemberName string                  `json:"memberName"`
	Name       string                  `json:"name"`
	Position   string                  `json:"position"`
	Email      string                  `json:"email"`
	Phone      string                  `json:"phone"`
	Mobile     string                  `json:"mobile"`
	Notes      string                  `json:"notes,omitempty"` // exchange staff only
	HasLogin   bool                    `json:"hasLogin"`
	Groups     []MemberContactGroupRef `json:"groups"`
	Version    int64                   `json:"version"` // see fresh
}

type MemberContactGroupRef struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Active bool   `json:"active"`
}

// MemberContactGroup collects contacts across members. Groups of the kind
// "role" say what a person does; members assign those themselves. Every other
// kind is for exchange staff.
type MemberContactGroup struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Description  string `json:"description"`
	Active       bool   `json:"active"`
	MaxPerMember int64  `json:"maxPerMember"` // 0 means no limit
	Contacts     int    `json:"contacts"`     // read only
	Version      int64  `json:"version"`      // see fresh
}

const membersRoleKind = "role"

const membersContactColumns = `c.id, c.member_id, m.display_name, c.name, coalesce(c.position,''), coalesce(c.email,''), coalesce(c.phone,''), coalesce(c.mobile,''), coalesce(c.notes,''),
	EXISTS (SELECT 1 FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE ms.member_id = c.member_id AND u.email = c.email COLLATE NOCASE),
	(SELECT json_group_array(json_object('id', g.id, 'name', g.name, 'kind', g.kind, 'active', json(iif(g.active, 'true', 'false'))) ORDER BY g.kind <> 'role', g.name COLLATE NOCASE)
		FROM contact_group_members cg JOIN contact_groups g ON g.id = cg.group_id WHERE cg.contact_id = c.id), c.version`

func (c *MemberContact) scan(row interface{ Scan(...any) error }) error {
	var groups string
	if err := row.Scan(&c.ID, &c.MemberID, &c.MemberName, &c.Name, &c.Position, &c.Email, &c.Phone, &c.Mobile, &c.Notes, &c.HasLogin, &groups, &c.Version); err != nil {
		return err
	}
	return json.Unmarshal([]byte(groups), &c.Groups)
}

// forMember hides what only exchange staff may see.
func (c *MemberContact) forMember() {
	c.Notes = ""
	c.Groups = slices.DeleteFunc(c.Groups, func(g MemberContactGroupRef) bool { return g.Kind != membersRoleKind || !g.Active })
}

// membersGetContact answers "not found" for contacts of another member, so
// their ids reveal nothing.
func membersGetContact(ctx context.Context, q membersQuerier, id int64) (c MemberContact, err error) {
	err = c.scan(q.QueryRowContext(ctx, `SELECT `+membersContactColumns+` FROM contacts c JOIN members m ON m.id = c.member_id WHERE c.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !identity.From(ctx).CanSee(c.MemberID)) {
		return MemberContact{}, httpx.NotFound("Contact")
	}
	return c, err
}

func (a *API) membersContactQuery(r *http.Request, search string) (string, []any, error) {
	v, p := r.URL.Query(), identity.From(r.Context())
	where := []string{`1 = 1`}
	var args []any
	member, _ := strconv.ParseInt(v.Get("member"), 10, 64)
	if p.Role != identity.Operator {
		if member != 0 && !p.CanSee(member) {
			return "", nil, httpx.NotFound("Member")
		}
		member = p.MemberID
	}
	if member != 0 {
		where, args = append(where, `c.member_id = ?`), append(args, member)
	}
	if strings.TrimSpace(v.Get("q")) != "" {
		where = append(where, `(c.name LIKE ? ESCAPE '\' OR c.email LIKE ? ESCAPE '\' OR c.position LIKE ? ESCAPE '\' OR c.phone LIKE ? ESCAPE '\' OR c.mobile LIKE ? ESCAPE '\' OR m.name LIKE ? ESCAPE '\')`)
		args = append(args, search, search, search, search, search, search)
	}
	if group, _ := strconv.ParseInt(v.Get("group"), 10, 64); group != 0 {
		cond := `EXISTS (SELECT 1 FROM contact_group_members cg JOIN contact_groups g ON g.id = cg.group_id WHERE cg.contact_id = c.id AND g.id = ?`
		if p.Role != identity.Operator {
			cond += ` AND g.kind = 'role' AND g.active = 1`
		}
		where, args = append(where, cond+`)`), append(args, group)
	}
	return ` FROM contacts c JOIN members m ON m.id = c.member_id WHERE ` + strings.Join(where, " AND "), args, nil
}

var membersContactSort = map[string]string{"name": "c.name COLLATE NOCASE", "member": "m.display_name COLLATE NOCASE", "position": "c.position COLLATE NOCASE", "email": "c.email COLLATE NOCASE"}

func (a *API) membersContacts(w http.ResponseWriter, r *http.Request) error {
	q := parseList(r, membersContactSort, "name")
	from, args, err := a.membersContactQuery(r, q.Search)
	if err != nil {
		return err
	}
	page := Page[MemberContact]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+from, args...).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT `+membersContactColumns+from+` ORDER BY `+q.Order+`, c.id LIMIT ? OFFSET ?`, append(args, q.Limit, q.Offset)...)
	if page.Items, err = collect(rs, err, membersScanContact(r)); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

func membersScanContact(r *http.Request) func(*sql.Rows, *MemberContact) error {
	staff := identity.From(r.Context()).Role == identity.Operator
	return func(rs *sql.Rows, c *MemberContact) error {
		err := c.scan(rs)
		if !staff {
			c.forMember()
		}
		return err
	}
}

func (a *API) membersContactsCSV(w http.ResponseWriter, r *http.Request) error {
	q := parseList(r, membersContactSort, "name")
	from, args, err := a.membersContactQuery(r, q.Search)
	if err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT `+membersContactColumns+from+` ORDER BY `+q.Order+`, c.id`, args...)
	rows, err := collect(rs, err, membersScanContact(r))
	if err != nil {
		return err
	}
	out := [][]string{{"id", "member", "name", "position", "email", "phone", "mobile", "groups"}}
	for _, c := range rows {
		var groups []string
		for _, g := range c.Groups {
			groups = append(groups, g.Name)
		}
		out = append(out, []string{strconv.FormatInt(c.ID, 10), c.MemberName, c.Name, c.Position, c.Email, c.Phone, c.Mobile, strings.Join(groups, ", ")})
	}
	return membersSendCSV(w, "contacts.csv", out)
}

func (a *API) membersContactCreate(w http.ResponseWriter, r *http.Request) error {
	return a.membersSaveContact(w, r, 0)
}

func (a *API) membersContactUpdate(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	return a.membersSaveContact(w, r, id)
}

type membersContactInput struct {
	MemberID int64   `json:"memberId"`
	Name     string  `json:"name"`
	Position string  `json:"position"`
	Email    string  `json:"email"`
	Phone    string  `json:"phone"`
	Mobile   string  `json:"mobile"`
	Notes    *string `json:"notes"`
	GroupIDs []int64 `json:"groupIds"`
	Version  int64   `json:"version"` // see fresh
}

func (in *membersContactInput) check(c check) {
	c.line("name", &in.Name, true, 255)
	c.line("position", &in.Position, false, 255)
	c.email("email", &in.Email)
	c.line("phone", &in.Phone, false, 25)
	c.line("mobile", &in.Mobile, false, 25)
}

func (a *API) membersSaveContact(w http.ResponseWriter, r *http.Request, id int64) error {
	var in membersContactInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	p := identity.From(ctx)
	staff := p.Role == identity.Operator
	c := check{}
	in.check(c)
	if in.Notes != nil {
		c.text("notes", in.Notes, false, 65535)
		if !staff {
			c["notes"] = "staff_only"
		}
	}
	if !staff {
		if in.MemberID != 0 && in.MemberID != p.MemberID {
			return httpx.NotFound("Member")
		}
		in.MemberID = p.MemberID
	} else if in.MemberID == 0 && id == 0 {
		c["memberId"] = "required"
	}
	var out MemberContact
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var old MemberContact
		var before any
		action := "create"
		if id != 0 {
			var err error
			if old, err = membersGetContact(ctx, tx, id); err != nil {
				return err
			}
			cur := old
			if !staff {
				cur.Groups = slices.Clone(old.Groups)
				cur.forMember()
			}
			if err := fresh(ctx, tx, "contact", id, in.Version, old.Version, cur); err != nil {
				return err
			}
			known, was := check{}, membersContactInput{Name: old.Name, Position: old.Position, Email: old.Email, Phone: old.Phone, Mobile: old.Mobile}
			was.check(known)
			if err := c.keep(known, was, in); err != nil {
				return err
			}
			if in.MemberID != 0 && in.MemberID != old.MemberID {
				return httpx.Invalid(map[string]string{"memberId": "fixed"})
			}
			in.MemberID, before, action = old.MemberID, membersContactLog(old), "update"
		} else if err := c.err(); err != nil {
			return err
		} else {
			var known bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE id = ?)`, in.MemberID).Scan(&known); err != nil {
				return err
			}
			if !known {
				return httpx.Invalid(map[string]string{"memberId": "missing"})
			}
		}
		notes := old.Notes
		if in.Notes != nil {
			notes = *in.Notes
		}
		// Check the groups first, so a full group leaves nothing half saved.
		groups, err := membersPickGroups(ctx, tx, in.MemberID, &old, in.GroupIDs, staff)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO contacts (id, member_id, name, position, email, phone, mobile, notes) VALUES (nullif(?1,0),?2,?3,nullif(?4,''),nullif(?5,''),nullif(?6,''),nullif(?7,''),nullif(?8,''))
			ON CONFLICT (id) DO UPDATE SET name=?3, position=nullif(?4,''), email=nullif(?5,''), phone=nullif(?6,''), mobile=nullif(?7,''), notes=nullif(?8,'') RETURNING id`,
			id, in.MemberID, in.Name, in.Position, in.Email, in.Phone, in.Mobile, notes).Scan(&id); err != nil {
			return err
		}
		had := func(g int64) bool {
			return slices.ContainsFunc(old.Groups, func(x MemberContactGroupRef) bool { return x.ID == g })
		}
		for _, g := range old.Groups {
			if !slices.Contains(groups, g.ID) {
				if _, err := tx.ExecContext(ctx, `DELETE FROM contact_group_members WHERE contact_id = ? AND group_id = ?`, id, g.ID); err != nil {
					return err
				}
			}
		}
		for _, g := range groups {
			if had(g) {
				continue // written again it would count as a change
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO contact_group_members (contact_id, group_id) VALUES (?,?)`, id, g); err != nil {
				return err
			}
		}
		if out, err = membersGetContact(ctx, tx, id); err != nil {
			return err
		}
		after := membersContactLog(out)
		if d, err := diff(before, after); err != nil || d == "{}" {
			return err
		}
		return audit(ctx, tx, action, "contact", id, out.MemberID, out.Name, before, after)
	})
	if err != nil {
		return err
	}
	if !staff {
		out.forMember()
	}
	return httpx.JSON(w, 200, out)
}

// membersPickGroups decides which groups a contact ends up in. Groups the
// editor cannot see, because they are inactive or meant for staff, are kept.
func membersPickGroups(ctx context.Context, tx *sql.Tx, member int64, old *MemberContact, want []int64, staff bool) ([]int64, error) {
	rs, err := tx.QueryContext(ctx, `SELECT g.id, g.name, g.kind, g.active, g.max_per_member, (SELECT count(*) FROM contact_group_members cg JOIN contacts c ON c.id = cg.contact_id WHERE cg.group_id = g.id AND c.member_id = ?1 AND c.id <> ?2)
		FROM contact_groups g ORDER BY g.id`, member, old.ID)
	all, err := collect(rs, err, func(rs *sql.Rows, g *MemberContactGroup) error {
		return rs.Scan(&g.ID, &g.Name, &g.Kind, &g.Active, &g.MaxPerMember, &g.Contacts)
	})
	if err != nil {
		return nil, err
	}
	var out []int64
	var full []Blocker
	for _, g := range all {
		had := slices.ContainsFunc(old.Groups, func(x MemberContactGroupRef) bool { return x.ID == g.ID })
		asked := slices.Contains(want, g.ID)
		editable := g.Active && (staff || g.Kind == membersRoleKind)
		switch {
		case !editable && asked && !had:
			return nil, httpx.Invalid(map[string]string{"groupIds": map[bool]string{true: "group_inactive", false: "staff_only"}[staff]})
		case !editable && had, editable && asked && had:
			out = append(out, g.ID)
		case editable && asked:
			if g.MaxPerMember > 0 && int64(g.Contacts) >= g.MaxPerMember {
				full = append(full, Blocker{Kind: "group", ID: g.ID, Label: g.Name})
			}
			out = append(out, g.ID)
		}
		want = slices.DeleteFunc(want, func(id int64) bool { return id == g.ID })
	}
	if len(want) > 0 {
		return nil, httpx.Invalid(map[string]string{"groupIds": "missing"})
	}
	if len(full) > 0 {
		return nil, &httpx.Error{Status: 422, Code: "invalid", Message: "Some fields need attention", Fields: map[string]string{"groupIds": "group_full"}, Details: full}
	}
	return out, nil
}

func membersContactLog(c MemberContact) map[string]any {
	var groups []string
	for _, g := range c.Groups {
		groups = append(groups, g.Name)
	}
	return membersWithout(map[string]any{"name": c.Name, "position": c.Position, "email": c.Email, "phone": c.Phone, "mobile": c.Mobile, "notes": c.Notes, "groups": strings.Join(groups, ", "), "version": c.Version})
}

func (a *API) membersContactDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	err = a.tx(r.Context(), func(tx *sql.Tx) error {
		old, err := membersGetContact(r.Context(), tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM contacts WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(r.Context(), tx, "delete", "contact", id, old.MemberID, old.Name, membersContactLog(old), nil)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Contact groups ----------------------------------------------------------------

const membersGroupColumns = `g.id, g.name, g.kind, coalesce(g.description,''), g.active, g.max_per_member, (SELECT count(*) FROM contact_group_members WHERE group_id = g.id), g.version`

func (g *MemberContactGroup) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&g.ID, &g.Name, &g.Kind, &g.Description, &g.Active, &g.MaxPerMember, &g.Contacts, &g.Version)
}

func membersGetGroup(ctx context.Context, q membersQuerier, id int64) (g MemberContactGroup, err error) {
	err = g.scan(q.QueryRowContext(ctx, `SELECT `+membersGroupColumns+` FROM contact_groups g WHERE g.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Contact group")
	}
	return g, err
}

// membersGroups lists every group for staff and the assignable roles for
// members. Member counts would tell a member about others, so they get none.
func (a *API) membersGroups(w http.ResponseWriter, r *http.Request) error {
	staff := identity.From(r.Context()).Role == identity.Operator
	q := parseList(r, map[string]string{"name": "g.name COLLATE NOCASE", "kind": "g.kind", "contacts": "7"}, "name")
	const where = ` FROM contact_groups g WHERE (?1 OR (g.kind = 'role' AND g.active = 1)) AND (g.name LIKE ?2 ESCAPE '\' OR g.description LIKE ?2 ESCAPE '\')`
	page := Page[MemberContactGroup]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+where, staff, q.Search).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT `+membersGroupColumns+where+` ORDER BY `+q.Order+`, g.id LIMIT ?3 OFFSET ?4`, staff, q.Search, q.Limit, q.Offset)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, g *MemberContactGroup) error {
		err := g.scan(rs)
		if !staff {
			g.Contacts = 0
		}
		return err
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

var membersKindCode = regexp.MustCompile(`^[a-z0-9_-]{1,20}$`)

func (a *API) membersSaveGroup(w http.ResponseWriter, r *http.Request, id int64) error {
	in := struct {
		Name         string `json:"name"`
		Kind         string `json:"kind"`
		Description  string `json:"description"`
		Active       bool   `json:"active"`
		MaxPerMember int64  `json:"maxPerMember"`
		Version      int64  `json:"version"` // see fresh
	}{Kind: membersRoleKind, Active: true}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	c.line("name", &in.Name, true, 60)
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	if !membersKindCode.MatchString(in.Kind) {
		c["kind"] = "code"
	}
	c.line("description", &in.Description, false, 255)
	if in.MaxPerMember < 0 || in.MaxPerMember > 1000 {
		c["maxPerMember"] = "range"
	}
	ctx := r.Context()
	var out MemberContactGroup
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var before any
		action := "create"
		if id != 0 {
			old, err := membersGetGroup(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "contact_group", id, in.Version, old.Version, old); err != nil {
				return err
			}
			before, action = old, "update"
		}
		if err := c.keepLines(before, in); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO contact_groups (id, name, kind, description, active, max_per_member) VALUES (nullif(?1,0),?2,?3,nullif(?4,''),?5,?6)
			ON CONFLICT (id) DO UPDATE SET name=?2, kind=?3, description=nullif(?4,''), active=?5, max_per_member=?6 RETURNING id`, id, in.Name, in.Kind, in.Description, in.Active, in.MaxPerMember).Scan(&id)
		if err != nil {
			return taken(err, "contact_groups.name", "name")
		}
		if out, err = membersGetGroup(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "contact_group", id, 0, out.Name, before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) membersGroupDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	err = a.tx(r.Context(), func(tx *sql.Tx) error {
		old, err := membersGetGroup(r.Context(), tx, id)
		if err != nil {
			return err
		}
		if err := refuseIfUsed(r.Context(), tx, id, `SELECT 'contact', c.id, c.name || ' (' || m.display_name || ')' FROM contact_group_members cg JOIN contacts c ON c.id = cg.contact_id JOIN members m ON m.id = c.member_id WHERE cg.group_id = ?`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM contact_groups WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(r.Context(), tx, "delete", "contact_group", id, 0, old.Name, old, nil)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// membersGroupDefaults creates the usual roles on request. A migration would
// have to guess whether an exchange wants them or is about to import its own.
func (a *API) membersGroupDefaults(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Names []string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if len(in.Names) == 0 || len(in.Names) > 20 {
		return httpx.Invalid(map[string]string{"names": "required"})
	}
	ctx, added := r.Context(), []string{}
	err := a.tx(ctx, func(tx *sql.Tx) error {
		for i := range in.Names {
			c := check{}
			if c.line("names", &in.Names[i], true, 60); len(c) > 0 {
				return c.err()
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO contact_groups (name, kind) VALUES (?, 'role') ON CONFLICT (name) DO NOTHING`, in.Names[i])
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				added = append(added, in.Names[i])
			}
		}
		if len(added) == 0 {
			return nil
		}
		return audit(ctx, tx, "create", "contact_group", 0, 0, strings.Join(added, ", "), nil, map[string]int{"count": len(added)})
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"added": added})
}
