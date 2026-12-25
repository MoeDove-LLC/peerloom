package legacy

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"peerloom/internal/auth"
	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/identity"
	"peerloom/internal/totp"
	"peerloom/internal/traffic"
)

var errLost = errors.New("connection lost")

var now = time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

func target(t *testing.T) Options {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "peerloom.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	// Notes, cross-connect files and documents live in tables of these parts.
	for _, m := range []string{"0010_members", "0014_patch", "0016_platform"} {
		if value(t, d, `SELECT count(*) FROM schema_migrations WHERE name = ?`, m) != "1" {
			t.Skip("needs migration " + m)
		}
	}
	box, err := crypt.NewBox([]byte("a secret for tests"))
	if err != nil {
		t.Fatal(err)
	}
	measured, err := traffic.Open(t.Context(), filepath.Join(dir, "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { measured.Close() })
	return Options{DB: d, Box: box, Into: filepath.Join(dir, "files"), Now: now, Traffic: measured}
}

func value(t *testing.T, d *sql.DB, query string, args ...any) string {
	t.Helper()
	rs, err := d.QueryContext(t.Context(), query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rs.Close()
	names, _ := rs.Columns()
	var out []string
	for rs.Next() {
		v := make([]sql.NullString, len(names))
		into := make([]any, len(names))
		for i := range v {
			into[i] = &v[i]
		}
		if err := rs.Scan(into...); err != nil {
			t.Fatal(err)
		}
		var line []string
		for _, x := range v {
			if !x.Valid {
				x.String = "-"
			}
			line = append(line, x.String)
		}
		out = append(out, strings.Join(line, "|"))
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

func expect(t *testing.T, d *sql.DB, want, query string, args ...any) {
	t.Helper()
	if got := value(t, d, query, args...); got != want {
		t.Errorf("%s\n got: %s\nwant: %s", query, got, want)
	}
}

func files(t *testing.T, dir string) (n int) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			n++
		}
		return nil
	})
	return n
}

func text(t *testing.T, r *Report) string {
	t.Helper()
	b := &bytes.Buffer{}
	if err := r.Write(b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// balanced checks that every row read is accounted for.
func balanced(t *testing.T, r *Report) {
	t.Helper()
	for _, x := range r.Tables {
		if x.Read != x.Written+x.skipped() {
			t.Errorf("%s: read %d, but written %d and skipped %d", x.Name, x.Read, x.Written, x.skipped())
		}
	}
}

func TestEdgeCases(t *testing.T) {
	o := target(t)
	o.Files = oldInstallation(t)
	rep := &Report{Source: "the fixture"}
	if err := run(t.Context(), o, edgeCases(), rep); err != nil {
		t.Fatal(err)
	}
	checkEdgeCases(t, o, rep)
}

func checkEdgeCases(t *testing.T, o Options, rep *Report) {
	t.Helper()
	d := o.DB
	balanced(t, rep)
	expect(t, d, "ok", `PRAGMA integrity_check`)
	expect(t, d, "", `PRAGMA foreign_key_check`)

	// Members
	expect(t, d, "1|exchange|internal|normal|64500|-|-|2010-01-01|-\n"+
		"2|alpha|full|normal|64501|100|-|2019-01-01|-\n"+
		"3|beta|full|normal|64502|-|50|-|-\n"+
		"4|member4|full|suspended|-|-|-|-|-\n"+
		"5|delta|probono|not_connected|64505|-|-|2015-01-01|-\n"+
		"6|member6|full|suspended|64506|-|-|2015-01-01|2020-01-01", `SELECT id, short_name, kind, status, asn, max_prefixes_v4, max_prefixes_v6, joined_on, left_on FROM members ORDER BY id`)
	expect(t, d, "AS-ALPHA|-|selective|24x7|1|1|-", `SELECT as_set_v4, as_set_v6, peering_policy, noc_hours, irr_source_id, is_reseller, reseller_id FROM members WHERE id = 2`)
	expect(t, d, "AS-BETA-V6|open|-|-|2|Beta|not an address", `SELECT as_set_v6, peering_policy, noc_hours, irr_source_id, reseller_id, display_name, peering_email FROM members WHERE id = 3`)
	expect(t, d, "1|-", `SELECT is_reseller, reseller_id FROM members WHERE id = 5`)
	expect(t, d, "Alpha Networks Ltd|IE|1|email|bimonthly", `SELECT company->>'registeredName', company->>'country', billing->>'purchaseOrderRequired', billing->>'invoiceMethod', billing->>'frequency' FROM members WHERE id = 2`)
	expect(t, d, "1|RIPE,RADB|whois.radb.net", `SELECT id, sources, host FROM irr_sources`)
	expect(t, d, "2|1|1", `SELECT mt.member_id, t.id, t.internal FROM member_tags mt JOIN tags t ON t.id = mt.tag_id`)

	// People. Only hashes that can be checked survive, and no readable password.
	expect(t, d, "admin|1|0|1|-\nbob|0|0|2|77\ncarol|0|1|-|-", `SELECT username, password_hash LIKE '$2y$%', disabled, default_member_id, peeringdb_id FROM users ORDER BY id`)
	expect(t, d, `{"noteMail":"all"}`, `SELECT prefs FROM users WHERE id = 1`)
	// Null and 0 are a no, which the older system did not remember.
	expect(t, d, "dev-ops|dev-ops|admin 0\nnews|news|admin 1, bob 1\nold|old|admin 0\ntech|tech|admin 1, bob 0", `SELECT l.handle, l.name, group_concat(u.username || ' ' || a.wanted, ', ' ORDER BY u.id) FROM mailing_lists l JOIN mailing_list_answers a ON a.list_id = l.id JOIN users u ON u.id = a.user_id GROUP BY l.id ORDER BY l.handle`)
	expect(t, d, "1|1|Switches|bcrypt|0|2026-06-30T23:00:00Z|2026-01-10T09:00:00Z|sw1.ix.example\n2|1|Wiki login|sha256|0|2027-01-01T00:00:00Z|-|-\n3|1|Imported password 3|argon2i|0|2026-01-01T00:00:00Z|-|-",
		`SELECT id, user_id, description, kind, devices, expires_at, last_used_at, last_used_from FROM app_passwords ORDER BY id`)
	expect(t, d, "1|1|2026-01-10T09:00:00Z|sw1.ix.example", `SELECT id, app_password_id, at, source FROM app_password_uses`)
	for id, hash := range map[int]string{1: "bcrypt", 2: "sha256"} {
		if ok, err := auth.VerifyApp(t.Context(), hash, value(t, d, `SELECT hash FROM app_passwords WHERE id = ?`, id), value(t, d, `SELECT salt FROM app_passwords WHERE id = ?`, id), password); !ok || err != nil {
			t.Errorf("application password %d does not open: %v", id, err)
		}
	}
	expect(t, d, "1|3|1|2", `SELECT m.user_id, m.member_id, n.user_id, n.note_id FROM member_watches m, note_watches n`)
	expect(t, d, "1|1|1|operator|manual|2022-07-01T11:00:00Z|2001:db8::5\n2|2|2|manager|manual|-|-\n3|2|3|viewer|peeringdb|-|-\n5|3|2|operator|manual|-|-", `SELECT id, user_id, member_id, role, source, last_login_at, last_login_ip FROM memberships ORDER BY id`)
	expect(t, d, "1|1|2", `SELECT user_id, enabled, failures FROM totp`)
	if got, err := o.Box.Open("totp:1", value(t, d, `SELECT secret_enc FROM totp`)); err != nil || got != seed {
		t.Errorf("TOTP seed does not open: %v", err)
	}
	expect(t, d, "1|1|1|password|2022-07-01T11:00:00Z\n2|2|-|unknown|2015-07-01T11:00:00Z\n3|2|2|switched|2022-01-01T12:00:00Z", `SELECT id, user_id, member_id, method, at FROM login_events ORDER BY id`)
	expect(t, d, "1|1|2099-01-01T00:00:00Z|[]\n2|2|2027-01-15T12:00:00Z|[]\n6|5|2027-01-15T12:00:00Z|[\"192.0.2.0/24\",\"2001:db8::1/128\"]\n7|1|2027-01-15T12:00:00Z|[]", `SELECT id, membership_id, expires_at, allowed_networks FROM api_keys ORDER BY id`)
	expect(t, d, "1|role|1|2\n2|role|0|0", `SELECT id, kind, active, max_per_member FROM contact_groups ORDER BY id`)
	expect(t, d, "1|0|2022-01-02T00:00:00Z\n2|1|2026-01-15T12:00:00Z", `SELECT id, internal, updated_at FROM member_notes ORDER BY id`)
	expect(t, d, "1|2|2022-07-01T11:00:00Z", `SELECT user_id, member_id, read_at FROM member_note_reads`)

	// Network
	expect(t, d, "1|1\n2|0\n3|0", `SELECT id, is_primary FROM infrastructures ORDER BY id`)
	expect(t, d, "1|dc1|dc1\n2|dc1 (2)|dc2\n3|Not recorded|unknown", `SELECT id, short_name, tag FROM facilities ORDER BY id`)
	expect(t, d, "1|1|Cage 5|42|bottom\n2|3|-|-|-\n3|3|-|-|-", `SELECT id, facility_id, colo_reference, height, u_from FROM racks ORDER BY id`)
	expect(t, d, "Port-channel |", `SELECT lag_prefix || '|' FROM vendors WHERE id = 1`)
	expect(t, d, "1|1|1|1|192.0.2.250|10.0.0.1|8640000|2022-07-01T11:00:00Z|64500\n2|3|2|1|-|-|-|-|-", `SELECT id, infrastructure_id, vendor_id, active, mgmt_ipv4, loopback_ip, uptime_ticks, last_polled_at, asn FROM switches ORDER BY id`)
	if got, err := o.Box.Open("switch:1:snmp", value(t, d, `SELECT snmp_community_enc FROM switches WHERE id = 1`)); err != nil || got != community {
		t.Errorf("SNMP community does not open: %v", err)
	}
	expect(t, d, `1|1|peering|001122334455|2022-07-01T12:00:00Z|{"autonegSupported":true,"type":"10GbaseLR"}`+"\n2|-|peering|-|-|{}\n3|3|core|-|-|{}\n4|4|unset|-|-|{}\n6|6|core|-|-|{}\n7|7|peering|-|-|{}",
		`SELECT id, if_index, role, mac, last_change_at, mau FROM switch_ports ORDER BY id`)
	expect(t, d, "10|peering-lan|0|1\n11|peering-lan-11|1|0\n12|quarantine|0|0", `SELECT id, config_name, private, export_ixf FROM vlans ORDER BY id`)
	expect(t, d, "10|4|192.0.2.0/24\n10|6|2001:db8::/64", `SELECT vlan_id, family, prefix FROM subnets ORDER BY family`)
	expect(t, d, "1|10|192.0.2.1\n2|10|192.0.2.2\n3|10|192.0.2.3\n8|10|192.0.2.8\n9|10|2001:db8::1\n11|12|2001:db8::3\n12|12|192.0.2.4", `SELECT id, vlan_id, address FROM ip_addresses ORDER BY id`)
	expect(t, d, "20010DB8000000000000000000000001", `SELECT hex(sort_key) FROM ip_addresses WHERE id = 9`)

	// Ports
	expect(t, d, "1|2|Port-channel |5|1|1|-\n2|3|-|-|0|0|9000\n3|1|-|-|0|0|-\n4|1|-|-|0|0|-\n6|5|-|-|0|0|-", `SELECT id, member_id, name, lag_number, lag, tagged, mtu FROM ports ORDER BY id`)
	expect(t, d, "1|1|1|connected|10000|-|full|1|-\n2|2|7|connected|1000|500|half|0|1\n3|3|3|connected|-|-|full|1|-\n4|4|6|notconnected|-|-|full|1|-\n6|6|-|quarantine|1000|-|full|1|-",
		`SELECT id, port_id, switch_port_id, state, speed_mbps, rate_limit_mbps, duplex, autoneg, fanout_link_id FROM port_links ORDER BY id`)
	expect(t, d, "1|10|1|1|1|9|200|200|1|1|1\n2|10|1|2|0|-|-|-|1|0|0\n3|12|1|12|1|11|-|-|0|1|0\n4|10|0|-|0|-|-|-|0|0|0",
		`SELECT id, vlan_id, ipv4_enabled, ipv4_id, ipv6_enabled, ipv6_id, ipv4_max_prefixes, ipv6_max_prefixes, rs_client, irr_filter, as112_client FROM port_vlans ORDER BY id`)
	if got, err := o.Box.Open("port_vlan:1:ipv4_md5", value(t, d, `SELECT ipv4_md5_enc FROM port_vlans WHERE id = 1`)); err != nil || got != md5Key {
		t.Errorf("MD5 key does not open: %v", err)
	}
	expect(t, d, "1|1|00aabbccddee\n5|3|00aabbccddee", `SELECT id, port_vlan_id, mac FROM port_macs ORDER BY id`)
	expect(t, d, "1|10|00aabbccddee|2022-07-01T11:00:00Z", `SELECT port_id, vlan_id, mac, last_seen FROM learned_macs`)
	expect(t, d, "00aabb|Maker", `SELECT prefix, organisation FROM oui`)
	expect(t, d, "1|192.0.2.200|6343", `SELECT id, ip, udp_port FROM sflow_targets`)
	expect(t, d, "ecmp|Backbone|10.1.0.0/31", `SELECT kind, graph_title, subnet FROM core_bundles`)
	expect(t, d, "1|3|4|-", `SELECT id, link_a_id, link_b_id, subnet FROM core_links`)
	expect(t, d, `1|{"flowControl":"none","parity":"none","speed":9600,"stopBits":1}`+"\n1 (2)|{}", `SELECT port, serial_settings FROM console_connections ORDER BY id`)
	expect(t, d, "2|Router", `SELECT member_id, name FROM equipment`)

	// Cross-connects
	expect(t, d, "smf|lc|duplex|no|front|Behind <R1>", `SELECT cable, connector, colo_numbering, default_chargeable, mounted, notes FROM patch_panels`)
	expect(t, d, "41|2|42|connected|-|-|2020-02-01|-\n42|1|-|connected|1|2|2020-02-01|code42\n43|5|-|awaiting_xconnect|7|3|2021-01-01|code43\n44|4|-|available|-|-|-|-",
		`SELECT id, number, pair_of_id, state, switch_port_id, member_id, state_changed_on, loa_code FROM patch_ports ORDER BY id`)
	expect(t, d, "R&D|yes|member", `SELECT notes, chargeable, owned_by FROM patch_ports WHERE id = 42`)
	expect(t, d, "5|42|2|Alpha Networks|2019-01-01T09:00:00Z\n6|41|2|Alpha Networks|2019-01-01T09:00:00Z\n7|43|-|Long Gone Ltd|2016-01-01T09:00:00Z", `SELECT id, patch_port_id, member_id, member_name, archived_at FROM patch_history ORDER BY id`)
	expect(t, d, `PPP-00042|F1/2|PP1|Data Centre|Old "link"|2019-01-01|ixp`, `SELECT snapshot->>'reference', snapshot->>'name', snapshot->>'panel', snapshot->>'facility', snapshot->>'notes', snapshot->>'ceasedOn', snapshot->>'ownedBy' FROM patch_history WHERE id = 5`)
	expect(t, d, "5|-|ceased\n6|5|moved\n7|-|moved", `SELECT id, lead_id, cause FROM patch_history ORDER BY id`)
	expect(t, d, "1|42|-|order.pdf|1|5\n2|42|-|photo.jpg|0|5\n4|-|5|old.pdf|0|5", `SELECT id, patch_port_id, history_id, name, private, size FROM patch_files ORDER BY id`)
	key := value(t, d, `SELECT storage_key FROM patch_files WHERE id = 2`)
	if b, err := os.ReadFile(filepath.Join(o.Into, "patch", key[:2], key)); err != nil || string(b) != "photo" {
		t.Errorf("cross-connect file: %q, %v", b, err)
	}
	expect(t, d, auth.Digest("photo"), `SELECT sha256 FROM patch_files WHERE id = 2`)

	// Routing
	expect(t, d, "4|203.0.113.0/24|2021-01-01T00:00:00Z\n6|2001:db8:1::/48|2022-07-01T11:00:00Z", `SELECT family, prefix, first_seen FROM irr_prefixes ORDER BY family`)
	expect(t, d, "64501\n4200000001", `SELECT asn FROM irr_asns ORDER BY asn`)
	expect(t, d, "4|asn|2022-07-01T11:00:00Z\n4|prefix|2022-07-02T11:00:00Z\n6|asn|2022-07-03T11:00:00Z\n6|prefix|2022-07-01T11:00:00Z", `SELECT family, kind, succeeded_at FROM irr_runs ORDER BY family, kind`)
	expect(t, d, "1|rs1-ipv4|server|bird2|2.17.1|2|https://rs1.ix.example/api|public|2022-07-01T11:00:00.000Z|2022-07-01T11:01:00.000Z|0\n"+
		"2|rs2-ipv6|server|bird3|3.1.4|1|-|public|2022-06-01T11:00:00.000Z|2022-06-01T11:00:00.000Z|1\n"+
		"3|rc1-ipv4|collector|bird1|-|-|-|operator|-|-|0\n"+
		"4|own|other|frr|9.0|-|-|operator|-|-|0\n"+
		"6|rs3-ipv4|server|bird2|2.13.1|-|-|public|-|-|0\n"+
		"7|rs4-ipv4|server|bird2|-|-|-|public|-|-|0", `SELECT id, handle, kind, software, software_version, pair_id, looking_glass_url, looking_glass_access, update_started_at, updated_at, paused FROM routers ORDER BY id`)
	expect(t, d, "1|draft|1|3|10|4|deny|-|-|-|1\n2|live|1|3|10|4|as_is|prepend1|-|-|1\n3|live|2|-|-|-|deny|-|-|-|1\n5|live|4|-|-|4|prepend2|-|203.0.113.0/24|-|1\n6|live|5|-|-|6|-|prepend3|-|-|0\n11|live|10|3|-|4|-|prepend2|-|-|1",
		`SELECT id, stage, position, peer_id, vlan_id, family, advertise, receive, advertise_prefix, receive_prefix, enabled FROM rs_rules ORDER BY id`)
	wantRules := []string{
		"Alpha, Peering LAN IPv4, all other prefixes to Beta: blocked before, passed now (rs1-ipv4, rs3-ipv4, rs4-ipv4)",
		"Alpha, Peering LAN IPv4, 203.0.113.0/24 to Beta: blocked before, passed now (rs1-ipv4, rs3-ipv4, rs4-ipv4)",
		"Alpha, Peering LAN IPv4, all other prefixes from Beta: passed, prepended 3× before, passed, prepended 1× now (rs1-ipv4, rs3-ipv4, rs4-ipv4)",
	}
	if got := slices.Sorted(slices.Values(rep.Rules)); !slices.Equal(got, slices.Sorted(slices.Values(wantRules))) {
		t.Errorf("rule changes:\n%s", strings.Join(got, "\n"))
	}
	expect(t, d, `24|47|250|50|13|[{"host":"rtr1.ix.example","port":8282},{"host":"rtr2.ix.example","port":3323}]`,
		`SELECT value->>'maxLen4', value->>'maxLen6', value->>'maxPrefixes4', value->>'maxPrefixes6', json_array_length(value->'transitAsns'), value->'rtr' FROM settings WHERE key = 'routing'`)
	expect(t, d, `{"siteName":"Example IX","timeZone":"Europe/Dublin"}`, `SELECT value FROM settings WHERE key = 'exchange'`)

	// Peering
	expect(t, d, "1|1\n2|0\n3|1\n4|1\n5|1\n6|1", `SELECT id, in_matrix FROM members ORDER BY id`)
	expect(t, d, "2|3|peered|Asked twice\n\nUp now|2022-08-01T10:00:00Z\n3|2|auto||2026-01-15T12:00:00Z", `SELECT member_id, partner_id, mark, notes, updated_at FROM peering_partners ORDER BY member_id`)
	expect(t, d, "2|3|imported|2022-08-01T10:00:00Z|3", `SELECT member_id, partner_id, kind, at, requests FROM peering_history`)
	expect(t, d, "10|1|2|2025-05-31T23:00:00Z|2026-01-10T12:00:00Z|7|192.0.2.250", `SELECT vlan_id, low_id, high_id, first_seen, last_seen, samples, agent FROM bgp_sessions`)
	expect(t, d, `{"matrixAccess":"manager"}`, `SELECT value FROM settings WHERE key = 'peering'`)
	expect(t, d, `{"exchange":"public","members":"own","pairs":"manager","switches":"operator","vlans":"operator"}`, `SELECT value FROM settings WHERE key = 'traffic'`)
	expect(t, d, `everyone`, `SELECT value->>'memberMacs' FROM settings WHERE key = 'ports'`)

	// What members exchanged by the day, with the totals in bytes
	for _, x := range []struct{ of, with, in, out, maxIn, maxOut float64 }{{2, 3, 108e9 + 1000, 1080e9 + 10_000, 20e6, 100e6}, {3, 2, 1080e9 + 10_000, 108e9 + 1000, 100e6, 20e6}} {
		end := time.Date(2026, 1, 14, 0, 0, 0, 0, time.UTC).Unix()
		points, _, _, err := o.Traffic.Pair(t.Context(), traffic.FlowView{Member: int64(x.of), Partner: int64(x.with)}, nil, traffic.Bits, traffic.Window{From: end - 3*86400, To: end, Step: 86400}, true)
		st := traffic.Summarise(points)
		if err != nil || len(points) != 2 || math.Abs(st.TotalIn-x.in*8) > 1 || math.Abs(st.TotalOut-x.out*8) > 1 || st.MaxIn != x.maxIn || st.MaxOut != x.maxOut {
			t.Errorf("member %g with %g: %v %+v", x.of, x.with, err, st)
		}
	}

	// Documents
	expect(t, d, "1|-|2|Minutes\n2|-|-|Board\n3|-|-|Loop A\n4|-|3|Loop B\n5|2|-|Contracts\n6|3|-|Not mine", `SELECT id, member_id, parent_id, name FROM document_folders ORDER BY id`)
	expect(t, d, "1|-|1|rules.txt|public|5|1\n2|-|-|changed.txt|operator|7|-\n4|-|1|Rules (4).txt|public|5|1\n5|2|5|contract.txt|manager|8|1\n6|3|-|other.txt|viewer|5|1",
		`SELECT d.id, d.member_id, d.folder_id, d.name, d.min_role, v.size, v.uploaded_by FROM documents d JOIN document_versions v ON v.document_id = d.id ORDER BY d.id`)
	key = value(t, d, `SELECT storage_key FROM document_versions WHERE document_id = 5`)
	if b, err := os.ReadFile(filepath.Join(o.Into, "documents", key)); err != nil || string(b) != "contract" {
		t.Errorf("document: %q, %v", b, err)
	}
	expect(t, d, "1|1|2|2022-07-01T11:00:00Z", `SELECT document_id, version, user_id, at FROM document_downloads`)
	if got, want := files(t, o.Into), 8; got != want {
		t.Errorf("%d files copied, want %d", got, want)
	}

	// The log keeps what happened but none of the secrets it used to hold.
	expect(t, d, `1|1|update|port_vlan|1|-|{"ipv4bgpmd5secret":["(hidden)","(hidden)"],"ipv4canping":[0,1]}`+"\n"+
		`2|-|create|user|2|2|{"custid":[null,2],"email":[null,"bob@alpha.example"],"extra":[null,{"api_token":"(hidden)"}],"password":[null,"(hidden)"]}`+"\n"+
		`3|1|delete|member|66|-|{"name":["Long Gone Ltd",null]}`+"\n"+
		`4|-|import|database|-|-|{}`, `SELECT id, actor_id, action, entity, entity_id, member_id, changes FROM audit_log ORDER BY id`)

	// No secret may appear in readable form anywhere, nor in the report.
	report := text(t, rep)
	for _, s := range []string{plainKey, community, md5Key, seed, "hunter2", "do-not-read-me", tokenSecret} {
		if strings.Contains(report, s) {
			t.Errorf("the report holds the secret %q", s)
		}
		for table := range strings.SplitSeq(value(t, d, `SELECT name FROM sqlite_master WHERE type = 'table'`), "\n") {
			if strings.Contains(value(t, d, `SELECT * FROM `+table), s) {
				t.Errorf("table %s holds %q in readable form", table, s)
			}
		}
	}
	for _, want := range []string{
		"company_registration_detail: 1 × belongs to no member (2)", "customer_to_users: 1 × grants no known privilege (4)",
		"api_keys: 1 × has expired (3)", "api_keys: 1 × the key is too short to be safe; create a new one (4)", "api_keys: 1 × identifier or digest is damaged (5)", "vlaninterface: 1 × IPv4 MD5 key holds a character BIRD cannot read",
		"vlaninterface: 1 × IPv6 MD5 key is longer than 80 bytes, which crashes BIRD 3. The session is left out of the router configuration until the key is changed (1)",
		"route_server_filters_prod: 1 × names a missing peer or VLAN (3)", "docstore_files: 1 × file is missing in the older installation (3)", "docstore_files: 1 × file differs from the checksum recorded for it; imported as found (2)",
		"sessions: 1 × everyone signs in again", "nameless_extra: 2 × Peerloom has no place for this data", "Table nameless_extra holds 2 rows that were not imported",
		"peering_manager: 1 × joined with an earlier entry about the same member (3)", "peering_manager: 1 × names a missing member (4)", "peering_manager: 1 × is about the member itself (5)",
		"bgp_sessions: 1 × is the same session seen from the other side (2)", "bgp_sessions: 1 × was last seen more than 60 days ago (3)", "bgp_sessions: 1 × names addresses that are missing or on different VLANs (4)", "bgp_sessions: 1 × names an address that nobody uses any more (5)",
		"The older setting PEERING_MATRIX_LOOKBACK_DAYS was not a usable number", "p2p_daily_stats: 1 × names a member that is gone (4)", "p2p_daily_stats: 1 × is about the member itself (5)", "for the days from 2026-01-12 to 2026-01-13", "run peerloom read-sflow on the machine", "Where its configuration says nothing, the defaults of Peerloom apply", "Local times were read as Europe/Dublin",
		"The older setting IXP_DEFAULT_MAXPREFIXES_V4 was not a usable number", "BIRD 1 is no longer supported. Upgrade these routers to BIRD 2.14 or newer and change their software: rc1-ipv4.",
		"Upgrade first: rs3-ipv4.", "They used the template for older releases and name none: rs4-ipv4.",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the report does not say %q\n%s", want, report)
		}
	}
	if strings.Contains(report, "traffic_daily") {
		t.Error("the report lists an empty table")
	}
}

// TestImportedAccounts signs in the way people and scripts will after the
// move, and checks that nobody ends up with more than they had.
func TestImportedAccounts(t *testing.T) {
	hash := bcryptAs("$2y$")
	src := edgeCases().
		with("user", []any{10, 2, "manager", hash, "m@alpha.example", "", "", 0, nil, nil, nil, nil}, []any{11, 3, "viewer", hash, "v@beta.example", "", "", 0, nil, nil, nil, nil},
			[]any{12, 6, "former", hash, "f@gone.example", "", "", 0, nil, nil, nil, nil}, []any{13, 2, "locked", hash, "l@alpha.example", "", "", 1, nil, nil, nil, nil}).
		with("customer_to_users", []any{10, 2, 10, 2, nil, nil, nil}, []any{11, 3, 11, 1, nil, nil, nil}, []any{12, 6, 12, 2, nil, nil, nil}, []any{13, 2, 13, 2, nil, nil, nil}).
		with("api_keys", []any{10, 10, strings.Repeat("m", 48), nil, nil, nil, nil, "", nil, nil}, []any{11, 11, strings.Repeat("v", 48), nil, nil, nil, nil, "", nil, nil},
			[]any{12, 12, strings.Repeat("f", 48), nil, nil, nil, nil, "", nil, nil}, []any{13, 13, strings.Repeat("l", 48), nil, nil, nil, nil, "", nil, nil})
	o := target(t)
	if err := run(t.Context(), o, src, &Report{}); err != nil {
		t.Fatal(err)
	}
	s := &identity.Service{DB: o.DB, Box: o.Box, Now: func() time.Time { return now }}

	login := func(user, pw string) (*identity.Principal, error) {
		_, p, err := s.Login(t.Context(), identity.Attempt{Username: user, Password: pw, IP: "192.0.2.1"})
		return p, err
	}
	for user, pw := range map[string]string{"bob": "hunter2", "carol": password, "former": password, "locked": password, "manager": "wrong", "nobody": password} {
		if p, err := login(user, pw); err == nil {
			t.Errorf("%s signed in as %+v", user, p)
		}
	}
	admin, err := login("admin", password)
	if err != nil || admin.Role != identity.Operator || !admin.Pending || admin.CanSee(2) {
		t.Fatalf("the operator must still prove the second factor: %+v, %v", admin, err)
	}
	code, err := totp.At(seed, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SecondFactor(t.Context(), admin, code); err != nil {
		t.Errorf("the imported authenticator is refused: %v", err)
	}
	token, _ := newKey(tokenID, tokenSecret)
	for name, x := range map[string]struct {
		key         string
		role        identity.Role
		member      int64
		sees, sees3 bool
	}{
		"operator, current key":   {key: token, role: identity.Operator, member: 1, sees: true, sees3: true},
		"manager, older key":      {key: strings.Repeat("m", 48), role: identity.Manager, member: 2, sees: true},
		"viewer, older key":       {key: strings.Repeat("v", 48), role: identity.Viewer, member: 3, sees3: true},
		"former member":           {key: strings.Repeat("f", 48)},
		"disabled user":           {key: strings.Repeat("l", 48)},
		"expired":                 {key: strings.Replace(token, tokenID, "zzzzzzzzzzzz", 1)},
		"identifier used as key":  {key: "old-" + auth.Digest(plainKey)[:16]},
		"digest used as key":      {key: auth.Digest(plainKey)},
		"anonymous with a string": {key: strings.Repeat("?", 48)},
	} {
		p, err := s.ResolveKey(t.Context(), x.key, "192.0.2.1")
		if x.role == "" {
			if err == nil {
				t.Errorf("%s: accepted as %+v", name, p)
			}
			continue
		}
		if err != nil || p.Role != x.role || p.MemberID != x.member || p.CanSee(2) != x.sees || p.CanSee(3) != x.sees3 {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
	}
	restricted := strings.Repeat("restricted", 4)
	if _, err := s.ResolveKey(t.Context(), restricted, "192.0.2.1"); err == nil {
		t.Error("the key of a disabled user works")
	}
	if _, err := o.DB.Exec(`UPDATE users SET disabled = 0 WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveKey(t.Context(), restricted, "192.0.2.1"); err != nil {
		t.Errorf("the restricted key fails from inside: %v", err)
	}
	if _, err := s.ResolveKey(t.Context(), restricted, "198.51.100.1"); err == nil {
		t.Error("the restricted key works from outside")
	}
}

func TestNothingIsKeptOnFailure(t *testing.T) {
	dup := []any{9, 6, 10, 1, 1, "", nil, 0, nil, "", 0, 0, 0, 0, nil, 0}
	for name, x := range map[string]struct {
		src  memory
		want string
	}{
		"an address used twice":  {edgeCases().with("vlaninterface", dup), "192.0.2.1 is used by the VLAN interfaces 1 and 9"},
		"a username used twice":  {edgeCases().with("user", []any{20, 2, "ADMIN", "", "x@alpha.example", "", "", 0, nil, nil, nil, nil}), "the users 1 and 20 have the same username"},
		"a VLAN without a tag":   {edgeCases().with("vlan", []any{13, 1, "Broken", 5000, "broken", 0, 0, 0, 0}), `VLAN 13 (Broken) has the tag "5000"`},
		"an unreadable seed":     {edgeCases().with("user_2fa", []any{3, 3, 1, "eyJpdiI6", 0}), "user 3 has two-factor sign-in with a seed that cannot be read"},
		"a lost connection":      {memory{defs: edgeCases().defs, broken: "log"}, "connection lost"},
		"another database":       {edgeCases().without("cust"), "it lacks table cust"},
		"a much older database":  {memory{defs: renamed(edgeCases().defs, "routers", "template", "tmpl")}, "column routers.template"},
		"files of another place": {memory{defs: moved(edgeCases().defs)}, "none of the 10 files the database names was found below"},
		"two primary keys alike": {edgeCases().with("contact", []any{1, 2, "Twin", "", ""}), "store in contacts"},
	} {
		t.Run(name, func(t *testing.T) {
			o := target(t)
			o.Files = oldInstallation(t)
			before := dump(t, o.DB)
			rep := &Report{}
			err := run(t.Context(), o, x.src, rep)
			if err == nil || !strings.Contains(err.Error(), x.want) {
				t.Fatalf("error %v, want %q", err, x.want)
			}
			if after := dump(t, o.DB); after != before {
				t.Errorf("the database changed:\n%s", after)
			}
			if n := files(t, o.Into); n > 0 {
				t.Errorf("%d files were left behind", n)
			}
			if !rep.Failed || !strings.Contains(text(t, rep), "nothing was kept") {
				t.Error("the report does not say that it failed")
			}
		})
	}
}

// moved points every file entry somewhere else.
func moved(defs []def) []def {
	defs = slices.Clone(defs)
	for i, d := range defs {
		at := slices.IndexFunc(strings.Split(d.cols, ", "), func(c string) bool {
			return strings.HasPrefix(c, "storage_location ") || strings.HasPrefix(c, "path ")
		})
		if at < 0 {
			continue
		}
		defs[i].rows = nil
		for _, r := range d.rows {
			r = slices.Clone(r)
			r[at] = "elsewhere"
			defs[i].rows = append(defs[i].rows, r)
		}
	}
	return defs
}

func renamed(defs []def, table, from, to string) []def {
	defs = slices.Clone(defs)
	for i := range defs {
		if defs[i].name == table {
			defs[i].cols = strings.Replace(defs[i].cols, from+" ", to+" ", 1)
		}
	}
	return defs
}

func dump(t *testing.T, d *sql.DB) string {
	t.Helper()
	b := &strings.Builder{}
	for table := range strings.SplitSeq(value(t, d, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`), "\n") {
		fmt.Fprintf(b, "%s: %s\n", table, value(t, d, `SELECT * FROM `+table))
	}
	return b.String()
}

func TestTargetMustBeEmpty(t *testing.T) {
	o := target(t)
	if err := (&identity.Service{DB: o.DB}).Bootstrap(t.Context(), "Example IX", "operator", "op@ix.example", "a long enough password", identity.Locale{}); err != nil {
		t.Fatal(err)
	}
	err := run(t.Context(), o, edgeCases(), &Report{})
	if err == nil || !strings.Contains(err.Error(), "already holds data") {
		t.Fatalf("got %v", err)
	}
	expect(t, o.DB, "1", `SELECT count(*) FROM members`)

	o = target(t)
	if err := run(t.Context(), o, edgeCases(), &Report{}); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), o, edgeCases(), &Report{}); err == nil || !strings.Contains(err.Error(), "already holds data") {
		t.Fatalf("a second import: %v", err)
	}
}

func TestDryRunKeepsNothing(t *testing.T) {
	o := target(t)
	o.Files, o.Dry = oldInstallation(t), true
	before := dump(t, o.DB)
	dry := &Report{}
	if err := run(t.Context(), o, edgeCases(), dry); err != nil {
		t.Fatal(err)
	}
	if dump(t, o.DB) != before || files(t, o.Into) > 0 {
		t.Error("the dry run kept something")
	}
	o.Dry = false
	wet := &Report{}
	if err := run(t.Context(), o, edgeCases(), wet); err != nil {
		t.Fatal(err)
	}
	wet.DryRun = true
	if a, b := text(t, dry), text(t, wet); a != b {
		t.Errorf("the dry run reports something else:\n%s\n---\n%s", a, b)
	}
}

func TestFilesStayInside(t *testing.T) {
	root := oldInstallation(t)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "storage/docstore/link.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	old, err := openOldFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	defer old.close()
	if f, err := old.open("docstore/link.txt"); err == nil {
		f.Close()
		t.Error("a link out of the installation was followed")
	} else if errors.Is(err, fs.ErrNotExist) {
		t.Error("the link was reported as a missing file")
	}
	if _, err := old.open("docstore"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a directory was opened as a file: %v", err)
	}
	if _, err := openOldFiles(t.TempDir()); err == nil {
		t.Error("an unrelated directory was accepted")
	}
	inner, err := openOldFiles(filepath.Join(root, "storage"))
	if err != nil {
		t.Fatal(err)
	}
	defer inner.close()
	f, err := inner.open("docstore/abc.txt")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestTimeZone(t *testing.T) {
	o := target(t)
	o.Files, o.Zone = oldInstallation(t), "Asia/Tokyo"
	if err := run(t.Context(), o, edgeCases(), &Report{}); err != nil {
		t.Fatal(err)
	}
	// Given on the command line, it beats the settings file. DATETIME and
	// TIMESTAMP hold the same local time. What the clock of the database
	// server wrote does not move.
	expect(t, o.DB, "2022-07-01T03:00:00Z", `SELECT last_login_at FROM memberships WHERE id = 1`)
	expect(t, o.DB, "2022-01-01T15:00:00Z", `SELECT updated_at FROM member_notes WHERE id = 1`)
	expect(t, o.DB, "2026-01-10T12:00:00Z", `SELECT last_seen FROM bgp_sessions`)
	o = target(t)
	o.Zone = "Mars/Olympus"
	if err := run(t.Context(), o, edgeCases(), &Report{}); err == nil {
		t.Error("an unknown zone was accepted")
	}
}

func TestPolicies(t *testing.T) {
	yes := func(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
	out := func(peer int64, action, prefix string) liveRule {
		return liveRule{peer: peer, advertise: yes(action), advertiseTo: yes(prefix)}
	}
	in := func(peer int64, action, prefix string) liveRule {
		return liveRule{peer: peer, receive: yes(action), receivedAs: yes(prefix)}
	}
	for name, x := range map[string]struct {
		rules          []liveRule
		receive, small bool
		peer           int64
		prefix         string
		before, now    result
	}{
		"no rule":                      {nil, false, false, 1, "", result{true, 0}, result{true, 0}},
		"nobody except one":            {[]liveRule{out(1, "as_is", ""), out(0, "deny", "")}, false, false, 1, "", result{}, result{true, 0}},
		"nobody except one, others":    {[]liveRule{out(1, "as_is", ""), out(0, "deny", "")}, false, false, 2, "", result{}, result{}},
		"own prepend beats general":    {[]liveRule{out(0, "prepend3", ""), out(1, "prepend1", "")}, false, false, 1, "", result{true, 1}, result{true, 3}},
		"larger prepend wins":          {[]liveRule{out(1, "prepend1", ""), out(1, "prepend2", "")}, false, false, 1, "", result{true, 2}, result{true, 1}},
		"deny beats prepend":           {[]liveRule{out(0, "prepend3", ""), out(1, "deny", "")}, false, false, 1, "", result{}, result{true, 3}},
		"without large communities":    {[]liveRule{out(0, "deny", "")}, false, true, 1, "", result{true, 0}, result{}},
		"receive prepends added up":    {[]liveRule{in(0, "prepend1", ""), in(1, "prepend3", "")}, true, true, 1, "", result{true, 4}, result{true, 1}},
		"receive stops at as is":       {[]liveRule{in(0, "prepend1", ""), in(0, "as_is", ""), in(0, "deny", "")}, true, true, 1, "", result{true, 1}, result{true, 1}},
		"receive deny after a prepend": {[]liveRule{in(0, "prepend1", ""), in(0, "deny", "")}, true, true, 1, "", result{}, result{true, 1}},
		"prefix must be exact":         {[]liveRule{in(0, "deny", "203.0.113.0/24")}, true, false, 1, "", result{true, 0}, result{true, 0}},
		"named prefix":                 {[]liveRule{in(0, "deny", "203.0.113.0/24")}, true, false, 1, "203.0.113.0/24", result{}, result{}},
	} {
		if got := policyBefore(x.rules, x.receive, !x.small, x.peer, x.prefix); got != x.before {
			t.Errorf("%s: before %v, want %v", name, got, x.before)
		}
		if got := policyNow(x.rules, x.receive, x.peer, x.prefix); got != x.now {
			t.Errorf("%s: now %v, want %v", name, got, x.now)
		}
	}
}

func TestDates(t *testing.T) {
	cur := newCursor([]column{{"day", false}, {"at", false}})
	im := &importer{zone: time.UTC, now: now}
	for _, x := range []struct{ day, at, wantDay, wantAt, created string }{
		{"2019-02-28", "2019-02-28 10:11:12", "2019-02-28", "2019-02-28T10:11:12Z", "2019-02-28T10:11:12Z"},
		{"2019-02-30", "2019-02-30 10:11:12", "", "", "2026-01-15T12:00:00Z"},
		{"0000-00-00", "0000-00-00 00:00:00", "", "", "2026-01-15T12:00:00Z"},
		{"1970-01-01", "1970-01-01 00:00:00", "", "", "2026-01-15T12:00:00Z"},
		{"", "2019-02-28", "", "2019-02-28T00:00:00Z", "2019-02-28T00:00:00Z"},
		{"x", "2019-02-28 10:11:12.345678", "", "2019-02-28T10:11:12Z", "2019-02-28T10:11:12Z"},
	} {
		r := &row{cursor: cur, im: im, t: &Table{}, v: []sql.NullString{{String: x.day, Valid: true}, {String: x.at, Valid: true}}}
		if got := str(r.day("day")); got != x.wantDay {
			t.Errorf("day %q: %q", x.day, got)
		}
		if got := str(r.at("at")); got != x.wantAt {
			t.Errorf("time %q: %q", x.at, got)
		}
		if got := r.created("at"); got != x.created {
			t.Errorf("created %q: %q", x.at, got)
		}
	}
}

func TestPasswordHashes(t *testing.T) {
	argon, err := auth.Hash(t.Context(), password)
	if err != nil {
		t.Fatal(err)
	}
	for s, want := range map[string]bool{bcryptAs("$2y$"): true, bcryptAs("$2a$"): true, " " + bcryptAs("$2b$") + " ": true, argon: true, "": false, password: false, "$1$abc$def": false, "$2y$10$short": false,
		strings.Replace(bcryptAs("$2y$"), "$04$", "$99$", 1): false, "5f4dcc3b5aa765d61d8327deb882cf99": false, "$2y$10$" + strings.Repeat("é", 53): false} {
		if _, ok := passwordHash(s); ok != want {
			t.Errorf("%q: accepted %v, want %v", s, ok, want)
		}
	}
}

// What an exchange had switched off must not become public by moving.
func TestPeeringSwitchedOff(t *testing.T) {
	for value, off := range map[string]bool{"true": true, "1": true, "(true)": true, "false": false, "0": false, "": false} {
		o, rep := target(t), &Report{}
		o.Files = oldInstallation(t)
		env := "IXP_FE_FRONTEND_DISABLED_PEERING_MATRIX=" + value + "\nIXP_FE_FRONTEND_DISABLED_PEERING_MANAGER=" + value + "\n"
		if err := os.WriteFile(filepath.Join(o.Files, ".env"), []byte(env), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := run(t.Context(), o, edgeCases(), rep); err != nil {
			t.Fatal(err)
		}
		var access string
		if err := o.DB.QueryRow(`SELECT coalesce((SELECT value->>'matrixAccess' FROM settings WHERE key = 'peering'), 'public')`).Scan(&access); err != nil {
			t.Fatal(err)
		}
		out := text(t, rep)
		for _, note := range []string{"The peering matrix was switched off", "The peering manager was switched off"} {
			if strings.Contains(out, note) != off {
				t.Errorf("%q: the report on %q is wrong", value, note)
			}
		}
		if (access == "operator") != off {
			t.Errorf("%q: the matrix is open to %s", value, access)
		}
	}
}

// TestMariaDB repeats the edge cases against a real server, which has its own
// ideas about zero dates, time zones and character sets.
func TestMariaDB(t *testing.T) {
	src := edgeCases()
	cfg, exec := loadInto(t, src, "'+00:00'")
	exec("CREATE TABLE netinfo (id int) ENGINE=MyISAM")
	o := target(t)
	o.DSN, o.Files = cfg.FormatDSN(), oldInstallation(t)
	rep, err := Run(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	checkEdgeCases(t, o, rep)
	if !strings.Contains(text(t, rep), "storage engine without snapshots") {
		t.Error("the table outside the snapshot is not mentioned")
	}

	// The report is the same as from memory, apart from the lines about the server.
	mem := &Report{}
	o2 := target(t)
	o2.Files = oldInstallation(t)
	if err := run(t.Context(), o2, src, mem); err != nil {
		t.Fatal(err)
	}
	mem.Source, rep.Source, rep.Notes = "", "", mem.Notes
	if a, b := text(t, mem), text(t, rep); a != b {
		t.Errorf("the server gives another report than the fixture:\n%s\n---\n%s", a, b)
	}

	t.Run("snapshot", func(t *testing.T) {
		s, err := openMySQL(t.Context(), o.DSN, "")
		if err != nil {
			t.Fatal(err)
		}
		defer s.close()
		exec("INSERT INTO vendor (id, name) VALUES (50, 'Later')")
		if n, err := s.count(t.Context(), "vendor"); err != nil || n != 1 {
			t.Errorf("a change after the start is visible: %d rows, %v", n, err)
		}
		if _, err := s.conn.ExecContext(t.Context(), "DELETE FROM vendor"); err == nil {
			t.Error("the source accepted a write")
		}
	})
	for dsn, want := range map[string]string{
		"not a dsn": "source address",
		strings.Replace(cfg.FormatDSN(), cfg.DBName, "", 1):                    "must end with the database name",
		strings.Replace(cfg.FormatDSN(), cfg.DBName, cfg.DBName+"_missing", 1): "connect to the source",
	} {
		o := target(t)
		o.DSN = dsn
		if _, err := Run(t.Context(), o); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", dsn, err, want)
		}
	}
}

func TestReportNamesEveryTable(t *testing.T) {
	// Every table the importer reads or leaves out on purpose is in one list
	// or the other, never in both.
	o := target(t)
	rep := &Report{}
	if err := run(t.Context(), o, edgeCases(), rep); err != nil {
		t.Fatal(err)
	}
	for _, name := range slices.Sorted(maps.Keys(left)) {
		if x := rep.table(name); x != nil && x.Into != "" {
			t.Errorf("%s is imported and listed as left out", name)
		}
	}
	for _, x := range rep.Tables {
		if x.Into == "traffic.db" { // a file of its own, whose series belong to their members
			continue
		}
		if x.Into != "" && !slices.Contains(writes, x.Into) && !slices.Contains(seeded, x.Into) {
			t.Errorf("%s fills %s, which is not checked for being empty", x.Name, x.Into)
		}
	}
}

// The older system leaves members, notes, references and files on ports that
// are free again. They go to the history, so nobody inherits them (spec 04,
// 19.5, test 5).
func TestFreePortsAreCleared(t *testing.T) {
	o := target(t)
	o.Files = oldInstallation(t)
	file := "ab" + strings.Repeat("0", 62)
	src := edgeCases()
	for _, r := range [][]any{
		{50, 4, 1, 2, 1, "secret", "2020-01-01", "2020-02-01", "2021-03-04", 0, 1, nil, 10, "OLD-1", 1, "code50"},
		{51, nil, 1, nil, 1, "strand", nil, nil, nil, 0, 1, 50, 11, "OLD-1", 0, nil},
		{52, nil, 1, nil, 5, nil, nil, nil, nil, 0, 0, nil, 12, nil, 0, nil},
		{53, nil, 1, 3, 6, nil, "2020-01-01", nil, nil, 0, 0, nil, 13, nil, 0, nil},
		{54, nil, 1, 3, 7, "ask first", nil, nil, "2021-03-05", 0, 0, nil, 14, nil, 0, nil},
		{55, nil, 1, 3, 999, nil, nil, nil, nil, 0, 0, nil, 15, nil, 0, nil},
		{56, 6, 1, nil, 8, "old", nil, nil, "2021-03-06", 0, 0, nil, 16, nil, 0, nil},
		{57, nil, 1, nil, 1, nil, nil, nil, nil, 0, 0, nil, 17, nil, 1, nil},
		{58, nil, 1, nil, 7, "keep for the new rack", nil, nil, nil, 0, 0, nil, 18, nil, 0, nil},
		{59, nil, 1, nil, 7, nil, nil, nil, nil, 1, 0, nil, 19, nil, 0, nil},
		{60, nil, 1, nil, 1, "label is worn, leads to rack 7", nil, nil, "2021-03-07", 0, 0, nil, 20, nil, 0, nil},
		{61, nil, 1, nil, 6, "broken pin", nil, nil, "2021-01-01", 0, 0, nil, 21, nil, 0, nil},
		{62, nil, 1, nil, 5, "was the old uplink", nil, nil, "2021-03-08", 0, 0, nil, 22, nil, 0, nil}, // a connection did end here
	} {
		src = src.with("patch_panel_port", r)
	}
	src = src.with("patch_panel_port_file", []any{4, 50, "contract.pdf", "application/pdf", "2020-01-01 00:00:00", "admin", 5, 1, file})
	rep := &Report{Source: "the fixture"}
	if err := run(t.Context(), o, src, rep); err != nil {
		t.Fatal(err)
	}
	balanced(t, rep)
	d := o.DB
	expect(t, d, "50|available|-|-|-|-|-|-\n51|available|-|-|-|-|strand|-\n52|available|-|-|-|-|-|-\n53|broken|-|-|-|-|-|-\n54|reserved|Beta|-|-|ask first|-|-\n55|other|-|3|-|-|-|-\n56|prewired|-|-|6|old|-|-\n57|available|-|-|-|-|-|member\n58|reserved|-|-|-|keep for the new rack|-|-\n59|reserved|internal use|-|-|-|-|-\n60|available|-|-|-|label is worn, leads to rack 7|-|-\n61|broken|-|-|-|broken pin|-|-\n62|available|-|-|-|-|-|-",
		`SELECT id, state, state_reason, member_id, switch_port_id, private_notes, coalesce(notes, colo_circuit_ref, loa_code, assigned_on, connected_on), owned_by FROM patch_ports WHERE id >= 50 ORDER BY id`)
	expect(t, d, "50|2|Alpha|sw1 :: Ethernet4|secret|OLD-1|F10/11|2021-03-04|available|ceased\n51|2|Alpha|sw1 :: Ethernet4|secret|OLD-1|F10/11|2021-03-04|available|ceased\n53|3|Beta|-||||2020-01-01|broken|ceased\n62|-|-|-|was the old uplink|||2021-03-08|ceased|ceased",
		`SELECT patch_port_id, member_id, member_name, switch_port, snapshot->>'notes', snapshot->>'coloCircuitRef', CASE WHEN patch_port_id < 52 THEN snapshot->>'name' ELSE '' END, snapshot->>'ceasedOn', snapshot->>'state', cause FROM patch_history WHERE patch_port_id >= 50 ORDER BY id`)
	expect(t, d, "PPP-00051|11|1", `SELECT h.snapshot->>'reference', h.snapshot->>'number', l.patch_port_id = 50 FROM patch_history h JOIN patch_history l ON l.id = h.lead_id WHERE h.patch_port_id = 51`)
	expect(t, d, "contract.pdf|50|1", `SELECT f.name, h.patch_port_id, f.private FROM patch_files f JOIN patch_history h ON h.id = f.history_id WHERE f.name = 'contract.pdf'`)
	expect(t, d, "1", `SELECT count(*) FROM patch_leftovers`)
	expect(t, d, "55", `SELECT patch_port_id FROM patch_leftovers`)
	// A second strand can hold remarks of its own, which no history row has.
	// They stay, and show up when the pair is separated.
	if _, err := d.Exec(`UPDATE patch_ports SET pair_of_id = NULL WHERE id = 51`); err != nil {
		t.Fatal(err)
	}
	expect(t, d, "51\n55", `SELECT patch_port_id FROM patch_leftovers ORDER BY 1`)
	// What was imported from the older history keeps its number.
	expect(t, d, "42", `SELECT patch_port_id FROM patch_history WHERE id = 5`)
	report := text(t, rep)
	for _, want := range []string{
		"patch_panel_port: 3 × was not in use but still held an earlier connection; moved to the port's history (50, 53, 62)", "patch_panel_port: 3 × was not in use and held only a note; the note is an internal one now (56, 60, 61)", "patch_panel_port: 1 × was marked as removed and is free now (52)",
		"patch_panel_port: 1 × was reserved for a member; the reservation names the member as its reason now (54)",
		"patch_panel_port: 1 × was reserved with a note; the note is an internal one now (58)",
		"patch_panel_port: 1 × was reserved for internal use; the reservation names that as its reason now (59)",
		"patch_panel_port: 1 × is marked as other and still names a member; that goes to the history when the port is given out (55)",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the report does not say %q\n%s", want, report)
		}
	}
}

func TestSubstitutedDates(t *testing.T) {
	o := target(t)
	o.Files = oldInstallation(t)
	src := edgeCases().with("patch_panel_port_history", []any{8, 43, 3, "", "2017-01-01", "2017-02-03", nil, 0, 0, "Alpha Networks", "", nil, 1, "", 0, 2, nil}).
		with("patch_panel_port_history", []any{9, 43, 3, "", nil, nil, nil, 0, 0, "Alpha Networks", "", nil, 1, "", 0, 2, nil})
	rep := &Report{Source: "the fixture"}
	if err := run(t.Context(), o, src, rep); err != nil {
		t.Fatal(err)
	}
	expect(t, o.DB, "8|2017-02-03T00:00:00Z|moved\n9|2026-01-15T12:00:00Z|moved", `SELECT id, archived_at, cause FROM patch_history WHERE id IN (8, 9) ORDER BY id`)
	report := text(t, rep)
	for _, want := range []string{"patch_panel_port_history: 1 × does not say when it ended; the last date it holds was used (8)", "patch_panel_port_history: 1 × has no date; the time of the import was used (9)"} {
		if !strings.Contains(report, want) {
			t.Errorf("the report does not say %q\n%s", want, report)
		}
	}
}

func TestEqualLAGNumbers(t *testing.T) {
	o := target(t)
	o.Files = oldInstallation(t)
	src := edgeCases().with("virtualinterface", []any{7, 3, "Port-channel ", 5, 1, 1, 0, nil}).with("physicalinterface", []any{7, 4, 7, 1, 10000, "full", 0, 1, nil})
	rep := &Report{Source: "the fixture"}
	if err := run(t.Context(), o, src, rep); err != nil {
		t.Fatal(err)
	}
	want := "Two ports use the same LAG number on one switch, which the switch cannot do. Change one of them: sw1, LAG 5: port 1 (Alpha) and port 7 (Beta)."
	if !slices.Contains(rep.Actions, want) {
		t.Errorf("to do: %q", rep.Actions)
	}
	if err := run(t.Context(), target(t), edgeCases(), rep); err != nil {
		t.Fatal(err)
	}
}

// Clients that the route servers did not filter stay as they were, and the
// report names them, whether somebody decided so or nobody ever did.
func TestUnfilteredClientsAreReported(t *testing.T) {
	src := edgeCases().with("vlaninterface", []any{9, 3, 10, 0, nil, "", nil, 0, nil, "", 1, 0, 0, 0, nil, 0})
	rep := &Report{Source: "the fixture"}
	if err := run(t.Context(), target(t), src, rep); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"without a decision on IRR filtering; it stays unfiltered, as before (2)", "with IRR filtering switched off; it stays unfiltered, as before (9)"} {
		if report := text(t, rep); !strings.Contains(report, "vlaninterface: 1 × route-server client "+want) {
			t.Errorf("the report does not say %q\n%s", want, report)
		}
	}
}

// Numbers that only the older history knows are taken as well.
func TestImportedNumbersAreNotReused(t *testing.T) {
	o := target(t)
	o.Files = oldInstallation(t)
	if err := run(t.Context(), o, edgeCases(), &Report{}); err != nil {
		t.Fatal(err)
	}
	expect(t, o.DB, "67", `INSERT INTO members (name, short_name, display_name, kind) VALUES ('New', 'new', 'New', 'full') RETURNING id`)
	expect(t, o.DB, "Europe/Dublin", `SELECT value->>'timeZone' FROM settings WHERE key = 'exchange'`)
	o = target(t)
	o.Zone = "Asia/Tokyo"
	if err := run(t.Context(), o, edgeCases(), &Report{}); err != nil {
		t.Fatal(err)
	}
	expect(t, o.DB, "Asia/Tokyo", `SELECT value->>'timeZone' FROM settings WHERE key = 'exchange'`)
	o = target(t)
	rep := &Report{}
	if err := run(t.Context(), o, edgeCases(), rep); err != nil {
		t.Fatal(err)
	}
	expect(t, o.DB, "0", `SELECT count(*) FROM settings WHERE key = 'exchange'`)
	if !strings.Contains(strings.Join(rep.Actions, "\n"), "Choose the exchange's time zone under Settings") {
		t.Errorf("to do: %q", rep.Actions)
	}
	o.Zone = "Local"
	if err := run(t.Context(), o, edgeCases(), rep); err == nil {
		t.Error("the zone of this computer says nothing about the exchange")
	}
}

func TestOperatorsWithALeaveDate(t *testing.T) {
	src := edgeCases()
	i := slices.IndexFunc(src.defs, func(d def) bool { return d.name == "cust" })
	at := slices.IndexFunc(strings.Split(src.defs[i].cols, ", "), func(c string) bool { return strings.HasPrefix(c, "dateleave ") })
	rows := slices.Clone(src.defs[i].rows)
	n := slices.IndexFunc(rows, func(r []any) bool { return r[0] == 1 })
	rows[n] = slices.Clone(rows[n])
	rows[n][at] = "2026-02-01"
	src.defs[i].rows = rows
	rep := &Report{}
	if err := run(t.Context(), target(t), src, rep); err != nil {
		t.Fatal(err)
	}
	if want := "has the leave date 2026-02-01. Nobody in charge can sign in after that day. Remove the date"; !strings.Contains(strings.Join(rep.Actions, "\n"), want) {
		t.Errorf("to do: %q", rep.Actions)
	}
}

// The older system printed the day of the download on each letter and kept no
// record of it, so none may look expired right after the move.
func TestLettersCountFromTheImport(t *testing.T) {
	o, rep := target(t), &Report{}
	o.Files, o.Zone, o.Now = oldInstallation(t), "Asia/Tokyo", time.Date(2026, 1, 15, 20, 0, 0, 0, time.UTC)
	if err := run(t.Context(), o, edgeCases().with("patch_panel_port", []any{50, nil, 1, 2, 2, nil, "2025-08-01", nil, "2025-08-01", 0, 1, nil, 10, "", 0, "letter50"}), rep); err != nil {
		t.Fatal(err)
	}
	expect(t, o.DB, "2025-08-01|2026-01-16", `SELECT assigned_on, loa_issued_on FROM patch_ports WHERE id = 50`)
	expect(t, o.DB, "0", `SELECT count(*) FROM patch_ports WHERE (loa_code IS NULL) <> (loa_issued_on IS NULL)`)
	if !strings.Contains(text(t, rep), "noted no date for the letter of authority; it counts from today") {
		t.Error("the report does not say that the letters count from now on")
	}
}

// What is left out without a place here is named all the same.
func TestReportNamesSmallLosses(t *testing.T) {
	o, rep := target(t), &Report{}
	src := edgeCases().change(t, "cust", 5, "peeringmacro", "AS9").change(t, "cust", 5, "peeringmacrov6", "n/a")
	for i, d := range src.defs {
		if d.name == "contact" {
			src.defs[i] = def{d.name, d.cols + ", created_at timestamp, lastupdatedby int", [][]any{append(slices.Clone(d.rows[0]), "2020-01-01 00:00:00", 1)}}
		}
	}
	if err := run(t.Context(), o, src, rep); err != nil {
		t.Fatal(err)
	}
	expect(t, o.DB, "-|-", `SELECT as_set_v4, as_set_v6 FROM members WHERE id = 5`)
	out := text(t, rep)
	for _, want := range []string{"cust: 1 × AS-SET in peeringmacro has fewer than four letters, so the older system ignored it; left empty (5)", "When a row was created and last changed has no place here for contact. The older"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "peeringmacrov6 has fewer") {
		t.Error("n/a is not worth a line")
	}
}
