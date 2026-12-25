package api

import (
	"context"
	"strings"
	"testing"

	"peerloom/internal/jobs"
)

// An empty installation has nothing to do, and no job may need a program or a
// network that is not there.
func TestJobsOnAnEmptyInstallation(t *testing.T) {
	h := newHarness(t)
	h.FilesDir = t.TempDir()
	t.Setenv("PEERLOOM_BGPQ4", "no-such-program")
	source := portsOUISource
	defer func() { portsOUISource = source }()
	portsOUISource = "http://127.0.0.1:1/"
	run := map[string]func(context.Context) (string, error){}
	for _, j := range h.Jobs() {
		run[j.Name] = j.Run
		if _, err := j.Run(t.Context()); err != nil {
			t.Errorf("%s: %v", j.Name, err)
		}
	}
	(&jobs.Scheduler{}).Add(h.Jobs()...) // panics on a repeated name

	if _, err := h.DB.Exec(`INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i'); INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'F','f','f'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R'); INSERT INTO vendors (id,name) VALUES (1,'V');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,snmp_port,snmp_community_enc) VALUES (1,1,1,1,'sw1','127.0.0.1',1,?)`, h.Box.Seal("switch:1:snmp", "x")); err != nil {
		t.Fatal(err)
	}
	if _, err := run["switch-poll"](t.Context()); err == nil || !strings.HasPrefix(err.Error(), "no switch answered") {
		t.Errorf("a server that reaches no switch has a problem: %v", err)
	}
	if _, err := run["traffic-poll"](t.Context()); err == nil || !strings.HasPrefix(err.Error(), "no switch answered") {
		t.Errorf("a server that can measure nothing has a problem: %v", err)
	}
}
