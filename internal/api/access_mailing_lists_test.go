package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (h *accessHarness) newList(in object) (l MailingList) {
	h.t.Helper()
	h.want(200, "", "op", "POST", "/mailing-lists", in, &l)
	return l
}

func (h *accessHarness) answer(user string, wanted object) (all []OwnMailingList) {
	h.t.Helper()
	var out struct{ Items []OwnMailingList }
	h.want(200, "", user, "PUT", "/account/mailing-lists", object{"wanted": wanted}, &out)
	return out.Items
}

func (h *accessHarness) lines(path string) string {
	h.t.Helper()
	w := h.script("GET", "/mailing-list/"+path, "")
	if w.Code != 200 {
		h.t.Errorf("%s: %d %s", path, w.Code, w.Body)
	}
	return w.Body.String()
}

func TestMailingLists(t *testing.T) {
	h := newAccess(t)
	for _, route := range []string{"GET /mailing-lists", "POST /mailing-lists", "PUT /mailing-lists/1", "DELETE /mailing-lists/1", "GET /mailing-lists/1", "GET /mailing-lists/1/people", "GET /mailing-lists/script"} {
		method, path, _ := strings.Cut(route, " ")
		h.want(403, "forbidden", "mgr", method, path, nil, nil)
	}
	// Without any list the function does not exist, for people and for scripts.
	var own struct{ Items []OwnMailingList }
	if h.want(200, "", "view", "GET", "/account/mailing-lists", nil, &own); len(own.Items) != 0 {
		t.Errorf("%+v", own)
	}
	for _, path := range []string{"subscribers/news", "unsubscribed/news", "subscribers/json/news"} {
		if w := h.script("GET", "/mailing-list/"+path, ""); w.Code != 503 {
			t.Errorf("%s without a list: %d %s", path, w.Code, w.Body)
		}
	}
	h.want(422, "invalid name=required handle=handle address=email archive=url", "op", "POST", "/mailing-lists", object{"handle": "-rf /", "address": "news", "archive": "javascript:alert(1)"}, nil)
	news := h.newList(object{"handle": "News", "name": "News", "description": "What happens at the exchange", "address": "news@Lists.example.net", "archive": "https://lists.example.net/news"})
	tech := h.newList(object{"handle": "tech", "name": "Technical", "associates": true})
	if news.Handle != "news" || news.Address != "news@lists.example.net" || news.Version != 1 {
		t.Errorf("%+v", news)
	}
	h.want(422, "invalid handle=taken", "op", "POST", "/mailing-lists", object{"handle": "TECH", "name": "Again"}, nil)
	h.want(422, "invalid address=taken", "op", "POST", "/mailing-lists", object{"handle": "news-2", "name": "Again", "address": "NEWS@lists.example.net"}, nil)
	if w := h.script("GET", "/mailing-list/subscribers/other", ""); w.Code != 404 {
		t.Errorf("an unknown list: %d", w.Code)
	}

	// Lists that are closed to associates are not offered to their people.
	h.exec(`UPDATE members SET kind = 'associate' WHERE id = 2`)
	if h.want(200, "", "view", "GET", "/account/mailing-lists", nil, &own); len(own.Items) != 1 || own.Items[0].Name != "Technical" || own.Items[0].Wanted != nil {
		t.Errorf("an associate reads %+v", own.Items)
	}
	h.want(422, "invalid wanted=missing", "view", "PUT", "/account/mailing-lists", object{"wanted": object{"1": true}}, nil)
	if got := h.answer("view", object{"2": true}); len(got) != 1 || !*got[0].Wanted {
		t.Errorf("%+v", got)
	}
	// Closed later, it stays in view for whoever has to be able to leave.
	h.want(200, "", "op", "PUT", "/mailing-lists/2", object{"handle": "tech", "name": "Technical", "version": tech.Version}, nil)
	if got := h.answer("view", object{"2": false}); len(got) != 0 {
		t.Errorf("after leaving a closed list: %+v", got)
	}
	h.want(409, "conflict", "op", "PUT", "/mailing-lists/2", object{"handle": "tech", "name": "Other", "version": tech.Version}, nil)
	h.exec(`UPDATE members SET kind = 'full' WHERE id = 2`)

	// A list that was not on the page keeps its answer.
	h.answer("mgr", object{"1": true})
	h.answer("mgr", object{"2": false})
	h.answer("op", object{"1": true, "2": true})
	if got := h.lines("subscribers/news"); got != "m@example.net\nop@example.net\n" {
		t.Errorf("subscribers: %q", got)
	}
	if got := h.lines("unsubscribed/tech"); got != "m@example.net\nv@example.net\n" {
		t.Errorf("unsubscribed: %q", got)
	}
	if got := h.lines("unsubscribed/NEWS"); got != "\n" {
		t.Errorf("nobody: %q", got)
	}
	w := h.script("GET", "/mailing-list/subscribers/json/news", "")
	if got := strings.TrimSpace(w.Body.String()); got != `["m@example.net","op@example.net"]` || w.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Errorf("as JSON: %s %s", w.Header().Get("Content-Type"), got)
	}
	if got := strings.TrimSpace(h.lines("unsubscribed/json/news")); got != "[]" {
		t.Errorf("nobody as JSON: %s", got)
	}
	if got := h.scalar(`SELECT group_concat(changes, ' ') FROM (SELECT changes FROM audit_log WHERE entity = 'user' AND entity_id = 1 ORDER BY id)`); got != `{"mailingLists":["","News, Technical"]}` {
		t.Errorf("the log says %s", got)
	}

	// Operators see who said what, and who never did.
	var people struct {
		Page[MailingListPerson]
		Counts map[string]int
	}
	h.want(200, "", "op", "GET", "/mailing-lists/1/people?sort=email", nil, &people)
	var got []string
	for _, p := range people.Items {
		got = append(got, p.Username+" "+p.Answer)
	}
	if strings.Join(got, ", ") != "mgr yes, op yes, two unknown, view unknown" || people.Counts["unknown"] != 2 || people.Items[0].ChangedAt == nil || people.Items[2].ChangedAt != nil || people.Items[0].Members != "Example" {
		t.Errorf("%v %+v", got, people.Counts)
	}
	h.exec(`UPDATE users SET disabled = 1 WHERE id = 2`)
	if h.want(200, "", "op", "GET", "/mailing-lists/1/people?answer=gone", nil, &people); people.Total != 1 || people.Items[0].Username != "mgr" || people.Counts["yes"] != 1 {
		t.Errorf("a blocked subscriber: %+v", people)
	}
	var list Page[MailingList]
	if h.want(200, "", "op", "GET", "/mailing-lists?q=happens&sort=-subscribers", nil, &list); list.Total != 1 || list.Items[0].Subscribers != 1 {
		t.Errorf("%+v", list)
	}
	h.want(204, "", "op", "DELETE", "/mailing-lists/1", nil, nil)
	if n := h.count(`SELECT count(*) FROM mailing_list_answers WHERE list_id = 1`); n != 0 {
		t.Errorf("%d answers without a list", n)
	}
}

// Mail goes to people who may sign in and whose member has not left. The others
// have to leave the list, or they would go on reading it.
func TestWhoGetsMail(t *testing.T) {
	h := newAccess(t)
	h.newList(object{"handle": "news", "name": "News"})
	h.exec(`INSERT INTO mailing_list_answers (list_id,user_id,wanted,changed_at) VALUES (1,1,1,'x'),(1,2,1,'x'),(1,3,1,'x')`)
	expect := func(when, yes, no string) {
		t.Helper()
		if a, b := strings.Fields(h.lines("subscribers/news")), strings.Fields(h.lines("unsubscribed/news")); strings.Join(a, " ") != yes || strings.Join(b, " ") != no {
			t.Errorf("%s: %v and %v, want %q and %q", when, a, b, yes, no)
		}
	}
	expect("at first", "m@example.net op@example.net v@example.net", "")
	h.exec(`UPDATE users SET disabled = 1 WHERE id = 3`)
	expect("one is blocked", "m@example.net op@example.net", "v@example.net")
	h.exec(`UPDATE members SET left_on = '2020-01-01' WHERE id = 2`)
	expect("the member has left", "op@example.net", "m@example.net v@example.net")
	h.exec(`UPDATE members SET left_on = NULL WHERE id = 2; UPDATE users SET disabled = 0 WHERE id = 3`)
	// Two accounts, one mailbox: it stays while one of them wants the list.
	h.exec(`UPDATE users SET email = 'M@example.net' WHERE id = 3; UPDATE mailing_list_answers SET wanted = 0 WHERE user_id = 3`)
	expect("one address twice", "m@example.net op@example.net", "v@example.net")
	// Nor does it leave with a blocked account while its other owner was never asked.
	h.exec(`UPDATE users SET disabled = 1 WHERE id = 3; UPDATE mailing_list_answers SET wanted = 1 WHERE user_id = 3; DELETE FROM mailing_list_answers WHERE user_id = 2`)
	expect("one of two owners is blocked", "op@example.net", "v@example.net")
	// A blocked account that never answered must not be on the list either.
	h.exec(`UPDATE users SET disabled = 1 WHERE id = 2`)
	expect("both are blocked", "op@example.net", "m@example.net v@example.net")
	h.exec(`UPDATE users SET disabled = 0; UPDATE mailing_list_answers SET wanted = 0 WHERE user_id = 3; INSERT INTO mailing_list_answers VALUES (1,2,1,'x')`)
	h.exec(`UPDATE users SET email = 'v@example.net' WHERE id = 3; DELETE FROM mailing_list_leavers; UPDATE users SET email = 'new@example.net' WHERE id = 1; DELETE FROM users WHERE id = 2`)
	expect("a new address, and an account that was deleted", "new@example.net", "m@example.net op@example.net v@example.net")
	// They stay on the way out until the real list does not have them any more.
	h.script("POST", "/mailing-list/init/news", url.Values{"addresses": {"new@example.net\nm@example.net\n"}}.Encode())
	expect("one of them is off", "new@example.net", "m@example.net v@example.net")
}

// The older system took everybody who was on the real list for a subscriber,
// also those who had just left on their account page.
func TestLearnSubscribers(t *testing.T) {
	h := newAccess(t)
	h.newList(object{"handle": "news", "name": "News"})
	h.answer("view", object{"1": false})
	h.answer("op", object{"1": true})
	h.exec(`INSERT INTO users (id,username,email) VALUES (9,'away','away@example.net')`) // of no member
	match := func(path, addresses string) *httptest.ResponseRecorder {
		t.Helper()
		w := h.script("POST", "/mailing-list/init/"+path, url.Values{"addresses": {addresses}}.Encode())
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return w
	}
	got := match("news", "OP@example.net\r\nMandy <m@Example.net>\n v@example.net \nstranger@example.org\naway@example.net\nstranger@example.org\nno members yet\n\n").Body.String()
	if want := "skipped: op@example.net\nsubscribed: m@example.net\nunsubscribed: away@example.net\nunsubscribed: two@example.net\nunsubscribed: v@example.net\nunknown: no members yet\nunknown: stranger@example.org\n"; got != want {
		t.Errorf("got\n%swant\n%s", got, want)
	}
	if yes, no := h.lines("subscribers/news"), h.lines("unsubscribed/news"); yes != "m@example.net\nop@example.net\n" || no != "away@example.net\nv@example.net\n" {
		t.Errorf("subscribers %q, unsubscribed %q", yes, no)
	}
	// Who was not on it is still not asked, and can join there later.
	if n := h.count(`SELECT count(*) FROM mailing_list_answers WHERE user_id = 4`); n != 0 {
		t.Error("somebody who never answered is taken for a no")
	}
	var out accessMatchResult
	if w := match("json/news", "two@example.net"); json.Unmarshal(w.Body.Bytes(), &out) != nil || !slices.Equal(out.Subscribed, []string{"two@example.net"}) || !slices.Equal(out.Unsubscribed, []string{"v@example.net"}) || len(out.Skipped)+len(out.Unknown) != 0 || strings.Contains(w.Body.String(), "null") {
		t.Errorf("as JSON: %s", w.Body)
	}
	// Two accounts with one address: the no of one is a no for the mailbox.
	h.exec(`INSERT INTO users (id,username,email) VALUES (10,'other','v@example.net'); INSERT INTO memberships (user_id,member_id,role) VALUES (10,3,'viewer')`)
	if got := match("news", "v@example.net").Body.String(); strings.Contains(got, "\nsubscribed:") || !strings.Contains(got, "unsubscribed: v@example.net\n") {
		t.Errorf("an address of two people: %s", got)
	}
	if got := h.scalar(`SELECT group_concat(changes, ' ') FROM audit_log WHERE action = 'match'`); got != `{"subscribed":[null,1]} {"subscribed":[null,1]}` {
		t.Errorf("the log says %s", got)
	}
	h.exec(`INSERT INTO mailing_list_leavers VALUES (1, 'former@example.net', '2026-01-01T00:00:00Z')`)
	if w := h.script("POST", "/mailing-list/init/news", ""); w.Code != 200 {
		t.Errorf("an empty list: %d %s", w.Code, w.Body)
	}
	if no := h.lines("unsubscribed/news"); !strings.Contains(no, "former@example.net\n") {
		t.Errorf("a Mailman that names nobody makes Peerloom forget who has to leave: %q", no)
	}
	// Some send the other kind of form, as curl -F does.
	r := httptest.NewRequest("POST", "/admin/api/v4/mailing-list/init/news", strings.NewReader("--x\r\nContent-Disposition: form-data; name=\"addresses\"\r\n\r\nop@example.net\nfar@example.org\r\n--x--\r\n"))
	r.Header.Set("X-IXP-Manager-API-Key", h.key)
	r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	w := httptest.NewRecorder()
	if h.h.ServeHTTP(w, r); w.Code != 200 || !strings.Contains(w.Body.String(), "skipped: op@example.net\n") || !strings.Contains(w.Body.String(), "unknown: far@example.org\n") {
		t.Errorf("a form in parts: %d %s", w.Code, w.Body)
	}
	// Half a form must not pass for a short list.
	if w := h.script("POST", "/mailing-list/init/news", "addresses=op@example.net"+strings.Repeat("%0Afar@example.org", 600_000)); w.Code != 400 {
		t.Errorf("a form that is too long: %d", w.Code)
	}
	if yes := h.lines("subscribers/news"); yes != "m@example.net\nop@example.net\ntwo@example.net\n" {
		t.Errorf("an empty list ends subscriptions: %q", yes)
	}
}

// standIn is a Mailman that keeps every list in a file. "members" answers as the
// real one does, with names and capital letters where people wrote them.
var mailmanStandIn = map[int]map[string]string{
	2: {
		"list_members":   `cat "$LISTS/$1"`,
		"add_members":    `[ "$*" = "-r - -w n -a n $7" ] || { echo "called with $*" >&2; exit 3; }; while read -r a; do grep -qixF -e "$a" "$LISTS/$7" && { echo "Already a member: $a" >&2; exit 4; }; echo "$a" >>"$LISTS/$7"; done`,
		"remove_members": `[ "$*" = "-f - -n -N $5" ] || { echo "called with $*" >&2; exit 3; }; while read -r a; do grep -qixF -e "$a" "$LISTS/$5" || { echo "No such member: $a" >&2; exit 4; }; grep -vixF -e "$a" "$LISTS/$5" >"$LISTS/new"; mv "$LISTS/new" "$LISTS/$5"; done`,
	},
	3: {"mailman": `case $1 in
members) [ -s "$LISTS/$2" ] && sed 's/^/Some Body </; s/$/>/' "$LISTS/$2" || echo "$2 has no members" ;;
addmembers) [ "$2" = --no-welcome-msg ] || exit 3; while read -r a; do grep -qixF -e "$a" "$LISTS/$4" && { echo "Already subscribed: $a" >&2; exit 4; }; echo "$a" >>"$LISTS/$4"; done <"$3" ;;
delmembers) [ "$2 $3 $4 $6" = "--no-goodbye-msg --no-admin-notify --file --list" ] || exit 3; while read -r a; do grep -vixF -e "$a" "$LISTS/$7" >"$LISTS/new"; mv "$LISTS/new" "$LISTS/$7"; done <"$5" ;;
*) exit 2 ;; esac`},
}

// The script has to bring people on a list and off it again. In the older system
// nobody ever got off.
func TestMailmanScript(t *testing.T) {
	for _, tool := range []string{"sh", "curl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	for _, version := range []int{2, 3} {
		t.Run(fmt.Sprint("Mailman ", version), func(t *testing.T) {
			h := newAccess(t)
			server := httptest.NewServer(h.h)
			defer server.Close()
			h.API.BaseURL = server.URL
			script := fmt.Sprintf("/mailing-lists/script?mailman=%d", version)
			h.want(409, "no_mailing_lists", "op", "GET", script, nil, nil)
			h.newList(object{"handle": "news", "name": "News", "address": "news@lists.example.net"})
			tech := object{"handle": "tech+all", "name": "Technical"}
			h.newList(tech)
			names := []string{"news", "tech+all"}
			if version == 3 {
				names = []string{"news@lists.example.net", "tech@lists.example.net"}
				h.want(409, "no_list_address", "op", "GET", script, nil, nil)
				tech["address"], tech["version"] = names[1], 1
				h.want(200, "", "op", "PUT", "/mailing-lists/2", tech, nil)
			}
			dir := t.TempDir()
			write := func(name, text string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), mode); err != nil {
					t.Fatal(err)
				}
			}
			for name, body := range mailmanStandIn[version] {
				write(name, "#!/bin/sh\n"+body+"\n", 0o700)
			}
			text, err := h.MailingListScript(t.Context(), version)
			if err != nil {
				t.Fatal(err)
			}
			write("sync", text, 0o700)
			write("key", h.key+"\n", 0o600)
			// The manager is on the first list already, a stranger as well.
			write(names[0], "M@Example.net\nstranger@example.org\n", 0o600)
			write(names[1], "", 0o600)
			run := func() (string, error) {
				c := exec.CommandContext(t.Context(), "sh", filepath.Join(dir, "sync"))
				c.Env = []string{"PATH=" + os.Getenv("PATH"), "LISTS=" + dir, "PEERLOOM_KEY_FILE=" + filepath.Join(dir, "key"), "MAILMAN_BIN=" + dir, "MAILMAN=" + filepath.Join(dir, "mailman"), "TMPDIR=" + t.TempDir()}
				out, err := c.CombinedOutput()
				return string(out), err
			}
			expect := func(when string, want ...string) {
				t.Helper()
				if out, err := run(); err != nil {
					t.Fatalf("%s: %v\n%s", when, err, out)
				}
				for i, name := range names {
					raw, _ := os.ReadFile(filepath.Join(dir, name))
					on := strings.Fields(strings.ToLower(string(raw)))
					slices.Sort(on)
					if strings.Join(on, " ") != want[i] {
						t.Errorf("%s: %s has %v, want %s", when, name, on, want[i])
					}
				}
			}
			h.answer("op", object{"1": true, "2": true})
			expect("the first run", "m@example.net op@example.net stranger@example.org", "op@example.net")
			expect("nothing new", "m@example.net op@example.net stranger@example.org", "op@example.net")
			// Whoever leaves on the account page is taken off, and stays off.
			h.answer("mgr", object{"1": false})
			h.answer("op", object{"2": false})
			for _, when := range []string{"after leaving", "one run later"} {
				expect(when, "op@example.net stranger@example.org", "")
			}
			if yes, no := h.lines("subscribers/news"), h.lines("unsubscribed/news"); yes != "op@example.net\n" || no != "m@example.net\n" {
				t.Errorf("a no does not stay: %q %q", yes, no)
			}
			h.answer("mgr", object{"1": true})
			h.exec(`DELETE FROM users WHERE id = 1`)
			// The key went with the account, so nothing may happen to the lists.
			if out, err := run(); err == nil || !strings.Contains(out, "401") {
				t.Errorf("with a wrong key: %v %s", err, out)
			}
			if raw, _ := os.ReadFile(filepath.Join(dir, names[0])); !strings.Contains(string(raw), "op@example.net") {
				t.Errorf("a failed run changed the list: %s", raw)
			}
			if strings.Contains(text, h.key) {
				t.Error("the script holds a key")
			}
		})
	}
}

// Nobody may come on a list or off it because something failed. These runs meet
// addresses that a shell could stumble over, answers that are none, and a Mailman
// that gives up half way.
func TestMailmanScriptFailures(t *testing.T) {
	for _, tool := range []string{"sh", "curl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	h := newAccess(t)
	h.newList(object{"handle": "news", "name": "News"})
	instead := map[string]http.HandlerFunc{} // by a part of the address
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for part, answer := range instead {
			if strings.Contains(r.URL.Path, part) {
				answer(w, r)
				return
			}
		}
		h.h.ServeHTTP(w, r)
	}))
	defer server.Close()
	h.API.BaseURL = server.URL
	dir := t.TempDir()
	write := func(name, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	mailman := func(name, body string) { t.Helper(); write(name, "#!/bin/sh\n"+body+"\n", 0o700) }
	for name, body := range mailmanStandIn[2] {
		mailman(name, body)
	}
	text, err := h.MailingListScript(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	write("sync", text, 0o700)
	write("key", h.key, 0o600)
	run := func(args ...string) (string, error) {
		c := exec.CommandContext(t.Context(), "sh", append([]string{filepath.Join(dir, "sync")}, args...)...)
		c.Dir = dir
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "LISTS=" + dir, "PEERLOOM_KEY_FILE=" + filepath.Join(dir, "key"), "MAILMAN_BIN=" + dir, "TMPDIR=" + t.TempDir()}
		out, err := c.CombinedOutput()
		return string(out), err
	}
	on := func(when string, want ...string) {
		t.Helper()
		raw, _ := os.ReadFile(filepath.Join(dir, "news"))
		got := strings.Fields(strings.ToLower(string(raw)))
		slices.Sort(got)
		if slices.Sort(want); !slices.Equal(got, want) {
			t.Errorf("%s: on the list are %q, want %q", when, got, want)
		}
	}
	step := func(when string, want ...string) {
		t.Helper()
		for range 2 { // the second run has nothing left to do
			if out, err := run(); err != nil || out != "" {
				t.Fatalf("%s: %v %s", when, err, out)
			}
			on(when, want...)
		}
	}
	odd := []string{"o'brien@example.net", "a`touch$ifs$x`{b}|*?@example.net", "-n@example.net", "per%20cent&x=y+z@example.net"}
	for i, address := range odd {
		h.exec(`INSERT INTO users (id,username,email) VALUES (?1,?2,?2)`, 30+i, address)
		h.exec(`INSERT INTO memberships (user_id,member_id,role) VALUES (?,3,'viewer')`, 30+i)
	}
	h.exec(`INSERT INTO users (id,username,email,disabled) VALUES (40,'blocked','blocked@example.net',1),(41,'former','former@example.net',0); INSERT INTO memberships (user_id,member_id,role) VALUES (40,3,'viewer'),(41,3,'viewer')`)
	write("news", "", 0o600)
	step("an empty list")
	h.exec(`INSERT INTO mailing_list_answers SELECT 1, id, 1, 'x' FROM users WHERE id BETWEEN 30 AND 39`)
	step("odd addresses join", odd...)
	// People on the list whom nobody asked: one may read it, one is blocked, one is a stranger, one leaves with the account.
	write("news", strings.Join(odd, "\n")+"\nM@example.net\nblocked@example.net\nstranger@example.org\nformer@example.net\n", 0o600)
	step("some were there before", append([]string{"m@example.net", "stranger@example.org", "former@example.net"}, odd...)...)
	h.exec(`UPDATE mailing_list_answers SET wanted = 0 WHERE user_id BETWEEN 30 AND 39; DELETE FROM users WHERE id = 41; INSERT INTO mailing_list_answers VALUES (1,1,1,'x')`)
	before := append([]string{"m@example.net", "stranger@example.org", "former@example.net"}, odd...)

	// Asked first, the script names everybody and does nothing.
	want := "news: would add op@example.net\n"
	for _, s := range slices.Sorted(slices.Values(append([]string{"former@example.net"}, odd...))) {
		want += "news: would remove " + s + "\n"
	}
	if out, err := run("-n"); err != nil || out != want {
		t.Errorf("-n: %v %q, want %q", err, out, want)
	}
	if out, err := run("--help"); err == nil || !strings.Contains(out, "usage") {
		t.Errorf("an unknown option: %v %s", err, out)
	}
	on("after looking", before...)

	page := func(status int, kind string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", kind)
			w.Header().Set("Location", "/login")
			w.WriteHeader(status)
			fmt.Fprint(w, "The exchange is being moved. Ask\nm@example.net\nstranger@example.org\n")
		}
	}
	for _, part := range []string{"/init/", "/subscribers/", "/unsubscribed/"} {
		for what, answer := range map[string]http.HandlerFunc{
			"503":          page(503, "text/plain"),
			"a redirect":   page(302, "text/plain"),
			"another page": page(200, "text/html"),
			"half an answer": func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "999")
				page(200, "text/plain; charset=utf-8")(w, r)
			},
		} {
			instead = map[string]http.HandlerFunc{part: answer}
			if out, err := run(); err == nil || !strings.Contains(out, strings.Trim(part, "/")+"/news: ") {
				t.Errorf("%s says %s: %v %q", part, what, err, out)
			}
			on(part+" says "+what, before...)
		}
	}
	instead = nil
	mailman("list_members", `echo "stranger@example.org"; echo "lost the lock" >&2; exit 1`)
	if out, err := run(); err == nil || !strings.Contains(out, "news: Mailman did not name the members") {
		t.Errorf("%v %s", err, out)
	}
	on("Mailman names only some", before...)
	// Whoever leaves gets off even when Mailman takes somebody else not.
	mailman("list_members", mailmanStandIn[2]["list_members"])
	mailman("add_members", "exit 1")
	if out, err := run(); err == nil || out != "news: Mailman did not add everybody\n" {
		t.Errorf("%v %q", err, out)
	}
	on("Mailman adds nobody", "m@example.net", "stranger@example.org")
	mailman("add_members", mailmanStandIn[2]["add_members"])
	step("all is well again", "m@example.net", "op@example.net", "stranger@example.org")
	if _, err := os.Stat(filepath.Join(dir, "x")); err == nil {
		t.Error("an address was run as a command")
	}
}
