package cloudflare_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"peerloom/internal/cloudflare"
	"peerloom/internal/cloudflare/cloudflaretest"
)

func client(s *cloudflaretest.Standin) *cloudflare.Client {
	return &cloudflare.Client{Token: cloudflaretest.Token, Via: s, Calls: 50}
}

func TestListsAreWholeOrFail(t *testing.T) {
	s := &cloudflaretest.Standin{Page: 100, Zones: []cloudflare.Zone{{ID: "z1", Name: "2.0.192.in-addr.arpa", Status: "active"}}}
	for i := range 250 {
		s.Add("z1", fmt.Sprintf("%d.2.0.192.in-addr.arpa", i), fmt.Sprintf("h%d.example.net", i), "")
	}
	got, err := client(s).Pointers(t.Context(), "z1")
	if err != nil || len(got) != 250 || got[249].Content != "h249.example.net" {
		t.Fatalf("%d records, %v", len(got), err)
	}
	if len(s.Calls) != 3 {
		t.Errorf("three pages took %v", s.Calls)
	}
	// An answer that ends in the middle is none, not a shorter list.
	s.Cut = 1
	if got, err := client(s).Pointers(t.Context(), "z1"); cloudflare.Code(err) != "unreadable" || got != nil {
		t.Errorf("a cut answer: %d records, %v", len(got), err)
	}
	if _, err := (&cloudflare.Client{Token: "another", Via: s, Calls: 50}).Zones(t.Context()); cloudflare.Code(err) != "denied" || !strings.Contains(err.Error(), "Invalid access token (9109)") {
		t.Errorf("a wrong token: %v", err)
	}
	if _, err := (&cloudflare.Client{Token: cloudflaretest.Token, Via: s, Calls: 2}).Pointers(t.Context(), "z1"); cloudflare.Code(err) != "spent" {
		t.Errorf("more requests than allowed: %v", err)
	}
	s.Down = true
	if _, err := client(s).Zones(t.Context()); cloudflare.Code(err) != "unreachable" {
		t.Errorf("no connection: %v", err)
	}
}

func TestPausesAreNamed(t *testing.T) {
	s := &cloudflaretest.Standin{Busy: 1, After: 90, Zones: []cloudflare.Zone{{ID: "z1", Name: "2.0.192.in-addr.arpa"}}}
	_, err := client(s).Zones(t.Context())
	if e, ok := err.(*cloudflare.Error); !ok || e.Code != "busy" || e.Retry != 90*time.Second {
		t.Errorf("%v", err)
	}
}

func TestChanges(t *testing.T) {
	s := &cloudflaretest.Standin{Zones: []cloudflare.Zone{{ID: "z1", Name: "2.0.192.in-addr.arpa"}, {ID: "z2", Name: "3.0.192.in-addr.arpa"}}, ReadOnly: []string{"z2"}, Most: 2}
	old := s.Add("z1", "1.2.0.192.in-addr.arpa", "old.example.net", "")
	c := client(s)
	post := func(n int, name string) cloudflare.Record {
		return cloudflare.Record{Type: "PTR", Name: fmt.Sprintf("%d.2.0.192.in-addr.arpa", n), Content: name, TTL: 1, Comment: "Peerloom"}
	}
	done, err := c.Change(t.Context(), "z1", cloudflare.Batch{Patches: []cloudflare.Record{{ID: old, Content: "new.example.net"}}, Posts: []cloudflare.Record{post(2, "two.example.net")}})
	if err != nil || len(done.Posts) != 1 || done.Posts[0].ID == "" || done.Patches[0].Content != "new.example.net" {
		t.Fatalf("%+v %v", done, err)
	}
	_, err = c.Change(t.Context(), "z1", cloudflare.Batch{Deletes: []cloudflare.Record{{ID: old}}, Posts: []cloudflare.Record{post(3, "a.example.net"), post(4, "b.example.net")}})
	if cloudflare.Code(err) != "full" {
		t.Errorf("a full zone: %v", err)
	}
	if got := s.Say("z1"); len(got) != 2 || got[0] != "1.2.0.192.in-addr.arpa new.example.net" {
		t.Errorf("half of a batch stayed: %v", got)
	}
	_, err = c.Change(t.Context(), "z1", cloudflare.Batch{Deletes: []cloudflare.Record{{ID: "nobody"}}})
	if e, ok := err.(*cloudflare.Error); !ok || !e.Gone {
		t.Errorf("a record that is gone: %v", err)
	}
	before := len(s.Batches)
	for zone, want := range map[string]bool{"z1": true, "z2": false} {
		if may, err := c.MayChange(t.Context(), zone); err != nil || may != want {
			t.Errorf("%s: may change %v, %v", zone, may, err)
		}
	}
	if b := s.Batches[before]; len(b.Deletes)+len(b.Patches)+len(b.Posts) > 0 {
		t.Errorf("the check changed something: %+v", b)
	}
	_, err = c.Change(t.Context(), "z1", cloudflare.Batch{Deletes: []cloudflare.Record{{ID: old}}, Posts: []cloudflare.Record{post(2, "two.example.net")}})
	if e, ok := err.(*cloudflare.Error); !ok || !e.Twin || e.Gone {
		t.Errorf("one that is there already: %v", err)
	}
	s.Lose = 1
	_, err = c.Change(t.Context(), "z1", cloudflare.Batch{Deletes: []cloudflare.Record{{ID: old}}})
	if e, ok := err.(*cloudflare.Error); !ok || !e.Unclear() || len(s.Say("z1")) != 1 {
		t.Errorf("a lost answer: %v", err)
	}
}
