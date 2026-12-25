package api

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The list, the page of a router, its filter and the work queue all go by one
// order of states. A state is only said when it is true, and what one router
// has to wait for is never blamed on another cause.
func TestRouterStatesAgree(t *testing.T) {
	h := portsLab(t)
	h.exec(`INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software,pair_id) VALUES (9,'rs2-v4',1,4,'server','RS2 v4','rs2','192.0.2.9','192.0.2.9',65500,'bird2',1)`)
	const fresh = `DELETE FROM router_configs; INSERT INTO router_configs (router_id,body_enc,fetched_at,applied_at) SELECT id, 'x', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z' FROM routers;
		UPDATE routers SET updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now'), update_started_at = NULL, last_error = NULL, last_error_stage = NULL, last_error_at = NULL, paused = 0, software = 'bird2';
		UPDATE routers SET kind = 'server', pair_id = NULL WHERE id IN (1, 9); UPDATE routers SET pair_id = 1 WHERE id = 9;`
	const lock = `UPDATE routers SET updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now','-2 hours'), update_started_at = strftime('%Y-%m-%dT%H:%M:%fZ','now','-1 hour') WHERE id = 1;`
	const report = lock + `UPDATE routers SET last_error = 'syntax error', last_error_stage = 'check', last_error_at = strftime('%Y-%m-%dT%H:%M:%fZ','now','-1 hour') WHERE id = 1;`
	const release = `UPDATE routers SET update_started_at = updated_at WHERE id = 1;`
	const pause = `UPDATE routers SET paused = 1, pause_reason = 'x' WHERE id = 1;`
	const imported = `UPDATE routers SET updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now','-30 hours'), update_started_at = NULL WHERE id = 1; DELETE FROM router_configs WHERE router_id = 1;`
	for name, x := range map[string]struct {
		change string
		states string // of the pair
		queue  string // kind, router, reason, code
		page   string // what the page of the second router says about the lock
	}{
		"all is well":           {``, "current current", "", ""},
		"reported, lock kept":   {report, "failed waiting", "router_failed RS1 v4  check", "rs1-v4"},
		"fetch failed":          {report + release, "failed current", "router_failed RS1 v4  check", ""},
		"next run after a fail": {report + `UPDATE routers SET update_started_at = strftime('%Y-%m-%dT%H:%M:%fZ','now','-1 minutes') WHERE id = 1;`, "updating waiting", "", "rs1-v4"},
		"never reported back":   {lock, "stuck waiting", "router_stuck RS1 v4  ", "rs1-v4"},
		"partner waits for long": {report + `UPDATE routers SET updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now','-26 hours'), update_started_at = NULL WHERE id = 9`, "failed waiting",
			"router_failed RS1 v4  check\nrouter_stale RS2 v4 waiting ", "rs1-v4"},
		"partner without a lock": {`UPDATE routers SET updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now','-26 hours'), update_started_at = NULL WHERE id = 9`, "current stale", "router_stale RS2 v4  ", ""},
		"paused, partner waits":  {report + pause, "paused waiting", "router_failed RS1 v4 paused check", "rs1-v4"},
		"paused in an update":    {lock + pause, "paused waiting", "router_stuck RS1 v4 paused ", "rs1-v4"},
		"paused, lock returned":  {report + release + pause, "paused current", "", ""},
		"paused both":            {report + pause + `UPDATE routers SET paused = 1 WHERE id = 9`, "paused paused", "", "rs1-v4"},
		"paused, no partner":     {report + pause + `UPDATE routers SET pair_id = NULL`, "paused current", "", ""},
		"imported":               {imported, "older current", "router_older RS1 v4  ", ""},
		// Looking at the configuration with a key leaves a row, but moves nothing.
		"imported and looked at": {imported + `INSERT INTO router_configs (router_id,body_enc,fetched_at) VALUES (1,'x','2026-01-01T00:00:00.000Z')`, "older current", "router_older RS1 v4  ", ""},
		"first run failed":       {imported + `UPDATE routers SET update_started_at = strftime('%Y-%m-%dT%H:%M:%fZ','now','-1 minutes'), last_error = 'x', last_error_stage = 'check', last_error_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE id = 1;`, "failed waiting", "router_failed RS1 v4  check", "rs1-v4"},
		"new":                    {`UPDATE routers SET updated_at = NULL, update_started_at = NULL WHERE id = 1; DELETE FROM router_configs WHERE router_id = 1`, "never current", "router_stale RS1 v4 never ", ""},
		"only listed":            {`UPDATE routers SET kind = 'other', updated_at = NULL, update_started_at = NULL WHERE id = 1`, "manual current", "", ""},
		"other software":         {report + `UPDATE routers SET software = 'frr' WHERE id = 1`, "manual waiting", "", "rs1-v4"},
		"other software, long": {report + `UPDATE routers SET software = 'frr' WHERE id = 1; UPDATE routers SET updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now','-26 hours'), update_started_at = NULL WHERE id = 9`, "manual waiting",
			"router_stale RS2 v4 waiting ", "rs1-v4"},
	} {
		h.exec(fresh + x.change)
		var one, two routingRouter
		h.must(200, "op", "GET", "/routers/1", nil, &one)
		h.must(200, "op", "GET", "/routers/9", nil, &two)
		if got := one.State + " " + two.State; got != x.states {
			t.Errorf("%s: %s, want %s", name, got, x.states)
		}
		if two.LockPair != x.page || two.LockPair != "" && (*two.LockPairID != 1 || one.LockPair != "rs2-v4") {
			t.Errorf("%s: the lock is with %q, the other side says %q", name, two.LockPair, one.LockPair)
		}
		for _, r := range []routingRouter{one, two} {
			var list Page[routingRouter]
			h.must(200, "op", "GET", "/routers?q=rs&state="+r.State, nil, &list)
			if !slices.ContainsFunc(list.Items, func(o routingRouter) bool { return o.ID == r.ID && o.State == r.State }) {
				t.Errorf("%s: %s is not in the list of those that are %s", name, r.Name, r.State)
			}
		}
		var q homeReply
		h.must(200, "op", "GET", "/home/queue", nil, &q)
		var lines []string
		for _, g := range q.Groups {
			for _, i := range g.Items {
				if strings.HasPrefix(g.Kind, "router_") {
					lines = append(lines, fmt.Sprintf("%s %s %s %s", g.Kind, i.Title, i.Reason, i.Code))
				}
				if g.Kind == "router_failed" && (i.Raw == "" || i.Since == "") {
					t.Errorf("%s: without the reason: %+v", name, i)
				}
			}
		}
		if got := strings.Join(lines, "\n"); got != x.queue {
			t.Errorf("%s: the queue says %q, want %q", name, got, x.queue)
		}
	}
}
