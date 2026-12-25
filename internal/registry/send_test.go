package registry

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"peerloom/internal/mail"
	"peerloom/internal/outbox"
)

const setX = `{"objects":{"object":[{"attributes":{"attribute":[{"name":"as-set","value":"AS-SET-IX"}]}}]}}`

func said(status int, body string) *http.Response {
	w := httptest.NewRecorder()
	w.WriteHeader(status)
	io.WriteString(w, body)
	return w.Result()
}

func ripeLab(t *testing.T, o Object, answer tripper) (*Service, int64) {
	t.Helper()
	d, s := lab(t)
	s.with(t, "registry", `{"ripe":true,"ripeKeyEnc":"`+s.Box.Seal("settings:registry:ripeKey", "a2V5")+`"}`)
	s.HTTP = answer
	return s, add(t, d, o)
}

func (s *Service) seen(t *testing.T, id int64) State {
	t.Helper()
	v, err := s.Look(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Two people, or one with two clicks, send an object once.
func TestSentOnce(t *testing.T) {
	var mu sync.Mutex
	asked := 0
	s, id := ripeLab(t, Object{Type: "as-set", Name: "AS-SET-IX", Channel: "ripe", Members: "connected"}, func(*http.Request) (*http.Response, error) {
		mu.Lock()
		asked++
		mu.Unlock()
		time.Sleep(200 * time.Millisecond)
		return said(200, setX), nil
	})
	seen := s.seen(t, id).Hash()
	var both sync.WaitGroup
	for range 2 {
		both.Go(func() { s.Send(t.Context(), id, Order{Way: "person", Seen: seen}) })
	}
	both.Wait()
	if _, err := s.Send(t.Context(), id, Order{Way: "person", Seen: seen}); trouble(err) != "registry_moved" {
		t.Errorf("a page from before it was sent: %v", err)
	}
	if asked != 1 {
		t.Errorf("sent %d times", asked)
	}
}

// Somebody closes the page while the registry thinks. What came of it is on record.
func TestClosedPage(t *testing.T) {
	ctx, close := context.WithCancel(t.Context())
	s, id := ripeLab(t, Object{Type: "as-set", Name: "AS-SET-IX", Channel: "ripe", Members: "connected"}, func(r *http.Request) (*http.Response, error) {
		close()
		time.Sleep(50 * time.Millisecond)
		return said(200, setX), r.Context().Err()
	})
	logged := false
	s.Send(ctx, id, Order{Way: "person", Log: func(ctx context.Context, _ *sql.Tx, _ Sent) error { logged = true; return ctx.Err() }})
	if v := s.seen(t, id); v.Accepted == nil || v.Changed || !logged {
		t.Errorf("%+v", v.Sends)
	}
}

// After an answer that said nothing, the registry may have the text or not. An
// older one that comes back has to go out again.
func TestUnclearAnswer(t *testing.T) {
	fail := false
	s, id := ripeLab(t, Object{Type: "as-set", Name: "AS-SET-IX", Channel: "ripe", Members: "connected", Automatic: true}, func(*http.Request) (*http.Response, error) {
		if fail {
			return nil, errors.New("timed out")
		}
		return said(200, setX), nil
	})
	s.Send(t.Context(), id, Order{Way: "person"})
	fail = true
	s.DB.Exec(`UPDATE members SET as_set_v4 = 'AS-WRONG' WHERE id = 2`)
	s.RunDaily(t.Context())
	fail = false
	s.DB.Exec(`UPDATE members SET as_set_v4 = 'AS-EXAMPLE' WHERE id = 2`)
	if v := s.seen(t, id); !v.Changed {
		t.Error("counts as up to date")
	}
	if run, err := s.RunDaily(t.Context()); err != nil || run.Sent != 1 {
		t.Errorf("%+v %v", run, err)
	}
	if v := s.seen(t, id); v.Changed {
		t.Error("still counts as changed")
	}
}

// By mail, an older text must never arrive after a newer one.
func TestOlderMailStaysHere(t *testing.T) {
	d, s := lab(t)
	box, now := &mail.Recorder{}, time.Now()
	s.Post = &outbox.Queue{DB: d, Box: s.Box, Sender: box, Now: func() time.Time { return now }}
	s.with(t, "registry", `{"mailTo":"auto@registry.example","passwordEnc":"`+s.Box.Seal("settings:registry:password", "hush-hush-hush")+`"}`)
	id := add(t, d, Object{Type: "as-set", Name: "AS-SET-IX", Channel: "mail", Source: "RADB", Members: "connected"})
	for _, permanent := range []bool{true, false} {
		d.Exec(`UPDATE members SET as_set_v4 = 'AS-OLDER' WHERE id = 2`)
		box.Fail(&mail.Refusal{Permanent: permanent, Err: errors.New("not now, and not password: hush-hush-hush either")})
		x, err := s.Send(t.Context(), id, Order{Way: "person", Wait: 5 * time.Second})
		if err != nil || x.Result != map[bool]string{true: "failed", false: "waiting"}[permanent] {
			t.Fatalf("%+v %v", x, err)
		}
		if strings.Contains(x.Answer, "hush") {
			t.Errorf("the password came back: %s", x.Answer)
		}
		if !permanent { // the server puts it off again and again
			for range 8 {
				now = now.Add(31 * time.Minute)
				s.Post.Run(t.Context())
			}
		}
		older := x.MailID
		box.Fail(nil)
		d.Exec(`UPDATE members SET as_set_v4 = 'AS-NEWER' WHERE id = 2`)
		if x, err = s.Send(t.Context(), id, Order{Way: "person", Wait: 5 * time.Second}); err != nil || x.Result != "accepted" {
			t.Fatalf("%+v %v", x, err)
		}
		// Somebody presses "try again" in the list of outgoing mail, or time does it.
		tx, _ := d.Begin()
		var row int64
		tx.QueryRow(`SELECT id FROM outbox_recipients WHERE mail_id = ?`, older).Scan(&row)
		s.Post.Retry(t.Context(), tx, row)
		tx.Commit()
		now = now.Add(24 * time.Hour)
		s.Post.Run(t.Context())
		sent := box.Sent()
		if last := sent[len(sent)-1].Text; !strings.Contains(last, "AS-NEWER") {
			t.Errorf("permanent %v: the registry ends with\n%s", permanent, last)
		}
	}
}

// One object in trouble does not keep the others from going out.
func TestDailyGoesOn(t *testing.T) {
	s, id := ripeLab(t, Object{Type: "as-set", Name: "AS-SET-IX", Channel: "ripe", Members: "connected", Automatic: true}, func(*http.Request) (*http.Response, error) { return said(200, setX), nil })
	other := add(t, s.DB, Object{Type: "as-set", Name: "AS-SET-TWO", Channel: "ripe", Members: "connected", Automatic: true})
	s.Send(t.Context(), id, Order{Way: "person"})
	s.Send(t.Context(), other, Order{Way: "person"})
	s.DB.Exec(`UPDATE members SET as_set_v4 = 'AS-NEW' WHERE id = 2`)
	s.HTTP = tripper(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "IX") {
			// The records lose everybody while the first object is on its way.
			s.DB.Exec(`UPDATE port_links SET state = 'disabled'`)
		}
		return said(200, setX), nil
	})
	run, err := s.RunDaily(t.Context())
	if err != nil || run.Sent != 1 || len(run.Held) != 1 {
		t.Errorf("%+v %v", run, err)
	}
}

// A member that somebody typed is not written twice, and lines about IPv6 say so.
func TestTypedMembers(t *testing.T) {
	d, _ := lab(t)
	set := build(t, d, Object{Type: "as-set", Name: "AS-SET-IX", Channel: "ripe", Before: "members: as-example\nmembers: AS64999", Members: "rs"})
	if want := "as-set:         AS-SET-IX\nmembers:        as-example\nmembers:        AS64999\nmembers:        AS-MUENCH\nsource:         RIPE\n"; set.String() != want || set.Entries != 1 {
		t.Errorf("%d members\n%s", set.Entries, set)
	}
	number := build(t, d, Object{Type: "aut-num", Name: "AS64510", Channel: "ripe", Members: "rs6", Style: "simple", Announce: "ANY"})
	if want := "mp-import:      afi ipv6.unicast from AS64500 accept AS-EXAMPLE6 # Example source: EVIL"; number.Lines[1] != want || number.Lines[2] != "mp-export:      afi ipv6.unicast to AS64500 announce ANY" {
		t.Errorf("%s", number)
	}
}

func TestShrunk(t *testing.T) {
	for _, x := range []struct {
		before, now int
		want        bool
	}{{100, 80, false}, {100, 75, false}, {100, 74, true}, {8, 6, false}, {6, 4, true}, {4, 3, false}, {2, 1, false}, {5, 9, false}} {
		if shrunk(x.before, x.now) != x.want {
			t.Errorf("%d to %d", x.before, x.now)
		}
	}
}

// What a registry refuses in one name keeps the whole object from getting in.
func TestSetNames(t *testing.T) {
	for name, want := range map[string]string{"AS-EXAMPLE": "AS-EXAMPLE", "ripe::as65000:as-x": "AS65000:AS-X", "AS65000:AS-X:AS65001": "AS65000:AS-X:AS65001", "AS64500": "AS64500",
		"AS-EXAMPLE-": "", "AS-X_": "", "AS65000:AS-X-:AS-Y": "", "AS4294967296": "", "AS9999999999:AS-X": "", "AS-ANY": "", "AS-X\nmembers: AS-Y": "", "AS-X, AS-Y": "", "RS-X": ""} {
		if got, ok := setName(name); ok != (want != "") || ok && got != want {
			t.Errorf("%q: %q %v", name, got, ok)
		}
	}
}

// Lines that go on, and what is written into them, survive both ways.
func TestLongLines(t *testing.T) {
	got := attributes([]string{"mnt-by:         IX-MNT, # ours", "+               RIPE-NCC-END-MNT # theirs", "remarks:        one #1", "                and two", "descr:          plain"})
	for i, want := range []string{"IX-MNT, RIPE-NCC-END-MNT # ours theirs", "one #1 and two", "plain"} {
		if got[i].Value != want {
			t.Errorf("%q, not %q", got[i].Value, want)
		}
	}
	s := &Service{HTTP: tripper(func(r *http.Request) (*http.Response, error) {
		return said(200, `{"objects":{"object":[{"attributes":{"attribute":[{"name":"aut-num","value":"AS64999"},{"name":"remarks","value":"        Community    Meaning"},{"name":"remarks","value":"        0:peer       Not to this peer"},
			{"name":"mnt-by","value":"IX-MNT,\n                OTHER-MNT"},{"name":"source","value":"RIPE-NONAUTH # Filtered"}]}}]}}`), nil
	})}
	found, err := s.Fetch(t.Context(), Object{Type: "aut-num", Name: "AS64999", Channel: "ripe"})
	if err != nil {
		t.Fatal(err)
	}
	if before, _ := found.Parts(); before != "remarks:        Community    Meaning\nremarks:        0:peer       Not to this peer\nmnt-by:         IX-MNT, OTHER-MNT" {
		t.Errorf("taken over:\n%s", before)
	}
	if !found.Filtered || Changed(found.against(Text{Lines: []string{"aut-num: AS64999", "remarks: Community    Meaning", "remarks: 0:peer       Not to this peer", "mnt-by: IX-MNT,", "+ OTHER-MNT", "source: RIPE"}})) {
		t.Errorf("%+v", found)
	}
}
