package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/routerconf"
	"peerloom/internal/routerops"
	tmpl "peerloom/internal/texts"
)

// ownTemplate is a text that the exchange has written itself: the shape of a
// machine output, lines for generated configuration, or the wording of a mail.
type ownTemplate struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`     // output, lines or mail
	Target   string `json:"target"`   // which output, place or mail
	Name     string `json:"name"`     // the last part of an address, or what people call the lines
	Language string `json:"language"` // of a mail
	Subject  string `json:"subject"`
	Body     string `json:"body"`
	Enabled  bool   `json:"enabled"`

	// Where lines apply. What is empty does not narrow anything.
	RouterID   *int64 `json:"routerId"`
	RouterKind string `json:"routerKind"`
	ASN        *int64 `json:"asn"`
	VLANID     *int64 `json:"vlanId"`
	Family     *int   `json:"family"`
	Version    int64  `json:"version"` // see fresh
}

func (x *ownTemplate) title() string {
	switch x.Kind {
	case "output":
		return x.Target + "/" + x.Name
	case "mail":
		return x.Target + " (" + x.Language + ")"
	}
	return x.Name
}

const templateColumns = `t.id, t.kind, t.target, t.name, t.language, t.subject, t.body, t.enabled, t.router_id, t.router_kind, t.asn, t.vlan_id, t.family, t.version`

func (x *ownTemplate) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&x.ID, &x.Kind, &x.Target, &x.Name, &x.Language, &x.Subject, &x.Body, &x.Enabled, &x.RouterID, &x.RouterKind, &x.ASN, &x.VLANID, &x.Family, &x.Version)
}

func getTemplate(ctx context.Context, q rowQuerier, id int64) (x ownTemplate, err error) {
	err = x.scan(q.QueryRowContext(ctx, `SELECT `+templateColumns+` FROM templates t WHERE t.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Template")
	}
	return x, err
}

var templateName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,59}$`)

// check also empties what does not belong to the kind.
func (x *ownTemplate) check() check {
	c := check{}
	x.Name = strings.TrimSpace(x.Name)
	x.Body = strings.ReplaceAll(x.Body, "\r\n", "\n")
	switch {
	case strings.TrimSpace(x.Body) == "":
		c["body"] = "required"
	case len(x.Body) > tmpl.MaxBody:
		c["body"] = "too_long"
	case !utf8.ValidString(x.Body) || strings.ContainsFunc(x.Body, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }):
		c["body"] = "characters"
	}
	if x.Kind != "lines" {
		x.Enabled, x.RouterID, x.RouterKind, x.ASN, x.VLANID, x.Family = true, nil, "", nil, nil, nil
	}
	if x.Kind != "mail" {
		x.Language, x.Subject = "", ""
	}
	switch x.Kind {
	case "output":
		o := templateOutputOf(x.Target)
		if o == nil {
			c["target"] = "choice"
			break
		}
		if x.Name == "" {
			c["name"] = "required"
		} else if !templateName.MatchString(x.Name) {
			c["name"] = "slug"
		} else if x.Name == o.builtIn {
			c["name"] = "taken"
		}
	case "lines":
		c.line("name", &x.Name, true, 100)
		place, bird := routerconf.Place(x.Target), slices.Contains(routerconf.Places, routerconf.Place(x.Target))
		if !bird && templatePlaceOf(x.Target) == nil {
			c["target"] = "choice"
			break
		}
		if !place.PerMember() {
			x.ASN = nil
		}
		if x.RouterID != nil { // which says the rest
			x.RouterKind, x.VLANID, x.Family = "", nil, nil
		}
		if !bird {
			x.RouterID, x.RouterKind, x.VLANID, x.Family = nil, "", nil, nil
		}
		if x.RouterKind != "" && !place.In(routerconf.Kind(x.RouterKind)) {
			c["routerKind"] = "place"
		}
		if x.ASN != nil && (*x.ASN < 1 || *x.ASN > 4294967295) {
			c["asn"] = "asn"
		}
		if x.Family != nil && *x.Family != 4 && *x.Family != 6 {
			c["family"] = "choice"
		}
	case "mail":
		x.Name = ""
		if templateMailOf(x.Target) == nil {
			c["target"] = "choice"
		}
		if x.Language != "en" && x.Language != "zh" {
			c["language"] = "choice"
		}
		c.line("subject", &x.Subject, true, 1000)
	default:
		c["kind"] = "choice"
	}
	return c
}

// lines are those of a router's configuration.
func (x *ownTemplate) lines() routerconf.Lines {
	l := routerconf.Lines{ID: x.ID, Place: routerconf.Place(x.Target), Name: x.Name, Body: x.Body}
	if x.ASN != nil {
		l.ASN = uint32(*x.ASN)
	}
	return l
}

// templateProblem says why a template cannot be used, and what it was tried with.
type templateProblem struct {
	tmpl.Error
	At   string `json:"at,omitempty"`   // the case, such as a router or a VLAN
	Text string `json:"text,omitempty"` // the line of a configuration that BIRD refuses
}

func templateProblemOf(err error, at string) *templateProblem {
	var e *tmpl.Error
	if !errors.As(err, &e) {
		return nil
	}
	return &templateProblem{Error: *e, At: at}
}

func (p *templateProblem) refuse() error {
	return &httpx.Error{Status: 422, Code: "template_wrong", Message: "The template cannot be used, " + p.Error.Error(), Fields: map[string]string{"body": "template_wrong"}, Details: p}
}

func (a *API) templateRoutes(operator chi.Router) {
	handle(operator, "GET", "/templates", a.templateList)
	handle(operator, "GET", "/templates/start", a.templateStart)
	handle(operator, "POST", "/templates/preview", a.templatePreview)
	handle(operator, "GET", "/templates/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		x, err := getTemplate(r.Context(), a.DB, id)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, x)
	})
	handle(operator, "POST", "/templates", func(w http.ResponseWriter, r *http.Request) error { return a.saveTemplate(w, r, 0) })
	handle(operator, "PUT", "/templates/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.saveTemplate(w, r, id)
	})
	handle(operator, "DELETE", "/templates/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		ctx := r.Context()
		if was, err := getTemplate(ctx, a.DB, id); err != nil {
			return err
		} else if was.Kind == "lines" { // other lines can need them
			gone := was
			gone.Enabled = false
			if problem, err := a.tryLines(ctx, gone, &was, new(int)); err != nil {
				return err
			} else if problem != nil && problem.Code == "bird" {
				return problem.refuse()
			}
		}
		err = a.tx(ctx, func(tx *sql.Tx) error {
			old, err := getTemplate(ctx, tx, id)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM templates WHERE id = ?`, id); err != nil {
				return err
			}
			return audit(ctx, tx, "delete", "template", id, 0, old.title(), old, nil)
		})
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

// saveTemplate tries the template with what is there before it stores it. That
// takes a moment and talks to BIRD, so it happens before the transaction.
func (a *API) saveTemplate(w http.ResponseWriter, r *http.Request, id int64) error {
	var in ownTemplate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	in.ID = id
	ctx := r.Context()
	var old any
	var was *ownTemplate
	action, key := "create", any(nil)
	if id != 0 {
		cur, err := getTemplate(ctx, a.DB, id)
		if err != nil {
			return err
		}
		was = &cur
		// What a template is for stays, or it would be another one. Lines can move.
		if in.Kind, action, key = cur.Kind, "update", id; in.Kind != "lines" {
			in.Target, in.Language = cur.Target, cur.Language
		}
	}
	c := in.check()
	if err := c.err(); err != nil {
		return err
	}
	left := 0
	if problem, err := a.tryTemplate(r, in, was, &left); err != nil {
		return err
	} else if problem != nil {
		return problem.refuse()
	}
	var out ownTemplate
	err := a.tx(ctx, func(tx *sql.Tx) error {
		if id != 0 {
			cur, err := getTemplate(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "template", id, in.Version, cur.Version, cur); err != nil {
				return err
			}
			old = cur
		}
		for _, ref := range []struct {
			id            *int64
			field, exists string
		}{{in.RouterID, "routerId", `SELECT EXISTS (SELECT 1 FROM routers WHERE id = ?)`}, {in.VLANID, "vlanId", `SELECT EXISTS (SELECT 1 FROM vlans WHERE id = ?)`}} {
			var there bool
			if ref.id == nil {
				continue
			}
			if err := tx.QueryRowContext(ctx, ref.exists, *ref.id).Scan(&there); err != nil {
				return err
			}
			if !there {
				c[ref.field] = "missing"
			}
		}
		if err := c.err(); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO templates (id, kind, target, name, language, subject, body, enabled, router_id, router_kind, asn, vlan_id, family, updated_at) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14)
			ON CONFLICT (id) DO UPDATE SET target=?3, name=?4, subject=?6, body=?7, enabled=?8, router_id=?9, router_kind=?10, asn=?11, vlan_id=?12, family=?13, updated_at=?14 RETURNING id`,
			key, in.Kind, in.Target, in.Name, in.Language, in.Subject, in.Body, in.Enabled, in.RouterID, in.RouterKind, in.ASN, in.VLANID, in.Family, templateStamp()).Scan(&id)
		if err != nil {
			return taken(taken(err, "templates.target, templates.name", "name"), "templates.target, templates.language", "language")
		}
		if out, err = getTemplate(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "template", id, 0, out.title(), old, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, struct {
		ownTemplate
		Untried int `json:"untried"` // cases or routers that there was no time for
	}{out, left})
}

func templateStamp() string { return platformNow().UTC().Format(time.RFC3339) }

// tryTemplate says what is wrong with a template, if anything is. was is the
// stored one that it replaces.
func (a *API) tryTemplate(r *http.Request, x ownTemplate, was *ownTemplate, left *int) (*templateProblem, error) {
	switch x.Kind {
	case "output":
		at, err := a.tryOutput(r, templateOutputOf(x.Target), x.Body, time.Now().Add(templateTries), left)
		if p := templateProblemOf(err, at); p != nil {
			return p, nil
		}
		return nil, err
	case "mail":
		return a.tryMail(r.Context(), x, left)
	}
	return a.tryLines(r.Context(), x, was, left)
}

// templateList is the page about all of them.
func (a *API) templateList(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	type row struct {
		ownTemplate
		Router    string           `json:"router"`
		VLAN      string           `json:"vlan"`
		Member    string           `json:"member"` // that has the AS number
		UpdatedAt string           `json:"updatedAt"`
		Problem   *templateProblem `json:"problem"` // it does not work, with example values or with what is there
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT `+templateColumns+`, coalesce(r.handle,''), coalesce(v.name,''), coalesce((SELECT display_name FROM members WHERE asn = t.asn),''), t.updated_at
		FROM templates t LEFT JOIN routers r ON r.id = t.router_id LEFT JOIN vlans v ON v.id = t.vlan_id ORDER BY t.target, t.name, t.id`)
	all, err := collect(rs, err, func(rs *sql.Rows, x *row) error {
		return rs.Scan(&x.ID, &x.Kind, &x.Target, &x.Name, &x.Language, &x.Subject, &x.Body, &x.Enabled, &x.RouterID, &x.RouterKind, &x.ASN, &x.VLANID, &x.Family, &x.Version, &x.Router, &x.VLAN, &x.Member, &x.UpdatedAt)
	})
	if err != nil {
		return err
	}
	type output struct {
		Name    string `json:"name"`
		Address string `json:"address"`
		BuiltIn string `json:"builtIn"`
		Own     []row  `json:"own"`
	}
	type mailRow struct {
		Name  string `json:"name"`
		Group string `json:"group"`
		En    *row   `json:"en"`
		Zh    *row   `json:"zh"`
	}
	out := struct {
		Outputs []output  `json:"outputs"`
		Lines   []row     `json:"lines"`
		Mails   []mailRow `json:"mails"`
		Places  []string  `json:"places"` // for lines, in the order of their files
	}{Lines: []row{}, Places: templatePlaceNames()}
	look := time.Now().Add(2 * time.Second) // for all of them together, because people wait for the page
	of := func(kind, target string) []row {
		found := []row{}
		for _, x := range all {
			if x.Kind == kind && x.Target == target {
				// An update of Peerloom can change what a template gets, and a new
				// member can bring what it was never tried with. The machine that asks
				// would be the first to notice.
				if x.Problem = templateBroken(x.ownTemplate); x.Problem == nil && kind == "output" {
					at, err := a.tryOutput(r, templateOutputOf(target), x.Body, look, new(int))
					x.Problem = templateProblemOf(err, at)
				}
				x.Body, x.Subject = "", ""
				found = append(found, x)
			}
		}
		return found
	}
	for _, o := range templateOutputs {
		out.Outputs = append(out.Outputs, output{o.name, "/admin/api/v4" + o.address, o.builtIn, of("output", o.name)})
	}
	for _, p := range templatePlaceNames() {
		out.Lines = append(out.Lines, of("lines", p)...)
	}
	for _, m := range templateMails {
		x := mailRow{Name: m.name, Group: m.group}
		for _, own := range of("mail", m.name) {
			if own.Language == "zh" {
				x.Zh = &own
			} else {
				x.En = &own
			}
		}
		out.Mails = append(out.Mails, x)
	}
	return httpx.JSON(w, 200, out)
}

// templateBroken tries a template with example values only.
func templateBroken(x ownTemplate) *templateProblem {
	var err error
	switch x.Kind {
	case "output":
		_, err = tmpl.Render(x.Body, templateOutputOf(x.Target).sample)
	case "mail":
		data := templateMailOf(x.Target).example(templateSite)
		if _, err = tmpl.Subject(x.Subject, data); err == nil {
			_, err = tmpl.Render(x.Body, data)
		}
	default:
		err = tmpl.Check(x.Body)
	}
	return templateProblemOf(err, "")
}

// templateStart is what an editor opens with when there is no template yet.
func (a *API) templateStart(w http.ResponseWriter, r *http.Request) error {
	x := ownTemplate{Kind: r.URL.Query().Get("kind"), Target: r.URL.Query().Get("target"), Language: r.URL.Query().Get("language"), Enabled: true}
	var ok bool
	if x.Subject, x.Body, ok = templateStandard(x); !ok {
		return httpx.NotFound("Template")
	}
	if x.Kind == "mail" { // there is one at most, and an older link may lead here
		err := a.DB.QueryRowContext(r.Context(), `SELECT id FROM templates WHERE kind = 'mail' AND target = ? AND language = ?`, x.Target, x.Language).Scan(&x.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return httpx.JSON(w, 200, x)
}

// templateStandard is the built-in text, empty for lines, which have none.
func templateStandard(x ownTemplate) (subject, body string, ok bool) {
	switch x.Kind {
	case "output":
		if o := templateOutputOf(x.Target); o != nil {
			return "", o.standard(), true
		}
	case "mail":
		if templateMailOf(x.Target) != nil {
			subject, body = templateMailStandard(x.Target, x.Language)
			return subject, body, true
		}
	case "lines":
		return "", "", x.Target == "" || slices.Contains(templatePlaceNames(), x.Target)
	}
	return "", "", false
}

// Preview --------------------------------------------------------------------

type templatePreviewed struct {
	Cases   []templateCase      `json:"cases"`
	With    string              `json:"with"`    // the case shown, empty for example values
	Subject string              `json:"subject"` // of a mail
	Text    string              `json:"text"`
	Marks   []templateMark      `json:"marks"` // the lines of the exchange in a configuration
	Problem *templateProblem    `json:"problem"`
	Fault   string              `json:"fault"`   // why the router has no configuration, whatever the lines say
	Checked *routerconf.Checked `json:"checked"` // by BIRD, without a fault
	// Unchecked warns of lines that let routes in before the checks.
	Unchecked bool            `json:"unchecked"`
	Fields    []tmpl.Field    `json:"fields"`
	Funcs     []tmpl.Function `json:"functions"`
	Diff      *routerops.Diff `json:"diff"` // between the built-in template and this one
}

// templateMark is a part of the text, by its first and last line counted from 1.
type templateMark struct {
	From int  `json:"from"`
	To   int  `json:"to"`
	Mine bool `json:"mine"` // the lines that are being edited
}

// templatePreview shows what a template would write, with real data where there
// are any. Nothing is stored. What is wrong with the template is part of the
// answer, because it is what the page is for.
func (a *API) templatePreview(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		ownTemplate
		With string `json:"with"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	x := in.ownTemplate
	c := x.check()
	for _, later := range []string{"name", "subject", "body"} { // still being written
		if c[later] == "required" || later == "name" {
			delete(c, later)
		}
	}
	if err := c.err(); err != nil {
		return err
	}
	out := templatePreviewed{Cases: []templateCase{}, With: in.With, Marks: []templateMark{}, Funcs: tmpl.Functions}
	var err error
	switch x.Kind {
	case "output":
		err = a.previewOutput(r, templateOutputOf(x.Target), x.Body, &out)
	case "mail":
		err = a.previewMail(r.Context(), x, &out)
	default:
		err = a.previewLines(r.Context(), x, &out)
	}
	if err != nil {
		return err
	}
	if subject, body, _ := templateStandard(x); body != "" {
		if subject != "" {
			subject, x.Subject = subject+"\n\n", x.Subject+"\n\n"
		}
		d := routerops.Compare(subject+body, x.Subject+x.Body)
		out.Diff = &d
	}
	return httpx.JSON(w, 200, out)
}

// pick keeps the case that a page asked for while it exists, or takes the first.
func (p *templatePreviewed) pick() string {
	if !slices.ContainsFunc(p.Cases, func(c templateCase) bool { return c.With == p.With }) {
		p.With = ""
		if len(p.Cases) > 0 {
			p.With = p.Cases[0].With
		}
	}
	return p.With
}

func (a *API) previewOutput(r *http.Request, o *templateOutput, body string, out *templatePreviewed) (err error) {
	if out.Cases, err = o.cases(a, r.Context()); err != nil {
		return err
	}
	data := o.sample
	if with := out.pick(); with != "" {
		to, err := templateRequest(r, with)
		if err != nil {
			return err
		}
		data, err = o.data(a, to)
		if nothing := (*httpx.Error)(nil); errors.As(err, &nothing) { // to answer with, at this address
			data, out.With = o.sample, ""
		} else if err != nil {
			return err
		}
	}
	out.Fields = tmpl.Fields(data)
	out.Text, err = tmpl.Render(body, data)
	if out.Problem = templateProblemOf(err, ""); out.Problem == nil && err == nil {
		// It may still fail with others, which would keep it from being saved.
		var at string
		at, err = a.tryOutput(r, o, body, time.Now().Add(templateTries), new(int))
		out.Problem = templateProblemOf(err, at)
	}
	if out.Problem != nil {
		return nil
	}
	return err
}
