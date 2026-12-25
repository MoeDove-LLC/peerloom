package snmp

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/snmp/snmptest"
)

func agent(t *testing.T, d snmptest.Device) *snmptest.Agent {
	t.Helper()
	a, err := snmptest.Start("127.0.0.1:0", "s3cret", d.Values())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

func quick(a *snmptest.Agent) Target {
	return Target{Host: "127.0.0.1", Port: a.Port(), Community: "s3cret", Timeout: 200 * time.Millisecond}
}

func TestReadDevice(t *testing.T) {
	a := agent(t, snmptest.Arista(60))
	r, err := Read(t.Context(), quick(a))
	if err != nil {
		t.Fatal(err)
	}
	d := r.Device
	if d.Vendor != "Arista" || d.OS != "EOS" || d.OSVersion != "4.30.1F" || d.Model != "DCS-7050SX3-48YC8" || d.Serial != "JPE00000001" || *d.EngineTime != 90*86400 || !*d.SupportsMAU {
		t.Errorf("device %+v", d)
	}
	if len(r.Ports) != 61 {
		t.Fatalf("%d ports; the aggregate (type 161) must be left out", len(r.Ports))
	}
	p := r.Ports[0]
	if p.Name != "Ethernet1" || p.IfName != "Ethernet1" || p.Alias != "uplink" || p.SpeedMbps != 10000 || p.MTU != 9214 || p.MAC != "020000000001" || p.Oper != 1 || p.LAG != 1000001 {
		t.Errorf("port %+v", p)
	}
	if up := r.At.Sub(p.LastChange); up < 89*24*time.Hour || up > 91*24*time.Hour {
		t.Errorf("last change %v ago", up)
	}
	if p.MAU == nil || p.MAU.Type != "10GBASE-LR" || p.MAU.Jack != "fiberLC" || p.MAU.State != "operational" || *p.MAU.AutonegSupported {
		t.Errorf("optic %+v", p.MAU)
	}
	if empty := r.Ports[3]; empty.MAU == nil || empty.MAU.Type != "" || empty.LAG != 0 || empty.Oper != 2 {
		t.Errorf("empty socket %+v %+v", empty, empty.MAU)
	}
	// A device that refuses large replies is asked for smaller ones.
	a.SmallReplies(5)
	if again, err := Read(t.Context(), quick(a)); err != nil || len(again.Ports) != 61 {
		t.Errorf("small replies: %v", err)
	}
	// An error half way must not look like a switch with fewer ports.
	a.FailBelow(".1.3.6.1.2.1.31.1.1.1.18")
	var failed *Error
	if _, err := Read(t.Context(), quick(a)); !errors.As(err, &failed) || failed.Code != "protocol" {
		t.Errorf("device error: %v", err)
	}
	// MAU-MIB, LAG-MIB and the engine clock are optional.
	plain := snmptest.Arista(2)
	plain.NoMAU, plain.NoLAG, plain.EngineTime = true, true, -1
	r, err = Read(t.Context(), quick(agent(t, plain)))
	if err != nil || r.LAGKnown || *r.Device.SupportsMAU || r.Device.EngineTime != nil {
		t.Errorf("without optional tables: %v %+v", err, r)
	}
}

func TestReadFailures(t *testing.T) {
	a := agent(t, snmptest.Arista(2))
	wrong := quick(a)
	wrong.Community = "guess"
	closed := quick(a)
	gone, _ := snmptest.Start("127.0.0.1:0", "x", nil)
	closed.Port = gone.Port()
	gone.Close()
	unknown := quick(a)
	unknown.Host = "switch.invalid" // reserved by RFC 6761, never resolves
	for want, target := range map[string]Target{"timeout": wrong, "refused": closed, "dns": unknown} {
		var e *Error
		if _, err := Read(t.Context(), target); !errors.As(err, &e) || e.Code != want {
			t.Errorf("want %s, got %v", want, err)
		}
	}
	a.Slow(time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := Read(ctx, quick(a)); err == nil {
		t.Error("a cancelled read must fail")
	}
}

func TestDetect(t *testing.T) {
	for _, c := range []struct{ descr, oid, want string }{
		{"Arista Networks EOS version 4.18.0F running on an Arista Networks DCS-7280SR-48C6", "", "Arista|DCS-7280SR-48C6|EOS|4.18.0F|"},
		{"Cisco IOS Software, C3750E Software (C3750E-UNIVERSALK9-M), Version 15.0(2)SE, RELEASE SOFTWARE (fc1)\nCopyright (c)\nCompiled Fri 27-Jul-12 22:45 by team", "", "Cisco Systems||IOS|15.0(2)SE|2012-07-27"},
		{"Cisco IOS Software [Everest], Catalyst L3 Switch Software (CAT9K_IOSXE), Version 16.6.1, RELEASE SOFTWARE (fc2)\nCompiled Sat 22-Jul-17 05:51 by mcpre", "", "Cisco Systems||IOS-XE|16.6.1|2017-07-22"},
		{"Cisco NX-OS(tm) n9000, Software (n9000-dk9), Version 7.0(3)I4(2), RELEASE SOFTWARE Copyright (c) 2002-2016 by Cisco Systems, Inc. Compiled 7/21/2016 8:00:00", "", "Cisco Systems||NX-OS|7.0(3)I4(2)|2016-07-21"},
		{"Juniper Networks, Inc. qfx5100-48s-6q Ethernet Switch, kernel JUNOS 14.1X53-D30.3, Build date: 2015-10-02 09:54:36 UTC Copyright (c) 1996-2015", "", "Juniper Networks|qfx5100-48s-6q|JUNOS|14.1X53-D30.3|2015-10-02"},
		{"ExtremeXOS (X670V-48x) version 15.5.3.4 v1553b4-patch1-6 by release-manager on Mon Oct 13 15:47:12 EDT 2014", "", "Extreme Networks|X670V-48x|EXOS|15.5.3.4|2014-10-13"},
		{"Brocade Communications Systems, Inc. ICX7750-48F, IronWare Version 08.0.30hT203 Compiled on Nov  2 2015 at 10:03:01 labeled as SWS08030h", "", "Brocade|ICX7750-48F|IronWare|08.0.30hT203|2015-11-02"},
		{"Foundry Networks, Inc. FES12GCF, IronWare Version 04.1.01cTc1 Compiled on Mar  3 2009 at 01:02:03", "", "Foundry Networks|FES12GCF|IronWare|04.1.01cTc1|2009-03-03"},
		{"Dell EMC Networking OS10 Enterprise.\nCopyright (c) 1999-2020 by Dell Inc.\nSystem Description: OS10 Enterprise.\nOS Version: 10.5.1.0.\nSystem Type: S5248F-ON", "", "Dell|S5248F-ON|OS10|10.5.1.0|"},
		{"Dell Force10 Networks Real Time Operating System Software\nDell Force10 Operating System Version: 1.0\nDell Force10 Application Software Version: 8.3.12.0\nSeries: S55", "", "Force10 Networks|S55|FTOS|8.3.12.0|"},
		{"Dell Networking OS\nOperating System Version: 2.0\nApplication Software Version: 9.10(0.1)\nSeries: S4048-ON\n", "", "Dell|S4048-ON|OS9|9.10(0.1)|"},
		{"Cumulus Linux 4.2.1 (Linux Kernel 4.19.94-1+cl4.2.1u1)", "", "Cumulus Networks||Cumulus Linux|4.2.1|"},
		{"Linux tor1 5.10.0-8-amd64 #1 SMP", "", "Linux||Linux|5.10.0-8-amd64|"},
		{"ProCurve something", ".1.3.6.1.4.1.11.2.3.7.11.1", "Hewlett-Packard||||"},
		{"A box nobody knows", ".1.3.6.1.4.1.99999.1", "||||"},
		{"", "", "||||"},
	} {
		p := Detect(c.descr, c.oid)
		if got := strings.Join([]string{p.Vendor, p.Model, p.OS, p.OSVersion, p.OSDate}, "|"); got != c.want || p.Known != (p.OS != "") {
			t.Errorf("%.40q: %s, want %s", c.descr, got, c.want)
		}
	}
	for oid, want := range map[string]string{".1.3.6.1.2.1.26.4.26": "1000BASE-SX FD", ".1.3.6.1.2.1.26.4.30": "1000BASE-T FD", ".1.3.6.1.2.1.26.4.34": "10GBASE-ER", ".1.3.6.1.2.1.26.4.36": "10GBASE-SR",
		".1.3.6.1.2.1.26.4.54": "10GBASE-T", ".1.3.6.1.2.1.26.4.78": "100GBASE-ER4", ".1.3.6.1.2.1.26.4.500": "MAU type 500", ".0.0": "", "": "", ".1.3.6.1.4.1.9.1": "1.3.6.1.4.1.9.1"} {
		if got := mauType(oid); got != want {
			t.Errorf("optic %s: %q want %q", oid, got, want)
		}
	}
}

func ports(spec string) (out []Port) {
	for _, f := range strings.Fields(spec) {
		var n int64
		name, idx, _ := strings.Cut(f, "=")
		fmt.Sscan(idx, &n)
		out = append(out, Port{Index: n, Name: name, IfName: name})
	}
	return out
}

func TestCompare(t *testing.T) {
	for name, c := range map[string]struct{ have, device, want string }{
		"unchanged":                    {"a=1 b=2", "a=1 b=2", "update 1 2"},
		"new port":                     {"a=1", "a=1 b=2", "update 1 create b"},
		"port gone":                    {"a=1 b=2", "a=1", "update 1 missing 2"},
		"renamed in place":             {"a=1 b=2", "a=1 bb=2", "update 1 2"},
		"card inserted before":         {"a=1 b=2 c=3", "x=1 a=2 b=3 c=4", "shift a:1>2 b:2>3 c:3>4"},
		"numbers moved to a new range": {"a=1 b=2", "a=11 b=12", "shift a:1>11 b:2>12"},
		"names swapped":                {"a=1 b=2", "b=1 a=2", "shift a:1>2 b:2>1"},
		"taken by a moved port":        {"a=1 b=2", "b=1", "shift b:2>1 a:displaced"},
		"name used twice":              {"a=1", "b=1 a=2 a=3", "create a a shift a:ambiguous"},
		"added by hand, then found":    {"a=0", "a=5", "update 1"},
		"added by hand, never seen":    {"a=0", "b=5", "missing 1 create b"},
		"recorded twice":               {"a=1 a=2", "a=1", "update 1 missing 2"},
		"unaffected ports go on":       {"a=1 b=2 c=3", "a=1 c=2 b=3 d=4", "update 1 create d shift b:2>3 c:3>2"},
	} {
		var have []stored
		for i, p := range ports(c.have) {
			have = append(have, stored{ID: int64(i + 1), Index: p.Index, Name: p.Name, IfName: p.IfName})
		}
		m := compare(have, ports(c.device))
		var got []string
		add := func(label string, items []string) {
			if len(items) > 0 {
				got = append(append(got, label), items...)
			}
		}
		var update, missing, create, shift []string
		for _, s := range have {
			if _, ok := m.Update[s.ID]; ok {
				update = append(update, fmt.Sprint(s.ID))
			}
		}
		for _, id := range m.Missing {
			missing = append(missing, fmt.Sprint(id))
		}
		for _, p := range m.Create {
			create = append(create, p.Name)
		}
		if m.Shift != nil {
			for _, ch := range m.Shift.Changes {
				if ch.Kind == moved {
					shift = append(shift, fmt.Sprintf("%s:%d>%d", ch.Name, ch.From, ch.To))
				} else {
					shift = append(shift, ch.Name+":"+ch.Kind)
				}
			}
		}
		add("update", update)
		add("missing", missing)
		add("create", create)
		add("shift", shift)
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: %s, want %s", name, s, c.want)
		}
	}
}

type store struct {
	*Poller
	t *testing.T
}

func newStore(t *testing.T) store {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO infrastructures (id,name,short_name) VALUES (1,'LAN','lan'); INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'F','f','F');
		INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R1'); INSERT INTO vendors (id,name) VALUES (1,'Any')`); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{5}, 32))
	return store{&Poller{DB: d, Box: box, Timeout: 200 * time.Millisecond}, t}
}

func (s store) add(id int64, port uint16, community string) {
	s.t.Helper()
	if _, err := s.DB.Exec(`INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,snmp_port,snmp_community_enc) VALUES (?1,1,1,1,'sw'||?1,'127.0.0.1',?2,?3)`, id, port, s.Box.Seal(CommunityPlace(id), community)); err != nil {
		s.t.Fatal(err)
	}
}

func (s store) text(q string, args ...any) string {
	s.t.Helper()
	var v sql.NullString
	if err := s.DB.QueryRow(q, args...).Scan(&v); err != nil {
		s.t.Fatal(q, err)
	}
	return v.String
}

const listing = `SELECT group_concat(id||':'||coalesce(if_index,'-')||':'||name||':'||role||':'||missing, ' ') FROM (SELECT * FROM switch_ports ORDER BY id)`

func TestPollKeepsWhatOperatorsSet(t *testing.T) {
	s := newStore(t)
	d := snmptest.Arista(4)
	a := agent(t, d)
	s.add(1, a.Port(), "s3cret")
	preview, err := s.Preview(t.Context(), 1)
	if err != nil || len(preview.New) != 5 || s.text(`SELECT count(*) FROM switch_ports`) != "0" {
		t.Fatalf("a preview must not write: %v %+v", err, preview)
	}
	r, err := s.Poll(t.Context(), 1)
	if err != nil || len(r.Created) != 5 || r.Shift != nil {
		t.Fatal(err, r)
	}
	if got := s.text(`SELECT os||' '||os_version||' '||model||' '||serial||' '||supports_mau FROM switches WHERE last_polled_at IS NOT NULL AND last_poll_error IS NULL`); got != "EOS 4.30.1F DCS-7050SX3-48YC8 JPE00000001 1" {
		t.Errorf("switch: %s", got)
	}
	if got := s.text(`SELECT role||active||speed_mbps||' '||(mau->>'type')||' '||lag_if_index FROM switch_ports WHERE name='Ethernet1'`); got != "unset110000 10GBASE-LR 1000001" {
		t.Errorf("new port: %s", got)
	}
	changed := s.text(`SELECT last_change_at FROM switch_ports WHERE name='Ethernet1'`)
	s.DB.Exec(`UPDATE switch_ports SET role='peering', active=0 WHERE name='Ethernet1'`)
	d.Ports = append(d.Ports[:2], d.Ports[3:]...) // Ethernet3 was removed
	d.NoLAG, d.Ports[0].Alias = true, "member 7"
	a.Serve(d.Values())
	if r, err = s.Poll(t.Context(), 1); err != nil || len(r.Created) != 0 || len(r.Missing) != 1 {
		t.Fatal(err, r)
	}
	if got := s.text(listing); got != "1:1:Ethernet1:peering:0 2:2:Ethernet2:unset:0 3:3:Ethernet3:unset:1 4:4:Ethernet4:unset:0 5:999001:Management1:unset:0" {
		t.Errorf("after the second poll: %s", got)
	}
	if got := s.text(`SELECT active||if_alias||lag_if_index||(last_change_at = ?) FROM switch_ports WHERE id=1`, changed); got != "0member 710000011" {
		t.Errorf("alias follows the device; the aggregate and the change time stay: %s", got)
	}
	// The address of the switch was edited while the device was being read.
	a.Slow(20 * time.Millisecond)
	done := make(chan error)
	go func() { _, err := s.Poll(context.Background(), 1); done <- err }()
	time.Sleep(60 * time.Millisecond)
	if _, err := s.Poll(t.Context(), 1); !errors.Is(err, ErrBusy) {
		t.Errorf("a second poll at the same time: %v", err)
	}
	s.DB.Exec(`UPDATE switches SET hostname='192.0.2.9' WHERE id=1`)
	if err := <-done; !errors.Is(err, ErrChanged) {
		t.Errorf("result of the old address: %v", err)
	}
}

func TestPollAllIsolatesFailures(t *testing.T) {
	s := newStore(t)
	good := agent(t, snmptest.Arista(1))
	s.add(1, good.Port(), "guess")
	s.add(2, good.Port(), "s3cret")
	s.add(3, good.Port(), "s3cret")
	s.add(4, good.Port(), "")
	s.add(5, good.Port(), "s3cret")
	s.DB.Exec(`UPDATE switches SET active=0 WHERE id=3; UPDATE switches SET poll=0 WHERE id=5; INSERT INTO switch_ports (switch_id,name) VALUES (1,'kept')`)
	sum, err := s.PollAll(t.Context())
	if err != nil || sum != (Summary{Polled: 1, Failed: 1}) {
		t.Errorf("%+v %v", sum, err)
	}
	if got := s.text(`SELECT last_poll_error FROM switches WHERE id=1 AND last_polled_at IS NULL AND last_attempt_at IS NOT NULL`); !strings.HasPrefix(got, "timeout: ") || strings.Contains(got, "guess") {
		t.Errorf("stored error %q", got)
	}
	if got := s.text(`SELECT group_concat(switch_id||name,' ') FROM (SELECT * FROM switch_ports ORDER BY id)`); got != "1kept 2Ethernet1 2Management1" {
		t.Errorf("ports: %s", got)
	}
	s.DB.Exec(`UPDATE switches SET snmp_community_enc = ? WHERE id = 1`, s.Box.Seal(CommunityPlace(1), "s3cret"))
	if sum, err := s.PollAll(t.Context()); err != nil || sum.Polled != 2 || s.text(`SELECT last_poll_error FROM switches WHERE id=1`) != "" {
		t.Errorf("the error must clear once the switch answers: %+v %v", sum, err)
	}
	if _, err := s.Poll(t.Context(), 3); !errors.Is(err, ErrInactive) {
		t.Errorf("inactive: %v", err)
	}
	if _, err := s.Poll(t.Context(), 4); !errors.Is(err, ErrNoCommunity) {
		t.Errorf("no community: %v", err)
	}
	if _, err := s.Poll(t.Context(), 99); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("unknown switch: %v", err)
	}
}

func TestRenumberedDevice(t *testing.T) {
	resolve := func(s store, f Follow) {
		t.Helper()
		tx, _ := s.DB.Begin()
		defer tx.Rollback()
		shift, err := PendingShift(t.Context(), tx, 1)
		if err != nil || shift == nil {
			t.Fatal("no proposal", err)
		}
		if err := shift.Resolve(t.Context(), tx, 1, f); err != nil {
			t.Fatal(err)
		}
		tx.Commit()
	}
	setup := func() (store, *snmptest.Agent) {
		s := newStore(t)
		d := snmptest.Arista(3)
		d.Ports = d.Ports[:3]
		a := agent(t, d)
		s.add(1, a.Port(), "s3cret")
		if _, err := s.Poll(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		s.DB.Exec(`UPDATE switch_ports SET role='peering' WHERE id=2`)
		// A card in front takes number 1; Ethernet3 is pulled out.
		d.Ports = []snmptest.Port{{Index: 1, Descr: "Ethernet0", Mbps: 1000}, {Index: 2, Descr: "Ethernet1", Mbps: 40000}, {Index: 3, Descr: "Ethernet2", Mbps: 40000}}
		a.Serve(d.Values())
		return s, a
	}
	before := "1:1:Ethernet1:unset:0 2:2:Ethernet2:peering:0 3:3:Ethernet3:unset:0"
	s, _ := setup()
	r, err := s.Poll(t.Context(), 1)
	if err != nil || r.Shift == nil || len(r.Shift.Changes) != 3 || len(r.Created) != 0 {
		t.Fatalf("%v %+v", err, r)
	}
	if got := s.text(listing); got != before || s.text(`SELECT max(speed_mbps) FROM switch_ports`) != "10000" {
		t.Errorf("nothing may move without a decision: %s", got)
	}
	token := r.Shift.Token
	if r, _ = s.Poll(t.Context(), 1); r.Shift.Token != token {
		t.Error("the same renumbering must keep its token")
	}
	resolve(s, Names)
	if r, err = s.Poll(t.Context(), 1); err != nil || r.Shift != nil {
		t.Fatal(err, r)
	}
	if got := s.text(listing); got != "1:2:Ethernet1:unset:0 2:3:Ethernet2:peering:0 3:-:Ethernet3:unset:1 4:1:Ethernet0:unset:0" {
		t.Errorf("following the names: %s", got)
	}
	s, _ = setup()
	s.Poll(t.Context(), 1)
	resolve(s, Numbers)
	if r, err = s.Poll(t.Context(), 1); err != nil || r.Shift != nil {
		t.Fatal(err, r)
	}
	if got := s.text(listing); got != "1:1:Ethernet0:unset:0 2:2:Ethernet1:peering:0 3:3:Ethernet2:unset:0" {
		t.Errorf("keeping the numbers: %s", got)
	}
	// The device went back to its old numbers by itself.
	s, a := setup()
	s.Poll(t.Context(), 1)
	old := snmptest.Arista(3)
	old.Ports = old.Ports[:3]
	a.Serve(old.Values())
	if r, err = s.Poll(t.Context(), 1); err != nil || r.Shift != nil || s.text(`SELECT index_shift FROM switches`) != "" {
		t.Errorf("a stale proposal must go: %v %+v", err, r)
	}
}

func TestSeedVendors(t *testing.T) {
	s := newStore(t)
	if err := SeedVendors(t.Context(), s.DB); err != nil || s.text(`SELECT count(*) FROM vendors`) != "1" {
		t.Errorf("an existing list must stay as it is: %v", err)
	}
	s.DB.Exec(`DELETE FROM settings; DELETE FROM vendors`)
	if err := SeedVendors(t.Context(), s.DB); err != nil || s.text(`SELECT lag_prefix||'|' FROM vendors WHERE name='Force10 Networks'`) != "Port-channel |" {
		t.Errorf("seed: %v", err)
	}
	for _, p := range platforms {
		if s.text(`SELECT count(*) FROM vendors WHERE name=?`, p.vendor) != "1" {
			t.Errorf("no vendor for %s", p.vendor)
		}
	}
	for _, name := range enterprises {
		if s.text(`SELECT count(*) FROM vendors WHERE name=?`, name) != "1" {
			t.Errorf("no vendor for %s", name)
		}
	}
	s.DB.Exec(`DELETE FROM vendors`)
	if err := SeedVendors(t.Context(), s.DB); err != nil || s.text(`SELECT count(*) FROM vendors`) != "0" {
		t.Errorf("deleted vendors must not come back: %v", err)
	}
}
