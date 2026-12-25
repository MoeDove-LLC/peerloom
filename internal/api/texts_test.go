package api

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"peerloom/internal/irr"
)

// source is the code of some packages, read as text, to find the codes that it
// can hand to the interface.
type source struct {
	t     *testing.T
	files []*ast.File
}

func readSource(t *testing.T, dirs ...string) *source {
	s := &source{t: t}
	for _, dir := range dirs {
		names, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(names) == 0 {
			t.Fatalf("%s: %d files, %v", dir, len(names), err)
		}
		for _, name := range names {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(gotoken.NewFileSet(), name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			s.files = append(s.files, f)
		}
	}
	return s
}

// calls runs do for every call of a function with this name.
func (s *source) calls(name string, do func(in *ast.FuncDecl, args []ast.Expr)) {
	for _, f := range s.files {
		for _, d := range f.Decls {
			in, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(in, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					switch f := c.Fun.(type) {
					case *ast.Ident:
						if f.Name == name {
							do(in, c.Args)
						}
					case *ast.SelectorExpr:
						if x, ok := f.X.(*ast.Ident); f.Sel.Name == name || ok && x.Name+"."+f.Sel.Name == name {
							do(in, c.Args)
						}
					}
				}
				return true
			})
		}
	}
}

func literal(e ast.Expr) (string, bool) {
	l, ok := e.(*ast.BasicLit)
	if !ok || l.Kind != gotoken.STRING {
		return "", false
	}
	v, err := strconv.Unquote(l.Value)
	return v, err == nil
}

// values lists what a text can be at this place: a literal, what a variable is
// set to anywhere in the function, or what callers pass for a parameter.
func (s *source) values(in *ast.FuncDecl, e ast.Expr) []string {
	if v, ok := literal(e); ok {
		return []string{v}
	}
	name := ""
	switch e := e.(type) {
	case *ast.Ident:
		name = e.Name
	case *ast.SelectorExpr:
		if e.Sel.Name == "entity" { // of the records in network_routes.go
			var all []string
			for _, f := range s.files {
				ast.Inspect(f, func(n ast.Node) bool {
					if kv, ok := n.(*ast.KeyValueExpr); ok {
						if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "entity" {
							if v, ok := literal(kv.Value); ok {
								all = append(all, v)
							}
						}
					}
					return true
				})
			}
			return all
		}
		if e.Sel.Name == "Action" { // the steps of a cross-connect
			var all []string
			for step := range patchStepFields {
				all = append(all, step)
			}
			return all
		}
	case *ast.BinaryExpr:
		if v, _ := literal(e.X); v == "bulk_" { // changes to many ports of a panel
			return []string{"bulk_state", "bulk_pair", "bulk_split"}
		}
	}
	at := 0
	for _, p := range in.Type.Params.List {
		for _, n := range p.Names {
			if n.Name == name {
				var all []string
				s.calls(in.Name.Name, func(from *ast.FuncDecl, args []ast.Expr) { all = append(all, s.values(from, args[at])...) })
				return all
			}
			at++
		}
	}
	var all []string
	ast.Inspect(in, func(n ast.Node) bool {
		if a, ok := n.(*ast.AssignStmt); ok && len(a.Lhs) == len(a.Rhs) {
			for i, l := range a.Lhs {
				if x, ok := l.(*ast.Ident); ok && x.Name == name && name != "" {
					if v, ok := literal(a.Rhs[i]); ok {
						all = append(all, v)
					}
				}
			}
		}
		return true
	})
	if len(all) == 0 {
		s.t.Errorf("%s: teach this test which codes %T %s can be", in.Name.Name, e, name)
	}
	return all
}

// texts are those of an area in one language, by their full keys.
func texts(t *testing.T, area, language string) map[string]string {
	all, err := areaTexts(area, language)
	if err != nil {
		t.Fatal(area, language, err)
	}
	return all
}

func areaTexts(area, language string) (map[string]string, error) {
	raw, err := os.ReadFile("../../web/src/locales/parts/" + area + "." + language + ".json")
	var tree map[string]any
	if err == nil {
		err = json.Unmarshal(raw, &tree)
	}
	if err != nil {
		return nil, err
	}
	all := map[string]string{}
	var walk func(string, map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			if group, ok := v.(map[string]any); ok {
				walk(prefix+k+".", group)
			} else {
				all[prefix+k] = fmt.Sprint(v)
			}
		}
	}
	walk("", tree)
	return all, nil
}

func wantTexts(t *testing.T, prefix string, codes []string) {
	t.Helper()
	slices.Sort(codes)
	codes = slices.Compact(codes)
	for _, language := range []string{"en", "zh"} {
		all := texts(t, "platform", language)
		for _, c := range codes {
			if all[prefix+c] == "" && all[prefix+c+"_other"] == "" {
				t.Errorf("%s: no text %s", language, prefix+c)
			}
		}
	}
}

// The activity log stores codes. Every one that this program can write, and
// every one that the import brings along, has a name in both languages.
func TestAuditCodesHaveTexts(t *testing.T) {
	s := readSource(t, ".", "../../cmd/peerloom")
	actions, entities := []string{"import", "remap", "two_step_rule_lifted_from_shell", "created_from_shell"}, []string{"database", "switch", "settings", "unknown"}
	s.calls("audit", func(in *ast.FuncDecl, args []ast.Expr) {
		actions = append(actions, s.values(in, args[2])...)
		entities = append(entities, s.values(in, args[3])...)
	})
	s.calls("changeUser", func(in *ast.FuncDecl, args []ast.Expr) { actions = append(actions, s.values(in, args[2])...) })
	if len(actions) < 80 || len(entities) < 80 {
		t.Fatalf("found only %d actions and %d record types", len(actions), len(entities))
	}
	// The record types of the earlier platform, by the names of package legacy.
	for _, f := range readSource(t, "../legacy").files {
		ast.Inspect(f, func(n ast.Node) bool {
			v, ok := n.(*ast.ValueSpec)
			if !ok || v.Names[0].Name != "entities" {
				return true
			}
			for _, e := range v.Values[0].(*ast.CompositeLit).Elts {
				name, _ := literal(e.(*ast.KeyValueExpr).Value)
				entities = append(entities, name)
			}
			return false
		})
	}
	// Types that the log of the earlier platform knows and the map there does not.
	entities = append(entities, "app_password", "company_billing_detail", "customer_to_customer_tag", "logo", "p2p_daily_stats", "route_server_filter_prod")
	wantTexts(t, "platform.action.", actions)
	wantTexts(t, "platform.entity.", entities)
}

// A job hands over a code and numbers. The interface says them.
func TestJobResultsHaveTexts(t *testing.T) {
	s := readSource(t, ".", "../jobs")
	codes, parts := map[string][]string{"irr_tool_missing": nil, "irr_timeout": nil}, []string{}
	for name, first := range map[string]int{"jobs.Say": 1, "jobs.Fail": 3, "Say": 1, "Fail": 3} {
		s.calls(name, func(in *ast.FuncDecl, args []ast.Expr) {
			code, ok := literal(args[0])
			if !ok {
				return // passes on what another call names
			}
			codes[code] = nil
			for i := first; i < len(args); i += 2 {
				if n, ok := literal(args[i]); ok {
					codes[code] = append(codes[code], n)
				}
			}
		})
	}
	if len(codes) < 20 {
		t.Fatalf("found only %d results: %v", len(codes), codes)
	}
	for _, language := range []string{"en", "zh"} {
		all := texts(t, "platform", language)
		for code, names := range codes {
			key := "platform.jobs.result." + code
			said := all[key]
			for _, n := range names {
				said += all[key+"."+n+"_other"]
			}
			if said == "" && code != "removed" { // a list, see below
				t.Errorf("%s: no text for the result %s %v", language, code, names)
			}
			for _, n := range names {
				if all[key+"."+n+"_other"] == "" && !strings.Contains(said, "{{"+n+"}}") {
					t.Errorf("%s: the result %s never says %s", language, code, n)
				}
			}
		}
	}
	if _, err := irr.Locate(); err != nil && !strings.HasPrefix(err.Error(), "tool_missing ") {
		t.Errorf("another code: %v", err)
	}
	// What the nightly cleaning removed is a list of its own.
	for _, f := range s.files {
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CompositeLit); ok && len(c.Elts) == 4 {
				name, _ := literal(c.Elts[0])
				if q, _ := literal(c.Elts[1]); strings.HasPrefix(q, "DELETE FROM") {
					parts = append(parts, name)
				}
			}
			return true
		})
	}
	if len(parts) != 11 {
		t.Fatalf("found %v", parts)
	}
	wantTexts(t, "platform.jobs.result.removed.", append(parts, "stored_files"))
	for _, j := range (&API{}).Jobs() {
		wantTexts(t, "platform.job.", []string{j.Name})
		wantTexts(t, "platform.jobAbout.", []string{j.Name})
	}
}

// The home page names every kind of entry, and leads from every step of a new
// exchange to the page where it is done.
func TestHomeCodesHaveTexts(t *testing.T) {
	kinds, steps := []string{"job_failed"}, []string{"exchange", "mail"}
	for _, s := range queueSources(queueLimits{}, time.Now(), 1) {
		kinds = append(kinds, s.kind)
	}
	for _, n := range setupNeeds {
		steps = append(steps, n.step)
	}
	wantTexts(t, "platform.queue.kind.", kinds)
	wantTexts(t, "platform.queue.hint.", kinds)
	wantTexts(t, "platform.setup.step.", steps)
	wantTexts(t, "platform.setup.hint.", steps)
	pages, err := os.ReadFile("../../web/src/pages/platform/setup.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if !strings.Contains(string(pages), "\n  "+s+": '/") {
			t.Errorf("setup.ts has no page for the step %s", s)
		}
	}
	var tasks []string
	s := readSource(t, ".")
	for _, f := range s.files {
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CompositeLit); ok {
				if id, ok := c.Type.(*ast.Ident); ok && id.Name == "task" && len(c.Elts) > 0 {
					kind, _ := literal(c.Elts[0].(*ast.KeyValueExpr).Value)
					tasks = append(tasks, kind)
				}
			}
			return true
		})
	}
	if tasks = append(tasks, "port_waiting"); len(tasks) < 7 {
		t.Fatalf("found only %v", tasks)
	}
	wantTexts(t, "platform.member.task.", tasks)
	wantTexts(t, "platform.member.taskHint.", tasks)
}
