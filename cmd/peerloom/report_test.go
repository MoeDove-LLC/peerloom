package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"peerloom/internal/config"
	"peerloom/internal/db"
	"peerloom/internal/identity"
	"peerloom/internal/traffic"
)

// The reports that cron used to start: the same ones, printed or mailed.
func TestReportCommand(t *testing.T) {
	_, run := shell(t)
	if _, err := run(reportCommand(), "", "full"); err == nil || !strings.Contains(err.Error(), "no database here") {
		t.Errorf("without a database: %v", err)
	}
	cfg, d, err := setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := (&identity.Service{DB: d}).Bootstrap(t.Context(), "Test IX", "ada", "ada@example.net", "the first password", identity.Locale{Language: "en"}); err != nil {
		t.Fatal(err)
	}
	if _, err := run(reportCommand(), "", "errors"); err == nil || !strings.Contains(err.Error(), "no traffic was measured yet") {
		t.Errorf("before the first reading: %v", err)
	}
	if cfg, err = config.Look(); err != nil {
		t.Fatal(err)
	}
	measured, err := traffic.Open(t.Context(), cfg.TrafficPath())
	if err != nil {
		t.Fatal(err)
	}
	defer measured.Close()
	at := time.Now().Unix()
	at -= at%300 + 3600
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn,created_at) VALUES (2,'Example Net','examplenet','Example','full',64500,'c');
		INSERT INTO infrastructures (id,name,short_name) VALUES (1,'LAN','lan'); INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North','n','n'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R'); INSERT INTO vendors (id,name) VALUES (900,'V');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,snmp_community_enc) VALUES (1,1,1,900,'sw1','127.0.0.1','x'); INSERT INTO switch_ports (id,switch_id,role,name,if_index,speed_mbps) VALUES (1,1,'peering','Et1',1,1000);
		INSERT INTO ports (id,member_id,created_at) VALUES (1,2,'c'); INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (1,1,1,'connected')`); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Open(cfg.TrafficPath())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if _, err := rows.Exec(fmt.Sprintf(`INSERT INTO subjects (id,kind,ref,mark) VALUES (1,'port',1,'2 c'),(2,'link',1,'2 c');
		INSERT INTO rates_5m (subject,time,present,expected,bytes_in,bytes_out,errors_in,discards_in,discards_out) VALUES (1,%[1]d,1,1,106250000,1,0,0,0),(2,%[1]d,1,1,106250000,1,10000000,0,20000000)`, at)); err != nil {
		t.Fatal(err)
	}
	out, err := run(reportCommand(), "", "full")
	if err != nil || !strings.HasPrefix(out, "Full ports: 1\n\nUsed to 80% or more in the last 7 days") || !strings.Contains(out, "Example, sw1 Et1\n  85% of 1 Gbit/s") {
		t.Errorf("%v\n%s", err, out)
	}
	// Nothing to say, so nothing to print and nothing to mail.
	if out, err := run(reportCommand(), "", "full", "--threshold", "90"); err != nil || out != "" {
		t.Errorf("%v %q", err, out)
	}
	if out, err := run(reportCommand(), "", "errors", "--discards", "--days", "7"); err != nil || strings.Contains(out, "errors: ") || !strings.Contains(out, "discards: 0 in, 6,000 out") || !strings.Contains(out, "last 7 days") {
		t.Errorf("%v\n%s", err, out)
	}
	for _, wrong := range [][]string{{"full", "--threshold", "101"}, {"full", "--threshold", "0"}, {"full", "nobody"}, {"full", "--days", "3"}, {"changes", "--stddev", "90"}, {"other"}} {
		if out, err := run(reportCommand(), "", wrong...); err == nil {
			t.Errorf("%v: %s", wrong, out)
		}
	}
	// The news of a day that is long over would come again with every run of cron.
	if _, err := rows.Exec(`INSERT INTO subjects (id,kind,ref,mark) VALUES (3,'exchange',1,''); INSERT INTO rates_1d (subject,time,samples,present,expected) VALUES (3,?,288,1,1)`, at-at%86400-3*86400); err != nil {
		t.Fatal(err)
	}
	if _, err := run(reportCommand(), "", "changes"); err == nil || !strings.Contains(err.Error(), "the last day (UTC) was not measured") {
		t.Errorf("three days without values: %v", err)
	}
	if _, err := run(reportCommand(), "", "full", "noc@example.net"); err == nil || !strings.Contains(err.Error(), "no mail server is set up") {
		t.Errorf("without a mail server: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO settings (key,value) VALUES ('mail','{"host":"127.0.0.1","port":25,"security":"none","fromAddress":"ix@example.net","passwordEnc":""}')`); err != nil {
		t.Fatal(err)
	}
	out, err = run(reportCommand(), "", "full", "noc@example.net,boss@example.net")
	var mails, runs int
	if e := d.QueryRow(`SELECT (SELECT count(*) FROM outbox_recipients WHERE status = 'waiting' AND address IN ('noc@example.net','boss@example.net')), (SELECT count(*) FROM report_runs WHERE outcome = 'sent' AND mails = 2 AND due IS NULL)`).Scan(&mails, &runs); e != nil || err != nil || mails != 2 || runs != 1 || !strings.Contains(out, "within two minutes") {
		t.Errorf("%d mails, %d noted: %v %v %s", mails, runs, e, err, out)
	}
}
