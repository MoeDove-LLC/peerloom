package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"peerloom/internal/jobs"
)

// The marks for PeeringDB and MANRS follow what those say, once somebody has
// allowed the question, and keep their value when the answer is no good.
func TestMembersMarks(t *testing.T) {
	h := membersHarness(t)
	status, answer, asked := 200, "", []string{}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.String())
		w.WriteHeader(status)
		w.Write([]byte(answer))
	}))
	defer fake.Close()
	h.membersExec(`UPDATE members SET left_on = '2020-01-01', in_manrs = 1, in_peeringdb = 1 WHERE id = 3; UPDATE members SET in_manrs = 1 WHERE id = 2;
		INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (40,'Forty','forty','Forty','full',64540),(41,'Forty One','fortyone','Forty One','probono',64541)`)
	marks := func(column string) (s string) {
		t.Helper()
		if err := h.DB.QueryRow(`SELECT group_concat(id || ':' || in_` + column + ` || iif(` + column + `_checked_at IS NULL, '?', ''), ' ') FROM (SELECT * FROM members WHERE asn IS NOT NULL AND id IN (2,3,40,41) ORDER BY id)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	run := func(name string) string {
		for _, j := range h.Jobs() {
			if j.Name != name {
				continue
			}
			said, err := j.Run(t.Context())
			if err != nil {
				if p, ok := err.(*jobs.Problem); ok {
					return "failed " + p.Code
				}
				return "failed " + err.Error()
			}
			return said
		}
		t.Fatalf("there is no job %s", name)
		return ""
	}

	// Off, nothing is asked.
	if a, b := run("peeringdb-marks"), run("manrs-marks"); !strings.Contains(a, "peeringdb_marks_off") || !strings.Contains(b, "manrs_marks_off") || len(asked) > 0 {
		t.Fatalf("while off: %s %s, asked %v", a, b, asked)
	}
	h.membersExec(`INSERT INTO settings (key,value) VALUES ('peeringdb', json_object('enabled', json('true'), 'url', ?1 || '/api')), ('members', json_object('manrsCheck', json('true'), 'manrsUrl', ?1 || '/asns'))`, fake.URL)

	answer = `{"data":[{"asn":64500},{"asn":64540}]}`
	if said := run("peeringdb-marks"); !strings.Contains(said, `{"name":"listed","n":2}`) || !strings.Contains(said, `{"name":"asked","n":3}`) {
		t.Errorf("PeeringDB: %s", said)
	}
	if len(asked) != 1 || asked[0] != "/api/net?asn__in=64500%2C64540%2C64541&fields=asn" {
		t.Errorf("asked %v", asked)
	}
	if got := marks("peeringdb"); got != "2:1 3:1? 40:1 41:0" { // whoever has left is not asked about
		t.Errorf("marks: %s", got)
	}
	answer = `{"asns":[64541,"64500",1]}`
	if said := run("manrs-marks"); !strings.Contains(said, `{"name":"listed","n":2}`) || marks("manrs") != "2:1 3:1? 40:0 41:1" {
		t.Errorf("MANRS: %s %s", said, marks("manrs"))
	}
	for _, c := range []struct {
		status       int
		answer       string
		job, problem string
	}{{500, ``, "peeringdb-marks", "peeringdb_unread"}, {404, `<html>`, "peeringdb-marks", "peeringdb_unread"}, {404, `{}`, "peeringdb-marks", "peeringdb_unread"}, {200, `{}`, "peeringdb-marks", "peeringdb_unread"},
		{200, `{"asns":[]}`, "manrs-marks", "manrs_unread"}, {200, `<html>`, "manrs-marks", "manrs_unread"}, {404, `{"asns":[1]}`, "manrs-marks", "manrs_unread"}} {
		status, answer = c.status, c.answer
		if said := run(c.job); said != "failed "+c.problem {
			t.Errorf("%d %q: %s", c.status, c.answer, said)
		}
		if p, m := marks("peeringdb"), marks("manrs"); p != "2:1 3:1? 40:1 41:0" || m != "2:1 3:1? 40:0 41:1" {
			t.Errorf("%d %q changed the marks: %s and %s", c.status, c.answer, p, m)
		}
	}

	// Comparing one member settles its mark either way, and is no edit of it.
	status, answer = 200, `{"data":[{"id":9,"asn":64541,"name":"Forty One"}]}`
	var m Member
	h.call("op", "GET", "/members/41", nil, &m)
	if m.InPeeringDB || m.PeeringDBChecked == "" || !m.InMANRS || m.MANRSCheckedAt == "" {
		t.Errorf("member: %+v", m)
	}
	if c := h.call("op", "POST", "/members/41/peeringdb", nil, nil); c != 200 || marks("peeringdb") != "2:1 3:1? 40:1 41:1" {
		t.Errorf("compare: %d %s", c, marks("peeringdb"))
	}
	version := m.Version
	if h.call("op", "GET", "/members/41", nil, &m); m.Version != version {
		t.Error("the comparison counts as an edit of the member")
	}
	answer = `{"data":[]}`
	if c := h.call("op", "POST", "/members/41/peeringdb", nil, nil); c != 404 || marks("peeringdb") != "2:1 3:1? 40:1 41:0" {
		t.Errorf("compare without a result: %d %s", c, marks("peeringdb"))
	}
	status = 500
	if c := h.call("op", "POST", "/members/2/peeringdb", nil, nil); c != 502 || marks("peeringdb") != "2:1 3:1? 40:1 41:0" {
		t.Errorf("compare without an answer: %d %s", c, marks("peeringdb"))
	}
	status, answer = 404, `<html>` // the address is wrong
	if c := h.call("op", "POST", "/members/2/peeringdb", nil, nil); c != 502 || marks("peeringdb") != "2:1 3:1? 40:1 41:0" {
		t.Errorf("compare at a wrong address: %d %s", c, marks("peeringdb"))
	}
	if c := h.call("mgr", "POST", "/members/2/peeringdb", nil, nil); c != 403 {
		t.Errorf("compare as a manager: %d", c)
	}

	// Another AS number is another network.
	if c := h.call("op", "PATCH", "/members/40", map[string]any{"version": 1, "asn": 64599}, nil); c != 200 || marks("peeringdb") != "2:1 3:1? 40:0? 41:0" {
		t.Errorf("new AS number: %d %s", c, marks("peeringdb"))
	}
	if body := fmt.Sprint(marks("manrs")); body != "2:1 3:1? 40:0? 41:1" {
		t.Errorf("new AS number: %s", body)
	}

	// That everybody left at once is not believed. One or two may well have.
	status = 200
	for column, job := range map[string]string{"peeringdb": `{"data":[]}`, "manrs": `{"asns":[1,2]}`} {
		answer = job
		h.membersExec(`UPDATE members SET in_` + column + ` = 1 WHERE id IN (2,40,41)`)
		if said, now := run(column+"-marks"), marks(column); said != "failed "+column+"_nobody_found" || !strings.HasPrefix(now, "2:1 3:1? 40:1") {
			t.Errorf("all three gone from %s: %s %s", column, said, now)
		}
		h.membersExec(`UPDATE members SET in_` + column + ` = 0 WHERE id = 40`)
		if said, now := run(column+"-marks"), marks(column); !strings.Contains(said, `{"name":"gone","n":2}`) || now != "2:0 3:1? 40:0 41:0" {
			t.Errorf("both gone from %s: %s %s", column, said, now)
		}
	}
}
