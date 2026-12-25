package legacy

import (
	"strings"
	"testing"

	"peerloom/internal/settings"
)

// oldAtlas is what the console commands of the older system could leave behind.
func oldAtlas() memory {
	m := edgeCases()
	const way = `[{"dst_addr":"198.51.100.9","result":[{"hop":1,"result":[{"from":"203.0.113.1","rtt":0.6},{"x":"*"}]},{"hop":2,"result":[{"from":"192.0.2.2","rtt":1.5}]},{"hop":3,"result":[{"from":"198.51.100.9","rtt":2}]}]}]`
	const round = `"[{\"dst_addr\":\"198.51.100.8\",\"result\":[{\"hop\":1,\"result\":[{\"from\":\"203.0.113.2\",\"rtt\":1}]}]}]"`
	m.defs = append(m.defs,
		def{"atlas_probes", "id bigint, cust_id int, address_v4 varchar(15), address_v6 varchar(39), v4_enabled tinyint, v6_enabled tinyint, asn int, atlas_id int, is_anchor tinyint, is_public tinyint, last_connected datetime, status varchar(255), api_data json, created_at timestamp, updated_at timestamp",
			[][]any{{1, 2, "198.51.100.8", "2001:DB8:8::8", 1, 0, 64501, 1001, 0, 1, "2021-04-01 08:00:00", "Connected", `{"id":1001}`, "2021-04-01 09:00:00", "2021-04-02 09:00:00"}, {2, 3, "198.51.100.9", nil, 1, 1, 64502, 1002, 1, 1, nil, "Connected", nil, nil, "2021-04-02 09:00:00"},
				{3, 2, "198.51.100.8", nil, 1, 0, 64501, 1001, 0, 1, nil, nil, nil, nil, "2021-04-02 09:00:00"}, {4, 99, nil, nil, 0, 0, 1, 1003, 0, 1, nil, nil, nil, nil, "2021-04-02 09:00:00"}, {5, 4, nil, nil, 0, 0, 1, 1004, 0, 1, nil, nil, nil, nil, "2021-04-02 09:00:00"}}},
		def{"atlas_runs", "id int, vlan_id int, protocol int, scheduled_at datetime, started_at datetime, completed_at datetime, created_at timestamp, updated_at timestamp",
			[][]any{{3, 10, 4, "2021-04-03 10:00:00", "2021-04-03 10:00:05", "2021-04-03 11:00:00", "2021-04-03 09:59:00", nil}, {4, 10, 6, "2021-04-04 10:00:00", nil, nil, "2021-04-04 09:00:00", nil}, {5, 77, 4, nil, nil, "2021-04-05 11:00:00", "2021-04-05 09:00:00", nil}, {6, 10, nil, nil, nil, nil, nil, nil}}},
		def{"atlas_measurements", "id int, run_id int, cust_source int, cust_dest int, atlas_id int, atlas_create datetime, atlas_start datetime, atlas_stop datetime, atlas_data json, atlas_request json, atlas_state varchar(255), created_at timestamp, updated_at timestamp",
			[][]any{{1, 3, 2, 3, 9001, "2021-04-03 10:00:06", "2021-04-03 10:05:00", "2021-04-03 10:20:00", way, `{"id":9001}`, "Stopped", nil, nil}, {2, 3, 3, 2, 9002, "2021-04-03 10:00:07", "2021-04-03 10:05:00", "2021-04-03 10:20:00", round, nil, "Stopped", nil, nil},
				{3, 3, 2, 5, 9003, "2021-04-03 10:00:08", nil, "2021-04-03 12:10:00", nil, nil, "ABANDONNED", nil, nil}, {4, 3, 5, 2, 9004, "2021-04-03 10:00:09", nil, "2021-04-03 10:20:00", `[]`, nil, "Stopped", nil, nil}, {5, 3, 3, 5, 9005, "2021-04-03 10:00:09", nil, "2021-04-03 10:20:00", `{"error":"x"}`, nil, "Stopped", nil, nil},
				{6, 3, 5, 3, nil, nil, nil, nil, nil, nil, nil, nil, nil}, {7, 3, 2, 3, 9007, nil, nil, nil, nil, nil, nil, nil, nil}, {8, 3, 2, 99, nil, nil, nil, nil, nil, nil, nil, nil, nil}, {9, 88, 2, 3, nil, nil, nil, nil, nil, nil, nil, nil, nil}, {10, 4, 2, 3, 9010, "2021-04-04 10:00:00", nil, nil, nil, nil, "Ongoing", nil, nil}, {11, 5, 2, 3, 9011, "2021-04-05 10:00:00", nil, "2021-04-05 10:30:00", nil, nil, "No suitable probes", nil, nil}}},
		def{"atlas_results", "id int, measurement_id int, routing varchar(255), path longtext, created_at timestamp, updated_at timestamp", [][]any{{1, 1, nil, `O:8:"stdClass":2:{}`, nil, nil}, {2, 5, nil, `O:8:"stdClass":2:{}`, nil, nil}}},
	)
	return m
}

func checkAtlas(t *testing.T, o Options, out string) {
	t.Helper()
	expect(t, o.DB, "2|1001|64501|198.51.100.8|2001:db8:8::8|1|0|0|2021-04-01T08:00:00Z|2021-04-02T09:00:00Z\n3|1002|64502|198.51.100.9|-|1|0|1|-|2021-04-02T09:00:00Z", `SELECT member_id, probe, asn, address_v4, address_v6, ipv4, ipv6, anchor, last_seen_at, read_at FROM atlas_probes ORDER BY probe`)
	expect(t, o.DB, "3|10|Peering LAN|4|2021-04-03T10:00:00Z|2021-04-03T10:00:05Z|-|2021-04-03T11:00:00Z\n4|10|Peering LAN|6|2021-04-04T10:00:00Z|-|2026-01-15T12:00:00Z|2026-01-15T12:00:00Z\n5|-|Not recorded|4|2021-04-05T09:00:00Z|-|-|2021-04-05T11:00:00Z",
		`SELECT id, vlan_id, vlan, family, scheduled_at, started_at, stopped_at, finished_at FROM atlas_runs ORDER BY id`)
	expect(t, o.DB, "1|done|lan|9001|198.51.100.9\n2|done|outside|9002|198.51.100.8\n3|abandoned|-|9003|\n4|no_result|-|9004|\n5|no_result|-|9005|\n6|request_failed|-|-|\n10|cancelled|-|9010|\n11|no_probes|-|9011|", `SELECT id, state, verdict, atlas_id, address FROM atlas_measurements ORDER BY id`)
	expect(t, o.DB, `[{"n":1,"from":[{"ip":"203.0.113.1","rtt":0.6}]},{"n":2,"from":[{"ip":"192.0.2.2","rtt":1.5,"where":"lan","name":"Beta","vlan":"Peering LAN"}]},{"n":3,"from":[{"ip":"198.51.100.9","rtt":2,"where":"target","name":"Beta"}]}]`, `SELECT hops FROM atlas_measurements WHERE id = 1`)
	expect(t, o.DB, "0", `SELECT count(*) FROM atlas_runs WHERE finished_at IS NULL`) // nothing goes on by itself
	for _, said := range []string{"atlas_runs: 1 × was still open and is closed now (4)", "atlas_measurements: 1 × the answer of RIPE Atlas cannot be read; stored without a path (5)", "atlas_results: 1 × read again from the answer of RIPE Atlas (1)", "atlas_results: 1 × in a form that only the older software reads", "read again, with the addresses that members have now"} {
		if !strings.Contains(out, said) {
			t.Errorf("the report does not say %q:\n%s", said, out)
		}
	}
}

func TestAtlasComesAlong(t *testing.T) {
	o, out := moveWith(t, oldAtlas(), "APP_TIMEZONE=UTC", "ATLAS_MEASUREMENT_KEY=atlas-key")
	checkAtlas(t, o, out)
	if key, err := settings.OpenSecret(t.Context(), o.DB, o.Box, "atlas.apiKey"); err != nil || key != "atlas-key" || strings.Contains(value(t, o.DB, `SELECT value FROM settings WHERE key = 'atlas'`), "atlas-key") || !strings.Contains(out, "The key for RIPE Atlas came along") {
		t.Errorf("the key: %q %v\n%s", key, err, out)
	}
	if o, out = moveWith(t, edgeCases(), "ATLAS_MEASUREMENT_KEY="); value(t, o.DB, `SELECT count(*) FROM settings WHERE key = 'atlas'`) != "0" || strings.Contains(out, "RIPE Atlas") {
		t.Errorf("without a key:\n%s", out)
	}
}

func TestAtlasFromServer(t *testing.T) {
	cfg, _ := loadInto(t, oldAtlas(), "'+00:00'")
	o := target(t)
	o.DSN, o.Zone = cfg.FormatDSN(), "UTC"
	rep, err := Run(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	balanced(t, rep)
	checkAtlas(t, o, text(t, rep))
}
