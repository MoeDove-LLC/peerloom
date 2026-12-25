package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"peerloom/internal/routerconf"
	"peerloom/internal/routerops"
	tmpl "peerloom/internal/texts"
)

// templatePlace is a place for lines of the exchange in a configuration that is
// not for a router. BIRD has its places in package routerconf.
type templatePlace struct {
	name string             // has words in templates.place of the interface
	keys func(string) error // refuses lines that hold a secret, see routerconf.Keys
	// text is the whole file, with these lines among the stored ones.
	text   func(*API, context.Context, *routerconf.Lines) (string, error)
	sample any
}

var templatePlaces = []templatePlace{{"mrtg-head", mrtgKeys, (*API).mrtgTried, templateMRTG}, {"mrtg-foot", mrtgKeys, (*API).mrtgTried, templateMRTG}}

var templateMRTG = mrtgLineData{Org: "Test IX Ltd", WorkDir: "/var/lib/mrtg", Targets: []mrtgLineTarget{{Label: "aggregate-00002", Directory: "members/2/00002", Title: "Example Net -- IXP Total Aggregate --", Ports: []mrtgLinePort{{Switch: "sw1", Name: "Ethernet1", Speed: 10000}}}}}

func templatePlaceOf(name string) *templatePlace {
	for i := range templatePlaces {
		if templatePlaces[i].name == name {
			return &templatePlaces[i]
		}
	}
	return nil
}

func templatePlaceNames() (out []string) {
	for _, p := range routerconf.Places {
		out = append(out, string(p))
	}
	for _, p := range templatePlaces {
		out = append(out, p.name)
	}
	return out
}

// templateLines are the lines of the exchange for one of templatePlaces, marked
// like those in the configuration of a router. try stands in for stored ones with
// the same number, or comes after them.
func (a *API) templateLines(ctx context.Context, place string, data any, try *routerconf.Lines) (string, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT id, name, body FROM templates WHERE kind = 'lines' AND target = ? AND enabled = 1 ORDER BY id`, place)
	all, err := collect(rs, err, func(rs *sql.Rows, l *routerconf.Lines) error { return rs.Scan(&l.ID, &l.Name, &l.Body) })
	if err != nil {
		return "", err
	}
	if try != nil && string(try.Place) == place {
		if i := slices.IndexFunc(all, func(l routerconf.Lines) bool { return l.ID == try.ID }); i >= 0 {
			all[i] = *try
		} else {
			all = append(all, *try)
		}
	}
	var out strings.Builder
	for _, l := range all {
		text, err := tmpl.Render(l.Body, data)
		if err != nil {
			return "", &routerconf.LinesError{Lines: l, Err: err}
		}
		if text = strings.TrimSpace(text); text != "" {
			fmt.Fprintf(&out, "%s%s\n%s\n%s\n", routerconf.OwnBegin, postLine(l.Name), text, routerconf.OwnEnd)
		}
	}
	return out.String(), nil
}

// templateRouterOf is a router whose configuration has the place of some lines.
type templateRouterOf struct {
	id     int64
	handle string
	bird   routerconf.Version
}

func (a *API) templateRouters(ctx context.Context, x ownTemplate) ([]templateRouterOf, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT id, handle, kind, iif(software = 'bird3', 3, 2) FROM routers WHERE software IN ('bird2','bird3') AND kind <> 'other' AND (?1 IS NULL OR id = ?1) AND ?2 IN ('', kind)
		AND (?3 IS NULL OR vlan_id = ?3) AND (?4 IS NULL OR family = ?4) ORDER BY handle`, x.RouterID, x.RouterKind, x.VLANID, x.Family)
	type row struct {
		templateRouterOf
		kind string
	}
	all, err := collect(rs, err, func(rs *sql.Rows, r *row) error { return rs.Scan(&r.id, &r.handle, &r.kind, &r.bird.Major) })
	out := []templateRouterOf{}
	for _, r := range all {
		if routerconf.Place(x.Target).In(routerconf.Kind(r.kind)) {
			out = append(out, r.templateRouterOf)
		}
	}
	return out, err
}

// tryLines generates the configuration of every router that the lines are for,
// and of those that had them until now, and asks BIRD about it. was are the
// stored lines, nil for new ones. What is wrong already does not count. left
// counts the routers that it had no time for.
func (a *API) tryLines(ctx context.Context, x ownTemplate, was *ownTemplate, left *int) (*templateProblem, error) {
	lines, p, keys := x.lines(), templatePlaceOf(x.Target), routerconf.Keys
	if p != nil {
		keys = p.keys
	}
	err := tmpl.Check(x.Body)
	if err == nil {
		err = keys(x.Body) // also when they are not in use: they are stored
	}
	// What an update has broken can still be switched off as it is.
	if err != nil && (x.Enabled || was == nil || was.Body != x.Body) {
		return templateProblemOf(err, ""), nil
	}
	if p != nil {
		if !x.Enabled {
			return nil, nil // so that somebody can go on later
		}
		_, err := p.text(a, ctx, &lines)
		return templateBlame(err, lines, ""), nil
	}
	type try struct {
		router templateRouterOf
		lines  routerconf.Lines
	}
	var tries []try
	has := map[int64]bool{}
	if x.Enabled {
		routers, err := a.templateRouters(ctx, x)
		if err != nil {
			return nil, err
		}
		if len(routers) == 0 {
			if _, err := tmpl.Render(x.Body, routerconf.ExampleData(lines.Place)); err != nil {
				return templateProblemOf(err, ""), nil
			}
		}
		for _, r := range routers {
			has[r.id] = true
			tries = append(tries, try{r, lines})
		}
	}
	if was != nil && was.Enabled {
		routers, err := a.templateRouters(ctx, *was)
		if err != nil {
			return nil, err
		}
		gone := was.lines()
		gone.Body = ""
		for _, r := range routers {
			if !has[r.id] {
				tries = append(tries, try{r, gone})
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, templateTries)
	defer cancel()
	found, late := make([]*templateProblem, len(tries)), make([]bool, len(tries))
	turn := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, t := range tries {
		wg.Go(func() {
			turn <- struct{}{}
			defer func() { <-turn }()
			found[i] = a.tryRouter(ctx, t.router, t.lines)
			late[i] = ctx.Err() != nil
		})
	}
	wg.Wait()
	for _, p := range found {
		if p != nil {
			return p, nil
		}
	}
	for _, x := range late {
		if x {
			*left++
		}
	}
	return nil, nil
}

func templateBlame(err error, lines routerconf.Lines, at string) *templateProblem {
	var mine *routerconf.LinesError
	if errors.As(err, &mine) && mine.Lines.ID == lines.ID {
		return templateProblemOf(err, at)
	}
	return nil
}

func (a *API) tryRouter(ctx context.Context, r templateRouterOf, lines routerconf.Lines) *templateProblem {
	conf, _, err := routerconf.Try(ctx, a.DB, a.Box, r.handle, time.Now(), lines)
	if err != nil {
		return templateBlame(err, lines, r.handle)
	}
	checked, err := routerconf.Check(ctx, r.bird, routerops.Mask(conf))
	if err != nil {
		slog.WarnContext(ctx, "own lines were not checked by BIRD", "router", r.handle, "err", err)
		return nil
	}
	works := func(conf string, err error) bool {
		if err != nil {
			return false
		}
		c, err := routerconf.Check(ctx, r.bird, routerops.Mask(conf))
		return err == nil && c.Error == ""
	}
	without := func() (string, error) {
		none := lines
		none.Body = ""
		conf, _, err := routerconf.Try(ctx, a.DB, a.Box, r.handle, time.Now(), none)
		return conf, err
	}
	// Other lines can need these, so what is stored now counts as well.
	if checked.Error == "" || !works(routerconf.Load(ctx, a.DB, a.Box, r.handle, time.Now())) && !works(without()) {
		return nil
	}
	return templateBIRD(conf, checked, r.handle, lines.Name)
}

// templateBIRD puts the answer of BIRD next to the line it is about. name are the
// lines being saved; those of others are named, because a page shows only one.
func templateBIRD(conf string, c routerconf.Checked, at, name string) *templateProblem {
	p := &templateProblem{Error: tmpl.Error{Code: "bird", Detail: c.Error}, At: at}
	all := strings.Split(conf, "\n")
	if c.Line < 1 || c.Line > len(all) {
		return p
	}
	p.Text = routerops.Mask(all[c.Line-1])
	for i := c.Line - 1; i >= 0 && all[i] != routerconf.OwnEnd; i-- {
		if title, ok := strings.CutPrefix(all[i], routerconf.OwnBegin); ok {
			if p.Line = c.Line - 1 - i; title != postLine(name) {
				p.Name = title
			}
			break
		}
	}
	return p
}

// previewLines shows the whole configuration of one router with the lines in it.
func (a *API) previewLines(ctx context.Context, x ownTemplate, out *templatePreviewed) error {
	lines := x.lines()
	if p := templatePlaceOf(x.Target); p != nil {
		text, err := p.text(a, ctx, &lines)
		out.Text, out.Fields, out.Problem = text, tmpl.Fields(p.sample), templateBlame(err, lines, "")
		if err != nil && out.Problem == nil {
			out.Fault = err.Error()
		}
		out.mark(x.Name)
		return nil
	}
	out.Fields, out.Unchecked = tmpl.Fields(routerconf.ExampleData(lines.Place)), lines.Unchecked()
	routers, err := a.templateRouters(ctx, x)
	if err != nil {
		return err
	}
	for _, r := range routers {
		out.Cases = append(out.Cases, templateCase{strconv.FormatInt(r.id, 10), r.handle})
	}
	with := out.pick()
	i := slices.IndexFunc(routers, func(r templateRouterOf) bool { return strconv.FormatInt(r.id, 10) == with })
	if i < 0 {
		_, err := tmpl.Render(x.Body, routerconf.ExampleData(lines.Place))
		out.Problem = templateProblemOf(err, "")
		return nil
	}
	conf, data, err := routerconf.Try(ctx, a.DB, a.Box, routers[i].handle, time.Now(), lines)
	if data != nil {
		out.Fields = tmpl.Fields(data)
	}
	if err != nil {
		if out.Problem = templateBlame(err, lines, routers[i].handle); out.Problem == nil {
			out.Fault = err.Error()
		}
		return nil
	}
	out.Text = routerops.Mask(conf)
	out.mark(x.Name)
	checked, err := routerconf.Check(ctx, routers[i].bird, out.Text)
	if err != nil {
		slog.WarnContext(ctx, "a configuration was not checked by BIRD", "router", routers[i].handle, "err", err)
	} else if out.Checked = &checked; checked.Error != "" {
		out.Problem = templateBIRD(out.Text, checked, routers[i].handle, x.Name)
	}
	return nil
}

// mark finds the lines of the exchange. Two can have the same name; then both
// count as those that are being edited, which only colours them.
func (p *templatePreviewed) mark(name string) {
	from, mine := 0, false
	n := 0
	for l := range strings.Lines(p.Text) {
		n++
		l = strings.TrimSuffix(l, "\n")
		if title, ok := strings.CutPrefix(l, routerconf.OwnBegin); ok {
			from, mine = n, title == postLine(name)
		} else if l == routerconf.OwnEnd && from > 0 {
			p.Marks = append(p.Marks, templateMark{from, n, mine})
			from = 0
		}
	}
}

// templateOwnLines are the lines of the exchange that a router's configuration
// has, for its page.
type templateOwnLines struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Target    string `json:"target"`
	Unchecked bool   `json:"unchecked"` // they can let routes in that no check has seen
}

func (a *API) templatesOfRouter(ctx context.Context, x routingRouter) ([]templateOwnLines, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT id, name, target, body FROM templates WHERE kind = 'lines' AND target LIKE 'bird-%' AND enabled = 1 AND (router_id IS NULL OR router_id = ?) AND router_kind IN ('', ?)
		AND (vlan_id IS NULL OR vlan_id = ?) AND (family IS NULL OR family = ?) ORDER BY id`, x.ID, x.Kind, x.VLANID, x.Family)
	all, err := collect(rs, err, func(rs *sql.Rows, l *templateOwnLines) error {
		var body string
		err := rs.Scan(&l.ID, &l.Name, &l.Target, &body)
		l.Unchecked = x.Kind == "server" && routerconf.Lines{Place: routerconf.Place(l.Target), Body: body}.Unchecked()
		return err
	})
	return slices.DeleteFunc(all, func(l templateOwnLines) bool {
		return !routerconf.Place(l.Target).In(routerconf.Kind(x.Kind)) || x.Software != "bird2" && x.Software != "bird3"
	}), err
}
