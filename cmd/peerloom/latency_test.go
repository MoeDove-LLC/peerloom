package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"peerloom/internal/cli"
)

func TestLatencyCommands(t *testing.T) {
	_, run := shell(t)
	command := func(i int) *cli.Command { return latencyCommands()[i] }
	if _, err := run(command(1), "", "--vlan", "1", "--protocol", "ipv4"); err == nil || !strings.Contains(err.Error(), "no database here") {
		t.Errorf("without a database: %v", err)
	}
	_, d, err := setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind) VALUES (1,'Example Net','ex','Example','full');
		INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (2,1,'LAN',10,'lan'); INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (1,2,4,'192.0.2.7',zeroblob(16));
		INSERT INTO ports (id,member_id) VALUES (1,1); INSERT INTO port_links (port_id,state) VALUES (1,'connected'); INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id) VALUES (3,1,2,1,1)`); err != nil {
		t.Fatal(err)
	}
	out, err := run(command(1), "", "--vlan", "2", "--protocol", "ipv4", "--probe", "MyPing", "--level", "++")
	if err != nil || !strings.HasSuffix(out, "\n\n++ vlanint_3_ipv4\nmenu = Example (IPv4)\ntitle =  LAN :: Example via 192.0.2.7\nprobe = MyPing\nhost = 192.0.2.7\n") {
		t.Errorf("%v\n%s", err, out)
	}
	for _, x := range []struct{ args, says string }{
		{"--vlan 1 --protocol ipv4", "There are: 2 (LAN)"}, {"--vlan 2 --protocol 4", "--protocol is"}, {"--protocol ipv4", "needs --vlan"}, {"--vlan 2 --protocol ipv4 --level =", "--level consists of"},
	} {
		if _, err := run(command(1), "", strings.Fields(x.args)...); err == nil || !strings.Contains(err.Error(), x.says) {
			t.Errorf("%s: %v", x.args, err)
		}
	}
	at := httptest.NewServer(nil)
	defer at.Close()
	for _, x := range []struct{ key, args, says string }{
		{"", "--server " + at.URL, "no API key"}, {"k", "--server ixp.example.net", "--server needs"}, {"k", "", "needs --server"}, {"k", "--print --server " + at.URL, "refuses the request: 404"}, {"k", "--server " + at.URL, "refuses the request: 404"},
	} {
		t.Setenv(sessionsKeyVariable, x.key)
		if _, err := run(command(0), "", strings.Fields(x.args)...); err == nil || !strings.Contains(err.Error(), x.says) {
			t.Errorf("measure-latency %s: %v", x.args, err)
		}
	}
}
