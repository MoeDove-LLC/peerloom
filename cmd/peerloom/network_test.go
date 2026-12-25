package main

import (
	"bytes"
	"strings"
	"testing"

	"peerloom/internal/cli"
	"peerloom/internal/config"
	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/snmp"
	"peerloom/internal/snmp/snmptest"
)

func TestSwitchCommands(t *testing.T) {
	t.Setenv("PEERLOOM_DATA", t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := db.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	dev := snmptest.Arista(3)
	a, err := snmptest.Start("127.0.0.1:0", "s3cret", dev.Values())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	box, _ := crypt.NewBox(cfg.Secret)
	if _, err := d.Exec(`INSERT INTO infrastructures (id,name,short_name) VALUES (1,'L','l'); INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'F','f','F'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R'); INSERT INTO vendors (id,name) VALUES (1,'V');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,snmp_port,snmp_community_enc) VALUES (1,1,1,1,'sw1','127.0.0.1',?,?)`, a.Port(), box.Seal(snmp.CommunityPlace(1), "s3cret")); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		root := &cli.Command{Use: "peerloom"}
		root.AddCommand(networkCommands()...)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs(args)
		err := root.ExecuteContext(t.Context())
		return out.String(), err
	}
	count := func() (n int) { d.QueryRow(`SELECT count(*) FROM switch_ports`).Scan(&n); return n }
	if out, err := run("switch", "poll", "sw1", "--dry-run"); err != nil || !strings.Contains(out, "0 ports updated, 4 new") || count() != 0 {
		t.Errorf("dry run: %v %s", err, out)
	}
	if out, err := run("switch", "poll"); err != nil || !strings.HasPrefix(out, "1 switches polled") || count() != 4 {
		t.Errorf("poll all: %v %s", err, out)
	}
	if _, err := run("switch", "poll", "nope"); err == nil {
		t.Error("an unknown name must fail")
	}
	for i := range dev.Ports[:3] {
		dev.Ports[i].Index += 10
	}
	a.Serve(dev.Values())
	if out, err := run("switch", "poll", "sw1"); err != nil || !strings.Contains(out, "Ethernet2: ifIndex 2 is now 12") {
		t.Errorf("renumbered: %v %s", err, out)
	}
	index := func() (n int) {
		d.QueryRow(`SELECT if_index FROM switch_ports WHERE name='Ethernet2'`).Scan(&n)
		return n
	}
	if _, err := run("switch", "remap", "sw1"); err != nil || index() != 2 {
		t.Error("showing the proposal must not apply it", err)
	}
	if _, err := run("switch", "remap", "sw1", "--follow", "luck"); err == nil {
		t.Error("an unknown decision must fail")
	}
	if _, err := run("switch", "remap", "sw1", "--follow", "names"); err != nil || index() != 12 {
		t.Error("remap", err, index())
	}
	d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind) VALUES (1,'M','m','Member','full'); INSERT INTO ports (id,member_id) VALUES (1,1); INSERT INTO port_links (port_id,switch_port_id,state,speed_mbps) SELECT 1, id, 'connected', 10000 FROM switch_ports WHERE name='Ethernet1'`)
	if out, err := run("switch", "speeds", "--quiet"); err != nil || out != "" {
		t.Errorf("agreed speeds: %v %q", err, out)
	}
	d.Exec(`UPDATE port_links SET speed_mbps = 1000`)
	if out, err := run("switch", "speeds"); err == nil || !strings.Contains(out, "Member") {
		t.Errorf("mismatch must fail and be listed: %v %s", err, out)
	}
}
