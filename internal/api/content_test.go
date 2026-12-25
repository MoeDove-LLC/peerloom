package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/logo"
)

// contentLab also answers the addresses at the root of the site.
func contentLab(t *testing.T) *harness {
	h := portsLab(t)
	h.FilesDir, h.BaseURL = t.TempDir(), "https://ix.example.net"
	logoPace = &peopleLimiter{max: 100, window: time.Minute}
	r := chi.NewRouter()
	r.Use(h.ID.Load)
	h.Mount(r)
	r.Group(func(r chi.Router) { h.MountLinks(r) })
	h.h = r
	return h
}

// picture is a PNG file with a filled middle.
func picture(w, h, margin int, c color.Color) string {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds().Inset(margin), image.NewUniform(c), image.Point{}, draw.Src)
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.String()
}

type logoAnswer struct {
	Logo               *MemberLogo
	TransparentPercent int
}

func (h *harness) logos(on bool) {
	h.t.Helper()
	h.must(200, "op", "PUT", "/settings", obj{"changes": obj{"members.logos": on}}, nil)
}

func (h *harness) shown(user string) (list, one string) {
	h.t.Helper()
	var all Page[PublicMember]
	h.must(200, user, "GET", "/public/members", nil, &all)
	for _, m := range all.Items {
		if m.ShortName == "example" && m.Logo != nil {
			list = m.Logo.URL
		}
	}
	var entry PublicMemberDetail
	h.must(200, user, "GET", "/public/members/example", nil, &entry)
	if entry.Logo != nil {
		one = entry.Logo.URL
	}
	return list, one
}

func TestMemberLogos(t *testing.T) {
	h := contentLab(t)
	good := picture(400, 160, 20, color.NRGBA{20, 90, 200, 255})

	// Off at first. Operators can prepare everything, and nobody else sees it.
	for user, want := range map[string]int{"": 401, "view": 403, "mgr": 403, "op": 200} {
		if got := h.call(user, "GET", "/members/2/logo", nil, nil); got != want {
			t.Errorf("switched off, as %q: %d want %d", user, got, want)
		}
	}
	if c := h.upload("mgr", "/members/2/logo", "a.png", good, nil, nil); c != 403 {
		t.Errorf("upload while it is off: %d", c)
	}
	var is logoAnswer
	if c := h.upload("op", "/members/2/logo", "early bird.png", good, nil, &is); c != 200 || is.Logo.Width != 200 || is.Logo.Height != 80 || is.Logo.Name != "early bird.png" || is.Logo.UploadedBy != "op" || is.TransparentPercent != 0 {
		t.Fatalf("%d %+v", c, is.Logo)
	}
	first := is.Logo.URL
	if a, b := h.shown("op"); a+b != "" {
		t.Errorf("the directory shows a logo while they are off: %q %q", a, b)
	}
	// The address has the form that other websites know, and works whatever the switch says.
	if m := regexp.MustCompile(`^/logos/([0-9a-f])/([0-9a-f])/([0-9a-f])([0-9a-f])[0-9a-f]{38}-2\.png$`).FindStringSubmatch(first); m == nil || m[1] != m[3] || m[2] != m[4] {
		t.Fatalf("address %s", first)
	}
	w := h.get("", first)
	if img, err := png.Decode(w.Body); w.Code != 200 || err != nil || img.Bounds().Dy() != 80 || w.Header().Get("Content-Type") != "image/png" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("the file: %d %v %v", w.Code, err, w.Header())
	}
	name := first[strings.LastIndex(first, "/")+1:]
	for _, wrong := range []string{"/logos/x/y/" + name, "/logos/" + name[:2] + "//" + name, "/logos/0/0/00.png", "/logos/./../" + name, "/logos/" + name[:1] + "/" + name[1:2] + "/..%2f" + name} {
		if c := h.get("", wrong).Code; c != 404 {
			t.Errorf("%s: %d", wrong, c)
		}
	}

	h.logos(true)
	for _, user := range []string{"", "view", "op"} {
		if a, b := h.shown(user); a != first || b != first {
			t.Errorf("the directory shows %q %q to %q", a, b, user)
		}
	}
	is = logoAnswer{}
	h.must(200, "view", "GET", "/members/2/logo", nil, &is)
	if is.Logo.UploadedBy != "" || is.TransparentPercent != 20 {
		t.Errorf("a member reads %+v, %d%%", is.Logo, is.TransparentPercent)
	}
	// Everybody of a member may change it, and nobody that of another one.
	for _, user := range []string{"view", "mgr"} {
		h.must(404, user, "GET", "/members/3/logo", nil, nil)
		h.must(404, user, "DELETE", "/members/3/logo", nil, nil)
		if c := h.upload(user, "/members/3/logo", "a.png", good, nil, nil); c != 404 {
			t.Errorf("%s uploads for another member: %d", user, c)
		}
	}
	h.must(404, "op", "GET", "/members/99/logo", nil, nil)

	// The same picture again keeps its file.
	if c := h.upload("view", "/members/2/logo", "again.png", good, nil, &is); c != 200 || is.Logo.URL != first || is.Logo.Name != "again.png" || h.get("", first).Code != 200 {
		t.Errorf("the same picture again: %d %+v", c, is.Logo)
	}

	// The edge counts for members only.
	box := picture(200, 80, 0, color.Black)
	var bad struct {
		Error struct {
			Code    string
			Fields  map[string]string
			Details map[string]int
		}
	}
	if c := h.upload("view", "/members/2/logo", "box.png", box, nil, &bad); c != 422 || bad.Error.Fields["file"] != "edge" || bad.Error.Details["found"] != 0 || bad.Error.Details["needed"] != 20 {
		t.Errorf("a box: %d %+v", c, bad)
	}
	if c := h.upload("op", "/members/3/logo", "box.png", box, nil, nil); c != 200 {
		t.Errorf("a box from an operator: %d", c)
	}
	h.must(200, "op", "PUT", "/settings", obj{"changes": obj{"members.logosTransparent": false}}, nil)
	if c := h.upload("view", "/members/2/logo", "box.png", box, nil, &is); c != 200 || is.TransparentPercent != 0 {
		t.Errorf("a box while any will do: %d", c)
	}
	for file, want := range map[string]string{"<svg/>": "png", picture(4001, 1, 0, color.Black): "pixels", picture(4000, 10, 0, color.Black): "proportion", "": "required"} {
		bad.Error.Fields = nil
		if c := h.upload("mgr", "/members/2/logo", "x.png", file, nil, &bad); c != 422 || bad.Error.Fields["file"] != want {
			t.Errorf("want %s: %d %+v", want, c, bad.Error)
		}
	}
	if c := h.upload("mgr", "/members/2/logo", "x.png", good+strings.Repeat("x", logo.MaxBytes), nil, &bad); c != 413 || bad.Error.Code != "too_large" || bad.Error.Details["bytes"] != 2<<20 {
		t.Errorf("too large: %d %+v", c, bad)
	}

	// The former file is gone, on the disk as well.
	left := func() string {
		files, _ := os.ReadDir(h.logoDir())
		var out []string
		for _, f := range files {
			out = append(out, f.Name()[41:])
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	if c := h.get("", first).Code; c != 404 || left() != "2.png 3.png" {
		t.Errorf("after replacing: %d, files %s", c, left())
	}
	h.must(204, "view", "DELETE", "/members/2/logo", nil, nil)
	h.must(404, "view", "DELETE", "/members/2/logo", nil, nil)
	if h.must(200, "view", "GET", "/members/2/logo", nil, &is); is.Logo != nil || left() != "3.png" {
		t.Errorf("after deleting: %+v, files %s", is.Logo, left())
	}
	if got := h.text(`SELECT group_concat(action || ' ' || member_id || ' ' || summary, ', ') FROM (SELECT * FROM audit_log WHERE entity = 'logo' AND member_id = 2 ORDER BY id)`); got != "create 2 Example, update 2 Example, update 2 Example, delete 2 Example" {
		t.Errorf("the log says %s", got)
	}
}

// Files of early releases of the older system have no number of a member in
// their name, so two members can share one.
func TestSharedLogoFile(t *testing.T) {
	h := contentLab(t)
	const name = "0beec7b5ea3f0fdbc95d0dd47f3c5bc275da8a33.png"
	if err := contentStore(h.logoDir(), name, []byte(picture(10, 80, 0, color.Black))); err != nil {
		t.Fatal(err)
	}
	h.exec(`INSERT INTO member_logos (member_id, storage_key, sha256, original_name, width, height, uploaded_at) VALUES (2,?1,'x','a.png',10,80,'2020-01-01T00:00:00Z'),(3,?1,'x','a.png',10,80,'2020-01-01T00:00:00Z')`, name)
	h.must(204, "op", "DELETE", "/members/2/logo", nil, nil)
	if w := h.get("", "/logos/0/b/"+name); w.Code != 200 {
		t.Errorf("the other member lost its logo: %d", w.Code)
	}
	h.must(204, "op", "DELETE", "/members/3/logo", nil, nil)
	if _, err := os.Stat(filepath.Join(h.logoDir(), name)); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
}

func TestLogoLeavesWithItsMember(t *testing.T) {
	h := contentLab(t)
	var is logoAnswer
	h.upload("op", "/members/6/logo", "friend.png", picture(400, 160, 20, color.White), nil, &is)
	if is.Logo.Backdrop != "dark" {
		t.Errorf("a white logo needs a dark ground: %+v", is.Logo)
	}
	var held struct{ Items []MemberHolding }
	h.must(200, "op", "GET", "/members/6/offboarding", nil, &held)
	if len(held.Items) != 1 || held.Items[0].Kind != "logo" || held.Items[0].Blocks || held.Items[0].Items[0].Label != "friend.png" || held.Items[0].Items[0].Detail != "200 × 80" {
		t.Errorf("offboarding: %+v", held.Items)
	}
	h.must(204, "op", "DELETE", "/members/6", obj{"confirm": "friend"}, nil)
	if c := h.get("", is.Logo.URL).Code; c != 404 {
		t.Errorf("the address still answers: %d", c)
	}
	file := filepath.Join(h.logoDir(), is.Logo.URL[strings.LastIndex(is.Logo.URL, "/")+1:])
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	if said, err := h.housekeeping(t.Context()); err != nil || !strings.Contains(said, "stored_files") {
		t.Errorf("housekeeping: %s %v", said, err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
	// The name of whoever uploaded it outlives the account.
	h.exec(`INSERT INTO users (id,username,email) VALUES (9,'leaver','l@example.net')`)
	h.exec(`INSERT INTO member_logos (member_id, storage_key, sha256, original_name, width, height, uploaded_by, uploaded_at) VALUES (3,'ab.png','x','a.png',10,80,9,'2020-01-01T00:00:00Z')`)
	h.exec(`DELETE FROM users WHERE id = 9`)
	if h.must(200, "op", "GET", "/members/3/logo", nil, &is); is.Logo.UploadedBy != "leaver" {
		t.Errorf("uploaded by %q", is.Logo.UploadedBy)
	}
}

// Several people and the nightly job may work on logos at the same moment.
func TestLogosAtTheSameMoment(t *testing.T) {
	h := contentLab(t)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			path := fmt.Sprintf("/members/%d/logo", 2+i%2)
			switch code := 0; i % 5 {
			case 3:
				if code = h.call("op", "DELETE", path, nil, nil); code != 204 && code != 404 {
					t.Errorf("removing: %d", code)
				}
			case 4: // every file counts as old here
				if _, err := h.sweepFiles(t.Context(), h.logoDir(), "member_logos", time.Now().Add(time.Hour)); err != nil {
					t.Error(err)
				}
			default:
				if code = h.upload("op", path, "a.png", picture(20, 8, 1+i%2, color.Black), nil, nil); code != 200 {
					t.Errorf("uploading: %d", code)
				}
			}
		})
	}
	wg.Wait()
	var files []string
	stored, _ := os.ReadDir(h.logoDir())
	for _, f := range stored {
		files = append(files, f.Name())
	}
	if want := h.text(`SELECT coalesce(group_concat(storage_key, ' '), '') FROM (SELECT storage_key FROM member_logos ORDER BY 1)`); strings.Join(files, " ") != want {
		t.Errorf("the records name %q, the files are %q", want, files)
	}

	// The member goes while its new logo is being drawn, and the nightly job comes
	// across a file whose record is about to be written.
	logoFiles.Lock()
	if err := contentStore(h.logoDir(), "new.png", nil); err != nil {
		t.Fatal(err)
	}
	code, swept := make(chan int), make(chan error)
	go func() {
		code <- h.upload("op", "/members/6/logo", "a.png", picture(20, 8, 1, color.Black), nil, nil)
	}()
	go func() {
		_, err := h.sweepFiles(t.Context(), h.logoDir(), "member_logos", time.Now().Add(time.Hour))
		swept <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(h.logoDir(), "new.png")); err != nil {
		t.Error(err)
	}
	h.must(204, "op", "DELETE", "/members/6", obj{"confirm": "friend"}, nil)
	logoFiles.Unlock()
	if c := <-code; c != 404 {
		t.Errorf("a logo for a member that has gone: %d", c)
	}
	if err := <-swept; err != nil {
		t.Error(err)
	}
}

// Pictures are drawn one after the other, so one member may not send any number.
func TestLogosOfOneMemberTakeTurns(t *testing.T) {
	h := contentLab(t)
	h.logos(true)
	h.must(200, "op", "PUT", "/settings", obj{"changes": obj{"members.logosTransparent": false}}, nil)
	logo := picture(20, 8, 1, color.Black)
	logoPace = &peopleLimiter{max: 3, window: time.Hour}
	for i := range 3 {
		if c := h.upload([]string{"view", "mgr"}[i%2], "/members/2/logo", "a.png", logo, nil, nil); c != 200 {
			t.Fatalf("upload %d: %d", i, c)
		}
	}
	var no struct {
		Error struct {
			Code   string
			Fields map[string]string
		}
	}
	if c := h.upload("view", "/members/2/logo", "a.png", logo, nil, &no); c != 429 || no.Error.Code != "logo_pace" || no.Error.Fields["file"] != "too_often" {
		t.Errorf("one more: %d %+v", c, no)
	}
	if c := h.upload("op", "/members/2/logo", "a.png", logo, nil, nil); c != 200 {
		t.Errorf("an operator: %d", c)
	}

	// Of an operator who acts as somebody, the record names the operator.
	logoPace = &peopleLimiter{max: 3, window: time.Hour}
	h.exec(`UPDATE sessions SET actor_id = 1 WHERE user_id = 3`)
	if c := h.upload("view", "/members/2/logo", "b.png", logo, nil, nil); c != 200 {
		t.Errorf("acting as a viewer: %d", c)
	}
	var is logoAnswer
	if h.must(200, "op", "GET", "/members/2/logo", nil, &is); is.Logo.UploadedBy != "op" {
		t.Errorf("uploaded by %q", is.Logo.UploadedBy)
	}
}

func TestLogoGalleryAndReminder(t *testing.T) {
	h := contentLab(t)
	for _, id := range []int{2, 3, 6} {
		h.upload("op", fmt.Sprintf("/members/%d/logo", id), "a.png", picture(200, 80, 5, color.Black), nil, nil)
	}
	type gallery struct {
		Items   []struct{ Name string }
		Total   int
		Without int
	}
	for query, want := range map[string]string{"": "Example Net, Friend, Other Net 3 3", "?kind=associate": "Friend 1 0", "?q=other": "Other Net 1 0", "?q=resold": " 0 1", "?size=1&page=2": "Friend 3 3", "?state=left": " 0 0"} {
		var g gallery
		h.must(200, "op", "GET", "/members/logos"+query, nil, &g)
		var names []string
		for _, x := range g.Items {
			names = append(names, x.Name)
		}
		if got := fmt.Sprint(strings.Join(names, ", "), " ", g.Total, " ", g.Without); got != want {
			t.Errorf("%q: %s, want %s", query, got, want)
		}
	}
	h.must(403, "mgr", "GET", "/members/logos", nil, nil)

	asked := func() bool {
		var home struct{ Tasks []struct{ Kind string } }
		h.must(200, "view", "GET", "/home/member", nil, &home)
		return slices.ContainsFunc(home.Tasks, func(x struct{ Kind string }) bool { return x.Kind == "logo" })
	}
	h.must(204, "op", "DELETE", "/members/2/logo", nil, nil)
	if asked() {
		t.Error("the home page asks for a logo that nobody would see")
	}
	h.logos(true)
	if !asked() {
		t.Error("the home page does not ask for a logo")
	}
	h.upload("view", "/members/2/logo", "a.png", picture(200, 80, 5, color.Black), nil, nil)
	if asked() {
		t.Error("the home page asks for a logo that is there")
	}
}

func TestExchangeLogo(t *testing.T) {
	h := contentLab(t)
	type answer struct{ Logo *logo.Shown }
	session := func() *logo.Shown {
		r := chi.NewRouter()
		h.ID.Mount(r)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/session", nil))
		var a answer
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
		return a.Logo
	}
	if session() != nil {
		t.Error("a new installation has a logo")
	}
	file := picture(1536, 200, 10, color.White)
	for user, want := range map[string]int{"": 401, "view": 403, "mgr": 403, "op": 200} {
		if c := h.upload(user, "/settings/logo", "ix.png", file, nil, nil); c != want {
			t.Errorf("upload as %q: %d", user, c)
		}
	}
	l := session()
	if l == nil || l.Width != 768 || l.Height != 100 || l.Backdrop != "dark" {
		t.Fatalf("visitors read %+v", l)
	}
	if w := h.get("", l.URL); w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !strings.HasPrefix(w.Body.String(), "\x89PNG") {
		t.Errorf("the file: %d %v", w.Code, w.Header())
	}
	var bad failure
	if c := h.upload("op", "/settings/logo", "ix.svg", "<svg/>", nil, &bad); c != 422 || bad.Error.Fields["file"] != "png" {
		t.Errorf("another format: %d %+v", c, bad)
	}
	h.must(204, "op", "DELETE", "/settings/logo", nil, nil)
	if c := h.get("", l.URL).Code; session() != nil || c != 404 {
		t.Errorf("after deleting: %+v %d", session(), c)
	}
	if got := h.text(`SELECT group_concat(changes, ' ') FROM (SELECT changes FROM audit_log WHERE entity = 'settings' ORDER BY id)`); got != `{"exchange.logo":[null,"ix.png (768 × 100)"]} {"exchange.logo":["ix.png (768 × 100)",null]}` {
		t.Errorf("the log says %s", got)
	}
}

func TestOwnPages(t *testing.T) {
	h := contentLab(t)
	page := func(slug, role string, more obj) obj {
		return portsWith(obj{"slug": slug, "titleEn": "About " + slug, "titleZh": "", "bodyEn": "Text of " + slug, "bodyZh": "", "minRole": role, "inMenu": true}, more)
	}
	var made OwnPage
	for i, x := range []obj{page("fees", "public", nil), page("rules", "viewer", obj{"titleZh": "规则", "bodyZh": "请先阅读"}), page("staff", "operator", nil), page("board", "manager", obj{"inMenu": false})} {
		if h.must(200, "op", "POST", "/own-pages", x, &made); made.ID != int64(i+1) || made.Version != 1 {
			t.Fatalf("%+v", made)
		}
	}
	for _, x := range []struct {
		form        obj
		field, code string
	}{
		{page("", "public", nil), "slug", "required"}, {page("House Rules", "public", nil), "slug", "page_address"}, {page("a/b", "public", nil), "slug", "page_address"}, {page("-a", "public", nil), "slug", "page_address"}, {page("fees", "public", nil), "slug", "taken"},
		{page("x", "nobody", nil), "minRole", "choice"}, {page("x", "public", obj{"titleEn": " "}), "titleEn", "one_language"}, {page("x", "public", obj{"bodyEn": " "}), "bodyEn", "one_language"},
		{page("x", "public", obj{"titleZh": "a\nb"}), "titleZh", "one_line"}, {page("x", "public", obj{"bodyZh": strings.Repeat("字", pageTextLength+1)}), "bodyZh", "too_long"},
	} {
		var bad failure
		if c := h.call("op", "POST", "/own-pages", x.form, &bad); c != 422 || bad.Error.Fields[x.field] != x.code || len(bad.Error.Fields) != 1 {
			t.Errorf("%s %s: %d %+v", x.field, x.code, c, bad.Error.Fields)
		}
	}
	h.must(200, "op", "POST", "/own-pages", page("chinese", "public", obj{"titleEn": "", "bodyEn": "", "titleZh": "收费", "bodyZh": "每年"}), &made)

	// A page above the reader's role looks like one that does not exist.
	for slug, want := range map[string]string{"fees": " view mgr op", "rules": "view mgr op", "board": "mgr op", "staff": "op", "nothing": ""} {
		var sees []string
		var refused string
		for _, user := range []string{"", "view", "mgr", "op"} {
			w := h.get(user, "/pages/"+slug)
			switch w.Code {
			case 200:
				sees = append(sees, user)
			case 404:
				if refused != "" && refused != w.Body.String() || !strings.Contains(w.Body.String(), "not_found") {
					t.Errorf("%s: %s", slug, w.Body)
				}
				refused = w.Body.String()
			default:
				t.Errorf("%s as %q: %d", slug, user, w.Code)
			}
		}
		if got := strings.Join(sees, " "); got != want {
			t.Errorf("%s is open to %q, want %q", slug, got, want)
		}
	}
	menu := func(user string) string {
		var out struct {
			Items   []struct{ Slug string }
			Support bool
		}
		h.must(200, user, "GET", "/pages", nil, &out)
		var all []string
		for _, x := range out.Items {
			all = append(all, x.Slug)
		}
		if out.Support {
			all = append(all, "+contacts")
		}
		return strings.Join(all, " ")
	}
	for user, want := range map[string]string{"": "fees chinese", "view": "fees rules chinese", "mgr": "fees rules chinese", "op": "fees rules staff chinese"} {
		if got := menu(user); got != want {
			t.Errorf("menu of %q: %s, want %s", user, got, want)
		}
	}
	h.must(204, "op", "POST", "/own-pages/5/move", obj{"up": true}, nil)
	h.must(204, "op", "POST", "/own-pages/5/move", obj{"up": true}, nil)
	h.must(204, "op", "POST", "/own-pages/1/move", obj{"up": true}, nil) // is the first already
	h.must(204, "op", "POST", "/own-pages/1/move", obj{"up": false}, nil)
	if got := menu("op"); got != "rules fees chinese staff" {
		t.Errorf("after moving: %s", got)
	}
	h.must(404, "op", "POST", "/own-pages/77/move", obj{"up": true}, nil)

	// Search finds them by title and text, in either language, for those who may read them.
	for q, want := range map[string]map[string]string{"rules": {"view": "rules", "op": "rules"}, "阅读": {"view": "rules"}, "收费": {"mgr": "chinese"}, "text staff": {"mgr": "", "op": "staff"}, "about board": {"view": "", "mgr": "board"}} {
		for user, slug := range want {
			var out struct{ Groups []searchGroup }
			h.must(200, user, "GET", "/search?q="+strings.ReplaceAll(q, " ", "+"), nil, &out)
			got := ""
			for _, g := range out.Groups {
				if g.Type == "page" {
					for _, x := range g.Items {
						got += x.Slug
						if x.Title == "" {
							t.Errorf("%s has no title", x.Slug)
						}
					}
				}
			}
			if got != slug {
				t.Errorf("%s finds %q for %q, want %q", user, got, q, slug)
			}
		}
	}

	// Pictures belong to their page and are as closed as it is.
	var f PageFile
	shot := picture(4, 4, 0, color.Black)
	if c := h.upload("op", "/own-pages/2/files", `C:\My plan (1).PNG`, shot, nil, &f); c != 201 || f.Name != "My-plan--1.png" {
		t.Fatalf("%d %+v", c, f)
	}
	for user, want := range map[string]int{"": 404, "view": 200, "op": 200} {
		if w := h.get(user, "/pages/rules/files/My-plan--1.png"); w.Code != want || want == 200 && (w.Body.String() != shot || w.Header().Get("Content-Type") != "image/png" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") || !strings.HasPrefix(w.Header().Get("Cache-Control"), "private")) {
			t.Errorf("the picture as %q: %d %v", user, w.Code, w.Header())
		}
	}
	if c := h.get("view", "/pages/fees/files/My-plan--1.png").Code; c != 404 {
		t.Errorf("the picture on another page: %d", c)
	}
	var bad failure
	if c := h.upload("op", "/own-pages/2/files", "my-Plan--1.png", shot, nil, &bad); c != 422 || bad.Error.Fields["file"] != "taken" {
		t.Errorf("the same name: %d %+v", c, bad)
	}
	for _, content := range []string{"<svg xmlns='http://www.w3.org/2000/svg'/>", "<html>", "%PDF-1.4"} {
		if c := h.upload("op", "/own-pages/2/files", "x.png", content, nil, &bad); c != 422 || bad.Error.Fields["file"] != "picture" {
			t.Errorf("%s: %d %+v", content, c, bad)
		}
	}
	for _, user := range []string{"view", "mgr"} {
		h.must(403, user, "GET", "/own-pages", nil, nil)
		if c := h.upload(user, "/own-pages/2/files", "a.png", shot, nil, nil); c != 403 {
			t.Errorf("%s adds a picture: %d", user, c)
		}
	}
	files := func() int { list, _ := os.ReadDir(h.pageDir()); return len(list) }
	h.upload("op", "/own-pages/2/files", "b.png", shot, nil, &f)
	if n := files(); n != 2 {
		t.Errorf("%d files", n)
	}
	h.must(404, "op", "DELETE", fmt.Sprintf("/own-pages/1/files/%d", f.ID), nil, nil)
	h.must(204, "op", "DELETE", fmt.Sprintf("/own-pages/2/files/%d", f.ID), nil, nil)
	if n := files(); n != 1 {
		t.Errorf("%d files after deleting one of two", n)
	}
	h.must(204, "op", "DELETE", "/own-pages/2", nil, nil)
	if n := files(); n != 0 || h.get("op", "/pages/rules").Code != 404 {
		t.Errorf("%d files after deleting the page", n)
	}
	// The next one does not get its number: a form may still be open.
	if h.must(200, "op", "POST", "/own-pages", page("next", "public", nil), &made); made.ID != 6 {
		t.Errorf("number %d", made.ID)
	}
}

// A session that still owes a code reads what visitors read, and an operator who
// acts as a member what the member reads.
func TestOwnPagesForHalfASession(t *testing.T) {
	h := contentLab(t)
	for _, role := range []string{"public", "viewer", "manager", "operator"} {
		h.must(200, "op", "POST", "/own-pages", obj{"slug": "for-" + role, "titleEn": "Zebra " + role, "bodyEn": "Text", "minRole": role, "inMenu": true}, nil)
	}
	for id := 1; id <= 4; id++ {
		if c := h.upload("op", fmt.Sprintf("/own-pages/%d/files", id), "a.png", picture(4, 4, 0, color.Black), nil, nil); c != 201 {
			t.Fatal(c)
		}
	}
	reads := func(want string) {
		t.Helper()
		var menu struct{ Items []struct{ Slug string } }
		h.must(200, "view", "GET", "/pages", nil, &menu)
		var listed, open, seen, found []string
		for _, x := range menu.Items {
			listed = append(listed, x.Slug)
		}
		for _, role := range []string{"public", "viewer", "manager", "operator"} {
			if h.get("view", "/pages/for-"+role).Code == 200 {
				open = append(open, "for-"+role)
			}
			if h.get("view", "/pages/for-"+role+"/files/a.png").Code == 200 {
				seen = append(seen, "for-"+role)
			}
		}
		if h.get("view", "/search?q=zebra").Code == 200 {
			found = h.hits("view", "zebra")
		}
		if got := fmt.Sprint(listed, open, seen, len(found)); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
	reads("[for-public for-viewer] [for-public for-viewer] [for-public for-viewer] 2")
	h.exec(`UPDATE sessions SET actor_id = 1 WHERE user_id = 3`)
	reads("[for-public for-viewer] [for-public for-viewer] [for-public for-viewer] 2")
	h.exec(`UPDATE sessions SET actor_id = NULL, second_factor = 0; INSERT INTO totp (user_id, secret_enc, enabled) VALUES (3, 'x', 1)`)
	reads("[for-public] [for-public] [for-public] 0")
}

// As long as nobody has written a page "support", it shows the contacts from
// the settings.
func TestSupportPage(t *testing.T) {
	h := contentLab(t)
	type answer struct {
		ID      int64
		BodyEn  string
		Contact *PageContact
	}
	menu := func(user string) bool {
		var out struct{ Support bool }
		h.must(200, user, "GET", "/pages", nil, &out)
		return out.Support
	}
	if menu("") {
		t.Error("a page without a single contact is linked")
	}
	h.must(200, "op", "PUT", "/settings", obj{"changes": obj{"exchange.supportEmail": "noc@ix.example.net", "exchange.billingPhone": "+353 1 555"}}, nil)
	for user, want := range map[string]bool{"": true, "view": true, "mgr": true, "op": false} {
		var a answer
		h.must(200, user, "GET", "/pages/support", nil, &a)
		if a.Contact == nil || a.Contact.SupportEmail != "noc@ix.example.net" || a.Contact.BillingPhone != "+353 1 555" || menu(user) != want {
			t.Errorf("as %q: %+v, linked %v", user, a.Contact, menu(user))
		}
	}
	h.must(200, "op", "POST", "/own-pages", obj{"slug": "support", "titleEn": "Support", "bodyEn": "Call us", "minRole": "viewer", "inMenu": true}, nil)
	var a answer
	if h.must(200, "view", "GET", "/pages/support", nil, &a); a.Contact != nil || a.BodyEn != "Call us" || a.ID != 0 || menu("view") {
		t.Errorf("the page of its own: %+v", a)
	}
	// To those who may not read it, it looks like none: the contacts stay.
	if h.must(200, "", "GET", "/pages/support", nil, &a); a.Contact == nil || a.BodyEn != "" || !menu("") {
		t.Errorf("above the role of a visitor: %+v", a)
	}
	h.must(200, "op", "PUT", "/own-pages/1", obj{"slug": "support", "titleEn": "Support", "bodyEn": "Call us", "minRole": "public", "inMenu": true}, nil)
	if h.must(200, "", "GET", "/pages/support", nil, &a); a.Contact != nil || a.BodyEn != "Call us" || menu("") {
		t.Errorf("open to visitors: %+v", a)
	}
}

func TestOldAddressesOfPages(t *testing.T) {
	h := contentLab(t)
	for old, want := range map[string]string{"/public-content/support": "/pages/support", "/static/support": "/pages/support", "/content/1/Switches": "/pages/switches", "/content/0/port-security.html": "/pages/port-securityhtml"} {
		w := h.get("", old)
		if w.Code != http.StatusFound || w.Header().Get("Location") != want {
			t.Errorf("%s: %d to %q, want %q", old, w.Code, w.Header().Get("Location"), want)
		}
	}
}

func TestOldAddressOfTheLogo(t *testing.T) {
	h := contentLab(t)
	for _, c := range [][3]string{{"", "/customer-logo/manage/3", "/portal/company"}, {"view", "/customer-logo/manage/3", "/portal/company"}, {"op", "/customer-logo/manage/3", "/members/3"}, {"op", "/customer-logo/manage", "/members"}} {
		if w := h.get(c[0], c[1]); w.Code != http.StatusFound || w.Header().Get("Location") != c[2] {
			t.Errorf("%s as %q: %d to %q, want %q", c[1], c[0], w.Code, w.Header().Get("Location"), c[2])
		}
	}
}

// Websites read these fields, in the order of the names.
func TestMembersForAWebsite(t *testing.T) {
	h := contentLab(t)
	h.exec(`DELETE FROM members WHERE id = 5; DELETE FROM members WHERE id = 4; UPDATE members SET website = 'https://example.net', joined_on = '2020-02-03', peering_policy = 'selective' WHERE id = 2; UPDATE members SET name = 'aardvark', status = 'suspended' WHERE id = 3;
		UPDATE members SET name = 'AMICI & Co', kind = 'associate', asn = 64999 WHERE id = 6;
		INSERT INTO members (id,name,short_name,display_name,kind,left_on) VALUES (7,'Gone','gone','Gone','full','2020-01-01'); INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (10,'Zeta','zeta','Zeta','probono',64512)`)
	h.exec(`INSERT INTO ports (id,member_id) VALUES (1,2),(2,2),(3,2),(4,1),(5,1); INSERT INTO port_links (id,port_id,switch_port_id,state,speed_mbps) VALUES (1,1,101,'connected',10000),(2,2,102,'connected',100000),(3,2,103,'awaitingxconnect',100000),(4,3,104,'disabled',NULL),(5,4,105,'connected',400000),(6,5,205,'connected',400000);
		INSERT INTO core_bundles (id,kind,description,graph_title) VALUES (1,'ecmp','core','core'); INSERT INTO core_links (id,bundle_id,link_a_id,link_b_id) VALUES (1,1,5,6);
		INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv6_enabled,rs_client) SELECT 1,1,1,1,id,0,1 FROM ip_addresses WHERE address = '192.0.2.10'`)
	h.exec(`INSERT INTO member_logos (member_id, storage_key, sha256, original_name, width, height, uploaded_at) VALUES (2,'0beec7.png','x','a.png',10,80,'2020-01-01T00:00:00Z')`)
	want := `{"6":{"type":"Associate","corpwww":"","name":"AMICI \u0026 Co","numberofports":0,"joined":"","ports":"","logo":false},` +
		`"2":{"type":"Full","corpwww":"https://example.net","name":"Example Net","numberofports":4,"joined":"2020-02-03","ports":"10 Gbps + 2*100 Gbps + 10 Gbps","logo":"https://ix.example.net/logos/0/b/0beec7.png","autsys":64500,"peeringpolicy":"selective","routeserver":"Yes","ipv4":"Yes","ipv6":"No"},` +
		`"1":{"type":"Internal","corpwww":"","name":"Test IX","numberofports":0,"joined":"","ports":"","logo":false,"autsys":65500,"peeringpolicy":"open","routeserver":"No","ipv4":"No","ipv6":"No"},` +
		`"10":{"type":"Pro-bono","corpwww":"","name":"Zeta","numberofports":0,"joined":"","ports":"","logo":false,"autsys":64512,"peeringpolicy":"open","routeserver":"No","ipv4":"No","ipv6":"No"}}` + "\n"
	for _, path := range []string{"/v4/public/content/members/0/list.json", "/content/members/0/list.json"} {
		w := h.get("", path)
		if got := regexp.MustCompile(`"joined":"2\d{3}-\d\d-\d\d"`).ReplaceAllStringFunc(w.Body.String(), func(s string) string {
			if strings.Contains(s, "2020-02-03") {
				return s
			}
			return `"joined":""`
		}); w.Code != 200 || got != want || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Errorf("%s: %d %v\n%s\nwant\n%s", path, w.Code, w.Header(), got, want)
		}
	}
	h.must(200, "op", "PUT", "/settings", obj{"changes": obj{"members.publicDirectory": false}}, nil)
	for _, user := range []string{"", "op"} {
		if c := h.get(user, "/v4/public/content/members/0/list.json").Code; c != 404 {
			t.Errorf("with a private directory, as %q: %d", user, c)
		}
	}
	for speed, want := range map[int64]string{100: "100 Mbps", 1000: "1 Gbps", 2500: "2.5 Gbps", 400000: "400 Gbps", 1600000: "1.6 Tbps"} {
		if got := websiteSpeed(speed); got != want {
			t.Errorf("%d: %s", speed, got)
		}
	}
}
