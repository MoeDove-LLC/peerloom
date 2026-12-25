package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

type noticesSeen struct {
	Notices map[string]struct{ En, Zh string }
	Links   []struct {
		URL   string
		Label struct{ En, Zh string }
	}
}

// seen lists what a reader finds: the places with a text and the links in the menu.
func (h *harness) seen(user string) string {
	h.t.Helper()
	var got noticesSeen
	h.must(200, user, "GET", "/notices", nil, &got)
	out := slices.Sorted(maps.Keys(got.Notices))
	for _, l := range got.Links {
		out = append(out, l.URL)
	}
	return strings.Join(out, " ")
}

func (h *harness) notice(place string) string {
	h.t.Helper()
	return "/notices/" + h.text(`SELECT id FROM notices WHERE place = ?`, place)
}

func TestNoticesAccess(t *testing.T) {
	h := newHarness(t)
	h.allow("GET", "/notices", nil, [4]int{200, 200, 200, 200})
	operators := [4]int{401, 403, 403, 200}
	h.allow("GET", "/notices/all", nil, operators)
	h.allow("PUT", h.notice("home"), obj{"textEn": "Hello", "shown": true}, operators)
	h.allow("PUT", "/notices/99", obj{"textEn": "Hello"}, [4]int{401, 403, 403, 404})
	link := obj{"labelEn": "Wiki", "url": "https://wiki.example.net", "minRole": "viewer"}
	h.allow("POST", "/menu-links", link, operators)
	h.allow("PUT", "/menu-links/1", link, operators)
	h.allow("POST", "/menu-links/1/move", obj{"up": true}, [4]int{401, 403, 403, 204})
	h.allow("DELETE", "/menu-links/1", nil, [4]int{401, 403, 403, 204})
	h.allow("DELETE", "/menu-links/1", nil, [4]int{401, 403, 403, 404})
	h.allow("PUT", "/menu-links/1", link, [4]int{401, 403, 403, 404})
}

// Nobody finds a text that is not meant for them, and an emptied one is gone everywhere.
func TestNoticesReachTheirReaders(t *testing.T) {
	h := newHarness(t)
	want := func(when string, all map[string]string) {
		t.Helper()
		for user, want := range all {
			if got := h.seen(user); got != want {
				t.Errorf("%s, %q sees %q want %q", when, user, got, want)
			}
		}
	}
	want("at first", map[string]string{"": "", "view": "", "mgr": "", "op": ""})
	var all struct{ Notices []Notice }
	h.must(200, "op", "GET", "/notices/all", nil, &all)
	if len(all.Notices) != 5 {
		t.Fatalf("places: %+v", all.Notices)
	}
	for _, n := range all.Notices {
		h.must(200, "op", "PUT", h.notice(n.Place), obj{"textZh": "关于 " + n.Place, "shown": true}, nil)
	}
	for i, role := range documentRank {
		h.must(200, "op", "POST", "/menu-links", obj{"labelEn": "L", "url": fmt.Sprint("/", i), "minRole": role}, nil)
	}
	full := "footer home macs rules"
	want("written", map[string]string{"": "footer signIn /0", "view": full + " /0 /1", "mgr": full + " /0 /1 /2", "op": full + " /0 /1 /2 /3"})

	// Whoever still owes a code could be anybody who has guessed a password.
	h.exec(`INSERT INTO totp (user_id, secret_enc, enabled) VALUES (3, 'x', 1)`)
	h.signInAs("view")
	want("without the code", map[string]string{"view": "footer signIn /0"})
	h.exec(`DELETE FROM totp`)
	h.signInAs("view")

	h.must(200, "op", "PUT", h.notice("home"), obj{"textZh": "关于", "shown": false}, nil)
	h.must(200, "op", "PUT", h.notice("macs"), obj{"textEn": " \n\u200b\ufeff", "textZh": "", "shown": true}, nil)
	h.must(200, "op", "PUT", h.notice("signIn"), obj{"textEn": "", "textZh": "", "shown": true}, nil)
	h.must(200, "op", "PUT", h.notice("footer"), obj{"textEn": "", "textZh": "", "shown": true}, nil)
	want("emptied", map[string]string{"": "/0", "view": "rules /0 /1", "op": "rules /0 /1 /2 /3"})

	// A page that members do not have says nothing to them, and operators can tell.
	unseen := func() string {
		var all struct{ Unseen []string }
		h.must(200, "op", "GET", "/notices/all", nil, &all)
		return strings.Join(all.Unseen, " ")
	}
	if got := unseen(); got != "macs" {
		t.Errorf("not seen by members: %q", got)
	}
	h.exec(`INSERT INTO settings (key, value) VALUES ('routing', '{"memberRules":"nobody"}') ON CONFLICT (key) DO UPDATE SET value = json_patch(value, '{"memberRules":"nobody"}')`)
	want("without the page of rules", map[string]string{"view": "/0 /1", "op": "rules /0 /1 /2 /3"})
	h.exec(`INSERT INTO settings (key, value) VALUES ('ports', '{"memberMacs":"managers"}') ON CONFLICT (key) DO UPDATE SET value = json_patch(value, '{"memberMacs":"managers"}')`)
	if got := unseen(); got != "rules" {
		t.Errorf("not seen by members: %q", got)
	}
}

func TestNoticesSave(t *testing.T) {
	h := newHarness(t)
	long := strings.Repeat("字", 1001)
	for _, x := range []struct {
		place string
		body  obj
		want  map[string]string
	}{
		{"footer", obj{"textEn": "one\ntwo"}, map[string]string{"textEn": "one_line"}},
		{"footer", obj{"textZh": strings.Repeat("字", 301)}, map[string]string{"textZh": "too_long"}},
		{"signIn", obj{"textEn": long, "textZh": long}, map[string]string{"textEn": "too_long", "textZh": "too_long"}},
		{"home", obj{"textEn": strings.Repeat("x", 10_001)}, map[string]string{"textEn": "too_long"}},
	} {
		h.refused("PUT", h.notice(x.place), x.body, x.want)
	}
	var saved Notice
	h.must(200, "op", "PUT", h.notice("signIn"), obj{"textEn": "Work tonight\n\n- one", "textZh": long[:3], "shown": true}, &saved)
	if saved.TextEn != "Work tonight\n\n- one" || saved.UpdatedAt == "" || saved.Version != 2 {
		t.Errorf("saved: %+v", saved)
	}
	// Two people with the same page open.
	h.must(200, "op", "PUT", h.notice("signIn"), obj{"textEn": "Work is over", "shown": true, "version": 2}, nil)
	var clash stale
	h.must(409, "op", "PUT", h.notice("signIn"), obj{"textEn": "Work tomorrow", "shown": true, "version": 2}, &clash)
	if clash.Error.Details.ChangedBy != "op" {
		t.Errorf("conflict: %+v", clash.Error)
	}
	if got := h.text(`SELECT entity || ' ' || summary || ' ' || json_extract(changes, '$.textEn[1]') FROM audit_log ORDER BY id DESC LIMIT 1`); got != "notice signIn Work is over" {
		t.Errorf("log: %s", got)
	}
}

func TestMenuLinks(t *testing.T) {
	h := newHarness(t)
	link := func(url string) obj { return obj{"labelEn": "Site", "url": url, "minRole": "viewer"} }
	h.refused("POST", "/menu-links", obj{"labelEn": "\u200b", "labelZh": "\u2060 \ufeff", "url": "/", "minRole": "public"}, map[string]string{"labelEn": "one_language"}) // nobody could see it
	h.refused("POST", "/menu-links", obj{}, map[string]string{"labelEn": "one_language", "url": "required", "minRole": "choice"})
	h.refused("POST", "/menu-links", obj{"labelZh": strings.Repeat("字", 61), "labelEn": "a\nb", "url": "/", "minRole": "admin"}, map[string]string{"labelEn": "one_line", "labelZh": "too_long", "minRole": "choice"})
	for _, url := range []string{"javascript:alert(1)", "JavaScript://example.net/%0aalert(1)", "data:text/html,x", "vbscript:x", "file:///etc/passwd", "ftp://example.net", "//evil.example", "/.//evil.example", "/a/..//evil.example", "/\\evil.example", `\\evil.example`, "http://", "https:///x",
		"https://ix.example@evil.example/", "https://ix.example:443@evil.example", "nonsense", "with space.example", "mailto:", "mailto:Ann <ann@example.net>", "mailto:ann@example.net\nBcc: x", "https://a.example/\"onclick=", "wiki:8080",
		"https://example.net:99999/", "http://10.0.0.256/", "1.2.3.4.5", "http://[zz]/", "https://./"} {
		var got failure
		h.must(422, "op", "POST", "/menu-links", link(url), &got)
		if code := got.Error.Fields["url"]; code != "link" && code != "one_line" {
			t.Errorf("%q: %v", url, got.Error.Fields)
		}
	}
	for url, want := range map[string]string{"example.net/fees": "https://example.net/fees", "http://wiki:8080/": "http://wiki:8080/", "https://中文.example/": "https://中文.example/", "/pages/fees#ports": "/pages/fees#ports",
		"/": "/", "mailto:noc@example.net": "mailto:noc@example.net", "http://192.0.2.9:8080": "http://192.0.2.9:8080", "https://[2001:db8::1]/x": "https://[2001:db8::1]/x", "https://example.net./": "https://example.net./", " https://example.net ": "https://example.net"} {
		var got MenuLink
		h.must(200, "op", "POST", "/menu-links", link(url), &got)
		if got.URL != want {
			t.Errorf("%q became %q", url, got.URL)
		}
	}
	h.exec(`DELETE FROM menu_links`)
	var ids []int64
	for _, name := range []string{"A", "B", "C"} {
		var got MenuLink
		h.must(200, "op", "POST", "/menu-links", obj{"labelZh": name, "url": "/" + name, "minRole": "public"}, &got)
		ids = append(ids, got.ID)
	}
	move := func(i int, up bool, want string) {
		t.Helper()
		h.must(204, "op", "POST", fmt.Sprintf("/menu-links/%d/move", ids[i]), obj{"up": up}, nil)
		if got := h.seen(""); got != want {
			t.Errorf("order %q want %q", got, want)
		}
	}
	move(2, true, "/A /C /B")
	move(2, true, "/C /A /B")
	move(2, true, "/C /A /B") // it is the first already
	move(1, false, "/C /A /B")
	// Moving is no change of the form that somebody else has open.
	h.must(200, "op", "PUT", fmt.Sprint("/menu-links/", ids[2]), obj{"labelZh": "C", "url": "/C", "minRole": "operator", "version": 1}, nil)
	if got := h.seen("mgr"); got != "/A /B" {
		t.Errorf("a manager sees %q", got)
	}
	h.must(204, "op", "DELETE", fmt.Sprint("/menu-links/", ids[0]), nil, nil)
	if got := h.seen("op"); got != "/C /B" {
		t.Errorf("after deleting: %q", got)
	}
	raw := h.text(`SELECT json_group_array(DISTINCT action) FROM audit_log WHERE entity = 'menu_link'`)
	var did []string
	if _ = json.Unmarshal([]byte(raw), &did); !slices.Contains(did, "create") || !slices.Contains(did, "update") || !slices.Contains(did, "delete") {
		t.Errorf("log: %s", raw)
	}
}
