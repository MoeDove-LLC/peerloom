package web

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestLinksLeadToPages compares the addresses in links.ts, actions.ts and
// setup.ts with the pages that the areas register. A misspelt one does not fail in the browser: the record
// shows as plain text and nobody notices.
func TestLinksLeadToPages(t *testing.T) {
	pages := routes(t)
	for file, least := range map[string]int{"src/pages/platform/links.ts": 20, "src/app/actions.ts": 15, "src/pages/platform/setup.ts": 10} {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		all := regexp.MustCompile(`'(/[^']*)'`).FindAllStringSubmatch(string(text), -1)
		if len(all) < least {
			t.Fatalf("%s: found only %d addresses", file, len(all))
		}
		for _, m := range all {
			address, form, _ := strings.Cut(m[1], "#")
			path, query, _ := strings.Cut(address, "?")
			def, ok := pages[path]
			if !ok {
				t.Errorf("%s: no page has the address %s", file, path)
				continue
			}
			for _, pair := range strings.Split(query, "&") {
				key, _, _ := strings.Cut(pair, "=")
				if key != "" && !regexp.MustCompile(`\b`+key+`\b`).MatchString(def) && !(key == "q" && strings.Contains(def, "search: list")) {
					t.Errorf("%s: the page %s ignores %q", file, path, key)
				}
			}
			if form == "new" && !opensForm(t, path, def) {
				t.Logf("%s: the page %s does not call useNew, so the command palette only opens the list", file, path)
			}
		}
	}
}

// Every page has a title of its own in the browser: from the menu, from the
// route table, or the name of the record that ends its address.
func TestPagesHaveTitles(t *testing.T) {
	texts := map[string]bool{}
	files, _ := filepath.Glob("src/locales/parts/*.en.json")
	for _, f := range append(files, "src/locales/en.json") {
		raw, err := os.ReadFile(f)
		var all map[string]any
		if err != nil || json.Unmarshal(raw, &all) != nil {
			t.Fatal(f, err)
		}
		keys("", all, texts)
	}
	name := regexp.MustCompile(`(?:label|title): '([^']+)'`)
	for path, def := range routes(t) {
		m := name.FindStringSubmatch(def)
		if m == nil && !regexp.MustCompile(`/\$\w+$`).MatchString(path) {
			t.Errorf("%s has neither nav nor title", path)
		}
		if m != nil && !texts[m[1]] {
			t.Errorf("%s: there is no text %s", path, m[1])
		}
	}
}

// routes gives the definition of every page by its address.
func routes(t *testing.T) map[string]string {
	t.Helper()
	pages := map[string]string{}
	page := regexp.MustCompile(`\{ path: '([^']+)'.*`)
	err := filepath.WalkDir("src/pages", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "routes.ts" {
			return err
		}
		text, err := os.ReadFile(path)
		for _, m := range page.FindAllStringSubmatch(string(text), -1) {
			pages[m[1]] = m[0] + "\n" + filepath.Dir(path)
		}
		return err
	})
	if err != nil || len(pages) < 50 {
		t.Fatalf("found %d pages: %v", len(pages), err)
	}
	return pages
}

// opensForm tells whether the area of a page listens for "#new" and has the page.
func opensForm(t *testing.T, path, def string) bool {
	t.Helper()
	_, dir, _ := strings.Cut(def, "\n")
	component := regexp.MustCompile(`lazy\(\w+, '(\w+)'\)`).FindStringSubmatch(def)
	found := false
	for _, pattern := range []string{dir + "/*.tsx", "src/pages/*.tsx"} {
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			text, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			_, body, ok := strings.Cut(string(text), "export function "+component[1]+"(")
			if ok {
				body, _, _ = strings.Cut(body, "\n}\n")
				// RecordPage of the network area opens the form for all its lists.
				found = found || strings.Contains(body, "useNew(") || strings.Contains(body, "<RecordPage") && recordPageOpens(t)
			}
		}
	}
	return found
}

func recordPageOpens(t *testing.T) bool {
	text, err := os.ReadFile("src/pages/network/kit.tsx")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(string(text), "useNew(")
}

func keys(prefix string, texts map[string]any, out map[string]bool) {
	for k, v := range texts {
		if group, ok := v.(map[string]any); ok {
			keys(prefix+k+".", group, out)
		} else {
			out[prefix+k] = true
		}
	}
}
