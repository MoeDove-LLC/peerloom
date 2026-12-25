package api

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"peerloom/internal/jobs"
)

type homeReply struct {
	Groups []queueGroup
	Setup  struct {
		Ready bool
		Steps []setupStep
	}
}

// What a device, a registry or a mail server answered is raw text. The queue
// sends the code of the cause beside it, so that the page can say what it
// means.
func TestQueueSaysTheCause(t *testing.T) {
	h := platformHarness(t)
	const raw = "error reading from socket: read udp 127.0.0.1:38160->127.0.0.1:21999: recvfrom: connection refused"
	h.exec(`UPDATE switches SET last_poll_error = ? WHERE id = 1`, "refused: "+raw)
	h.exec(`UPDATE switches SET last_poll_error = 'something else entirely' WHERE id = 2;
		INSERT INTO irr_runs (member_id,family,kind,attempted_at,error,detail) VALUES (2,4,'prefix','2024-01-01T00:00:00Z','tool_missing','bgpq4 was not found');
		INSERT INTO outbox_mails (id,message_id,kind,subject,created_at) VALUES (1,'m1','note','A note','2024-01-01T00:00:00Z');
		INSERT INTO outbox_recipients (mail_id,address,status,reason,error,next_attempt_at,give_up_at,finished_at) VALUES (1,'a@example.net','failed','refused','550 no such user','','','2024-01-01T00:00:00Z')`)
	h.exec(`INSERT INTO jobs (name,every_seconds,next_run_at,status,message,finished_at) VALUES ('switch-poll',7200,strftime('%Y-%m-%dT%H:%M:%SZ','now','+1 hour'),'failed',?,'2024-01-01T00:00:00Z'),
		('old-job',7200,strftime('%Y-%m-%dT%H:%M:%SZ','now','+1 hour'),'failed','no route','2024-01-01T00:00:00Z')`, jobs.Say("no_switch_answered", "asked", 2))
	var q homeReply
	h.call("op", "GET", "/home/queue", nil, &q)
	g := map[string][]QueueItem{}
	for _, x := range q.Groups {
		g[x.Kind] = x.Items
	}
	if x := g["switch_unreachable"]; len(x) != 2 || x[0].Code != "refused" || x[0].Raw != raw || !slices.Equal(x[0].Detail, []string{"North House"}) || x[1].Code != "" || x[1].Raw != "something else entirely" {
		t.Errorf("switches: %+v", x)
	}
	if x := g["irr_missing"]; len(x) != 2 || x[0].Code != "tool_missing" || x[0].Raw != "bgpq4 was not found" || !slices.Equal(x[0].Detail, []string{"IPv4"}) || x[1].Code != "" || x[1].Raw != "" {
		t.Errorf("registries: %+v", x)
	}
	if x := g["mail_failed"]; len(x) != 1 || x[0].Reason != "refused" || x[0].Raw != "550 no such user" || !slices.Equal(x[0].Detail, []string{"a@example.net"}) {
		t.Errorf("mail: %+v", x)
	}
	if x := g["job_failed"]; len(x) != 2 || x[0].Raw != "no route" || x[0].Result != nil || x[1].Result == nil || x[1].Result.Code != "no_switch_answered" || x[1].Result.Counts[0] != (jobs.Count{Name: "asked", N: 2}) || x[1].Raw != "" || len(x[1].Detail) != 0 {
		t.Errorf("jobs: %+v", x)
	}
}

// A new exchange gets a list of what to set up, in the order in which one
// thing builds on the other. It ticks itself off, and "all in order" is never
// said about an exchange that cannot connect anybody yet.
func TestSetupList(t *testing.T) {
	h := platformHarness(t)
	h.exec(`DELETE FROM learned_macs; DELETE FROM port_macs; DELETE FROM port_vlans; DELETE FROM port_links; DELETE FROM ports; DELETE FROM patch_ports; DELETE FROM patch_panels; DELETE FROM routers; DELETE FROM ip_addresses; DELETE FROM subnets; DELETE FROM vlans;
		DELETE FROM switch_ports; DELETE FROM switches; DELETE FROM racks; DELETE FROM facilities; DELETE FROM infrastructures; UPDATE members SET kind = 'internal'`)
	look := func() (open []string, ready bool) {
		t.Helper()
		var q homeReply
		if c := h.call("op", "GET", "/home/queue", nil, &q); c != 200 {
			t.Fatal(c)
		}
		for _, s := range q.Setup.Steps {
			if !s.Done {
				open = append(open, s.Step)
			}
		}
		return open, q.Setup.Ready
	}
	left := []string{"exchange", "mail", "facility", "rack", "infrastructure", "switch", "panel", "vlan", "irr", "router", "member", "port"}
	if open, ready := look(); !slices.Equal(open, left) || ready {
		t.Fatalf("empty: %v %v", open, ready)
	}
	for _, x := range []struct{ step, query string }{
		{"facility", `INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North House','nh','NH')`},
		{"rack", `INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R 01')`},
		{"infrastructure", `INSERT INTO infrastructures (id,name,short_name) VALUES (1,'LAN One','one')`},
		{"switch", `INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'swi1','swi1.example.net')`},
		{"", `INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'Peering LAN',10,'peering')`}, // nobody can get an address yet
		{"vlan", `INSERT INTO subnets (vlan_id,family,prefix) VALUES (1,4,'198.51.100.0/24')`},
		{"", `INSERT INTO ports (id,member_id) VALUES (1,1)`}, // of the exchange itself
		{"member", `UPDATE members SET kind = 'full' WHERE id = 2`},
		{"port", `INSERT INTO ports (id,member_id) VALUES (2,2)`},
	} {
		h.exec(x.query)
		left = slices.DeleteFunc(left, func(s string) bool { return s == x.step })
		if open, ready := look(); !slices.Equal(open, left) || ready != (x.step == "port") {
			t.Errorf("after %q: %v %v", x.step, open, ready)
		}
	}
	// What is left can be put off for good, but only once the exchange works.
	hide := func(on bool) {
		t.Helper()
		if c := h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"queue.setupList": on}, "versions": map[string]int64{"queue": h.version("queue")}}, nil); c != 200 {
			t.Fatal(c)
		}
	}
	hide(false)
	if open, ready := look(); len(open) != 0 || !ready {
		t.Errorf("hidden: %v %v", open, ready)
	}
	h.exec(`DELETE FROM ports WHERE id = 2`)
	if open, ready := look(); !slices.Contains(open, "port") || ready {
		t.Errorf("no port again: %v %v", open, ready)
	}
	h.exec(`INSERT INTO ports (id,member_id) VALUES (3,2)`)
	hide(true)
	// The first step waits for the time zone as well. UTC is as good as any other, once somebody has said so.
	for i, change := range []map[string]any{{"exchange.supportEmail": "noc@example.net"}, {"exchange.timeZone": "UTC"}} {
		if c := h.call("op", "PUT", "/settings", map[string]any{"changes": change, "versions": map[string]int64{"exchange": h.version("exchange")}}, nil); c != 200 {
			t.Fatal(c)
		}
		if open, _ := look(); !slices.Equal(open, [][]string{{"exchange", "mail", "panel", "irr", "router"}, {"mail", "panel", "irr", "router"}}[i]) {
			t.Errorf("with %v: %v", change, open)
		}
	}
}

func (h *harness) version(section string) (n int64) {
	h.t.Helper()
	n, err := settingVersion(h.t.Context(), h.DB, section)
	if err != nil {
		h.t.Fatal(err)
	}
	return n
}

// A port that waits is something else than a cross-connect on its way: without
// a record of one, the page of cross-connects would be empty.
func TestMemberTasksNameThePort(t *testing.T) {
	h := platformHarness(t)
	type task struct {
		Kind, Place string
		Count       int
		PortID      int64
	}
	look := func() []task {
		t.Helper()
		var r struct{ Tasks []task }
		h.call("mgr", "GET", "/home/member", nil, &r)
		return slices.DeleteFunc(r.Tasks, func(x task) bool { return !strings.Contains(x.Kind, "port") && x.Kind != "cross_connect" })
	}
	h.exec(`UPDATE port_links SET state = 'awaitingxconnect' WHERE id = 1`)
	if got := look(); len(got) != 1 || got[0] != (task{"port_waiting", "swi1 Ethernet12", 0, 1}) {
		t.Errorf("no record of a cross-connect: %+v", got)
	}
	// The record for this very port, or one that names no switch port.
	h.exec(`UPDATE patch_ports SET state = 'awaiting_xconnect' WHERE id = 42`)
	if got := look(); len(got) != 1 || got[0] != (task{"cross_connect", "", 1, 0}) {
		t.Errorf("a record without a switch port: %+v", got)
	}
	h.exec(`UPDATE patch_ports SET switch_port_id = 4 WHERE id = 42`)
	if got := look(); len(got) != 2 || got[0].Kind != "port_waiting" || got[1].Kind != "cross_connect" {
		t.Errorf("a record for another switch port: %+v", got)
	}
	h.exec(`UPDATE patch_ports SET switch_port_id = 1 WHERE id = 42`)
	if got := look(); len(got) != 1 || got[0].Kind != "cross_connect" {
		t.Errorf("a record for this switch port: %+v", got)
	}
	h.exec(`UPDATE patch_ports SET state = 'connected', switch_port_id = NULL WHERE id = 42; UPDATE port_links SET state = 'quarantine' WHERE id = 1`)
	if got := look(); len(got) != 1 || got[0] != (task{"port_quarantine", "swi1 Ethernet12", 1, 1}) {
		t.Errorf("one in quarantine: %+v", got)
	}
}

// Only what a member orders itself is something to do for it. An associate has
// no contact of a NOC, neither in the directory nor on its own page.
func TestMemberTasksAreItsOwn(t *testing.T) {
	h := platformHarness(t)
	look := func() (out []string) {
		t.Helper()
		var r struct {
			Tasks []struct {
				Kind  string
				Count int
			}
		}
		h.call("mgr", "GET", "/home/member", nil, &r)
		for _, x := range r.Tasks {
			if strings.HasPrefix(x.Kind, "cross_connect") || x.Kind == "noc_contact" {
				out = append(out, fmt.Sprint(x.Kind, " ", x.Count))
			}
		}
		return out
	}
	h.exec(`UPDATE patch_ports SET state = 'awaiting_xconnect' WHERE id = 42`)
	if got := look(); !slices.Equal(got, []string{"noc_contact 0", "cross_connect 1"}) {
		t.Errorf("nobody is on record: %q", got)
	}
	h.exec(`UPDATE patch_ports SET owned_by = 'ixp' WHERE id = 42; UPDATE members SET kind = 'associate' WHERE id = 2`)
	if got := look(); !slices.Equal(got, []string{"cross_connect_exchange 1"}) {
		t.Errorf("the exchange orders: %q", got)
	}
	h.exec(`INSERT INTO patch_ports (panel_id,number,state,member_id,owned_by) VALUES (1,3,'awaiting_xconnect',2,'member'),(1,4,'awaiting_xconnect',2,NULL),(1,5,'awaiting_xconnect',2,'provider'),(1,6,'awaiting_xconnect',2,'facility'),(1,7,'awaiting_xconnect',2,'other')`)
	if got := look(); !slices.Equal(got, []string{"cross_connect 2", "cross_connect_exchange 1", "cross_connect_else 3"}) {
		t.Errorf("everybody orders one: %q", got)
	}
}

// The page asks for the reader's own days, which begin at another hour than
// those of the server.
func TestAuditTimes(t *testing.T) {
	h := platformHarness(t)
	h.exec(`INSERT INTO audit_log (at,action,entity,summary) VALUES ('2026-12-23T17:00:00Z','create','port','one'), ('2026-12-24T15:59:59Z','create','port','two'), ('2026-12-24T16:00:00Z','create','port','three')`)
	for q, want := range map[string]string{
		"from=2026-12-23T16:00:00Z&to=2026-12-24T16:00:00Z":                   "one two", // 24 December in Shanghai
		"from=2026-12-24T00:00:00%2B08:00&to=2026-12-25T00:00:00.000%2B08:00": "one two",
		"from=2026-12-24T16:00:00.000Z":                                       "three",
		"from=2026-12-24&to=2026-12-24":                                       "two three", // whole days in UTC, as before
	} {
		var p struct{ Items []AuditEntry }
		if c := h.call("op", "GET", "/audit?sort=at&"+q, nil, &p); c != 200 {
			t.Fatal(q, c)
		}
		got := []string{}
		for _, e := range p.Items {
			got = append(got, e.Summary)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %v, want %s", q, got, want)
		}
	}
	var bad failure
	if c := h.call("op", "GET", "/audit?from=2026-12-24T25:00:00Z", nil, &bad); c != 422 || bad.Error.Fields["from"] != "date" {
		t.Errorf("no time: %d %+v", c, bad)
	}
}

// The form says which names are used as long as its fields are empty.
func TestSettingsSayTheFallback(t *testing.T) {
	h := platformHarness(t)
	var r struct{ Fallbacks map[string]string }
	h.call("op", "GET", "/settings", nil, &r)
	if r.Fallbacks["exchange.siteName"] == "" || r.Fallbacks["exchange.legalName"] == "" {
		t.Errorf("fallbacks: %+v", r)
	}
}
