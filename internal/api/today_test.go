package api

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// patchToday is the exchange's day while no time zone is set.
func patchToday() string { return time.Now().UTC().Format(time.DateOnly) }

// elsewhere puts the exchange where the date differs from Greenwich right now,
// and returns the days around today there.
func (h *patchHarness) elsewhere() (yesterday, today, tomorrow string) {
	h.t.Helper()
	zone := "Pacific/Kiritimati" // 14 hours ahead
	if time.Now().UTC().Hour() < 12 {
		zone = "Etc/GMT+12" // 12 hours behind
	}
	h.sql(`INSERT INTO settings (key,value) VALUES ('exchange', json_object('timeZone', ?))`, zone)
	z, err := time.LoadLocation(zone)
	if err != nil {
		h.t.Fatal(err)
	}
	now := time.Now().In(z)
	day := func(n int) string { return now.AddDate(0, 0, n).Format(time.DateOnly) }
	if day(0) == patchToday() {
		h.t.Fatal("the day does not differ")
	}
	return day(-1), day(0), day(1)
}

func TestEveryPageMeansTheSameDay(t *testing.T) {
	h := newPatchHarness(t)
	yesterday, today, tomorrow := h.elsewhere()
	var said struct{ Date, TimeZone string }
	h.want(200, "view", "GET", "/today", nil, &said)
	if said.Date != today || said.TimeZone == "" {
		t.Errorf("the interface is told %+v, not %s", said, today)
	}
	h.want(401, "", "GET", "/today", nil, nil)

	state := func(id int64) string {
		var m struct{ State string }
		h.want(200, "op", "GET", fmt.Sprintf("/members/%d", id), nil, &m)
		return m.State
	}
	leaves := func(id int64, day any) { h.t.Helper(); h.sql(`UPDATE members SET left_on = ? WHERE id = ?`, day, id) }

	// The last day is a day of membership, everywhere.
	leaves(2, today)
	h.panel("A", false)
	if s := state(2); s != "current" {
		t.Errorf("last day: %s", s)
	}
	h.want(200, "mgr", "GET", "/patch/mine", nil, nil)
	p := h.act(1, patchBody{"action": "allocate", "memberId": 2, "coloCircuitRef": "X1"})
	if *p.AssignedOn != today || p.Letter.IssuedOn != today || *p.StateChangedOn != today {
		t.Errorf("dates of an allocation: %s %+v %s", *p.AssignedOn, p.Letter, *p.StateChangedOn)
	}
	if d := h.get("op", "/patch/ports/1/letter").Header().Get("Content-Disposition"); !strings.Contains(d, today) {
		t.Errorf("letter: %s", d)
	}
	h.act(2, patchBody{"action": "allocate", "memberId": 2, "on": today})
	h.refused(422, "on", "date_future", "POST", "/patch/ports/3/actions", patchBody{"action": "allocate", "memberId": 2, "on": tomorrow})
	var choices struct{ Members []struct{ ID int64 } }
	listed := func() (found bool) {
		h.want(200, "op", "GET", "/patch/ports/3/choices", nil, &choices)
		for _, m := range choices.Members {
			found = found || m.ID == 2
		}
		return found
	}
	if !listed() {
		t.Error("a member on its last day is missing from the choices")
	}

	leaves(2, yesterday)
	if s := state(2); s != "left" {
		t.Errorf("the day after: %s", s)
	}
	if c := h.call("mgr", "GET", "/patch/mine", nil, nil); c != 401 {
		t.Errorf("the day after, a manager gets %d", c)
	}
	h.refused(422, "memberId", "member_left", "POST", "/patch/ports/3/actions", patchBody{"action": "allocate", "memberId": 2})
	if listed() {
		t.Error("a former member is still among the choices")
	}
	if hits := h.hits("op", "example"); !slices.Contains(hits, "member:Example Net:left") {
		t.Errorf("search: %v", hits)
	}

	leaves(2, tomorrow)
	if s := state(2); s != "leaving" {
		t.Errorf("a day before the last: %s", s)
	}
	h.sql(`UPDATE members SET joined_on = ? WHERE id = 3`, tomorrow)
	if s := state(3); s != "upcoming" {
		t.Errorf("a day before joining: %s", s)
	}
	h.sql(`UPDATE members SET joined_on = ? WHERE id = 3`, today)
	if s := state(3); s != "current" {
		t.Errorf("first day: %s", s)
	}
	// The queue on the home page.
	for day, want := range map[string]string{yesterday: "left", today: "leaving"} {
		leaves(2, day)
		var home struct{ Groups []queueGroup }
		h.want(200, "op", "GET", "/home/queue?kind=member_leaving", nil, &home)
		if len(home.Groups) != 1 || len(home.Groups[0].Items) != 1 || home.Groups[0].Items[0].Reason != want {
			t.Errorf("home page, leaving on %s: %+v", day, home)
		}
	}
}
