package identity

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLeaked(t *testing.T) {
	const password = "correct horse battery staple"
	var asked *http.Request
	answer, status := "", 200
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r
		if status == 302 {
			w.Header().Set("Location", "http://192.0.2.1/")
		}
		w.WriteHeader(status)
		fmt.Fprint(w, answer)
	}))
	defer s.Close()
	hash := sha1Hex(password)
	padding := strings.Repeat("0", 34) + "1:0\r\n"
	for _, c := range []struct {
		what, answer string
		status       int
		known, fails bool
	}{
		{"known", padding + hash[5:] + ":42\r\n", 200, true, false},
		{"lower case", strings.ToLower(hash[5:]) + ":1", 200, true, false},
		{"padding only", hash[5:] + ":0\r\n" + padding, 200, false, false},
		{"unknown", padding, 200, false, false},
		{"empty", "", 200, false, true},
		{"a web page", "<html>Sign in to the hotel network</html>", 200, false, true},
		{"busy", "", 429, false, true},
		{"moved", "", 302, false, true},
	} {
		answer, status = c.answer, c.status
		known, err := leaked(t.Context(), s.URL+"/range/", password)
		if known != c.known || (err != nil) != c.fails {
			t.Errorf("%s: %v %v", c.what, known, err)
		}
		if asked.URL.Path != "/range/"+hash[:5] || asked.Header.Get("Add-Padding") != "true" {
			t.Errorf("%s: asked for %s", c.what, asked.URL)
		}
		if err != nil && strings.Contains(err.Error(), hash[:5]) {
			t.Errorf("%s: the error tells about the password: %v", c.what, err)
		}
	}

	hang := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	defer slow.Close()
	defer close(hang)
	begin := time.Now()
	if known, err := leaked(t.Context(), slow.URL, password); known || err == nil || time.Since(begin) > 5*time.Second || strings.Contains(err.Error(), hash[:5]) {
		t.Errorf("slow service: %v %v after %s", known, err, time.Since(begin))
	}
}

func TestCheckPassword(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(old)
	const password = "correct horse battery staple"
	hash, calls, up := sha1Hex(password), 0, true
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; !up {
			w.WriteHeader(500)
		}
		fmt.Fprintf(w, "%s:7\r\n", hash[5:])
	}))
	defer s.Close()
	check := func(password, want string) {
		t.Helper()
		if got, err := f.CheckPassword(ctx, password, "maria", "m.k@example.net"); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", password, got, err, want)
		}
	}
	if _, err := f.DB.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('exchange', '{"siteName":"Harbour-IX","legalName":"Harbour Exchange Ltd"}', '')`); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"Harbour-IX 2026!", "harbour ix harbour ix", "HarbourExchange1", "peerloom-1234"} {
		check(p, "has_exchange")
	}
	check("the harbour at five in the morning", "") // a name in a long phrase is no harm
	check("maria likes tea", "has_name")
	check("zzzzzzzzzzzzzzzz", "too_simple")
	check("short", "too_short")
	check(password, "")
	if calls != 0 {
		t.Fatal("asked although it is switched off")
	}
	if _, err := f.DB.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('security', json_object('leakCheck', json('true'), 'leakUrl', ?), '')`, s.URL+"/"); err != nil {
		t.Fatal(err)
	}
	check("short", "too_short")
	if calls != 0 {
		t.Error("a password that is refused anyway need not be looked up")
	}
	check(password, "leaked")
	up = false
	check(password, "")
	if !strings.Contains(log.String(), "status 500") || strings.Contains(log.String(), hash[:5]) || strings.Contains(log.String(), "correct") {
		t.Errorf("log: %s", log.String())
	}
}

func TestSetupRule(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	token, p, err := f.try("ada", "correct horse")
	if err != nil || !p.Settled() {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := f.DB.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('security', '{"twoStepOperator":true}', '')`); err != nil {
		t.Fatal(err)
	}
	if p, err = f.Resolve(ctx, token); err != nil || !p.Setup || p.Pending || p.Settled() || p.CanSee(p.MemberID) {
		t.Errorf("open sessions follow at once: %+v %v", p, err)
	}
	var none *Principal
	if none.Settled() {
		t.Error("nobody is signed in")
	}
}
