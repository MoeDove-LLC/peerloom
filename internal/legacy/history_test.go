package legacy

import (
	"strings"
	"testing"
)

// The numbers that came over stay known: a file of MRTG that names a later one
// belongs to a record that was deleted before the move.
func TestNumbersOfTheOlderSystem(t *testing.T) {
	src := edgeCases().with("traffic_daily", []any{1, 2}, []any{2, 3})
	src.defs = append(src.defs, def{"traffic_daily_phys_ints", "id int, physicalinterface_id int", [][]any{{1, 1}}})
	o, out := moveWith(t, src, "GRAPHER_BACKEND_MRTG_LOGDIR=/srv/mrtg", "GRAPHER_BACKEND_SFLOW_ENABLED=true", "GRAPHER_BACKEND_SFLOW_ROOT=/srv/ixpmatrix")
	got, err := Numbers(t.Context(), o.DB)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range numbered {
		var highest int64
		if err := o.DB.QueryRow(`SELECT coalesce(max(id), 0) FROM ` + table).Scan(&highest); err != nil {
			t.Fatal(err)
		}
		if n, ok := got[table]; !ok || n != highest {
			t.Errorf("%s: %d, want %d", table, n, highest)
		}
	}
	holders, err := Holders(t.Context(), o.DB)
	if err != nil || len(holders) == 0 {
		t.Fatalf("%v %v", holders, err)
	}
	for id, h := range holders {
		var now [2]int64
		if err := o.DB.QueryRow(`SELECT p.member_id, v.vlan_id FROM port_vlans v JOIN ports p ON p.id = v.port_id WHERE v.id = ?`, id).Scan(&now[0], &now[1]); err != nil || now != h {
			t.Errorf("port VLAN %d: %v, want %v, %v", id, h, now, err)
		}
	}
	for _, want := range []string{"comes over in a step of its own, from the files of MRTG, which the older system read in /srv/mrtg.", "peerloom-run import-traffic --mrtg DIRECTORY --dry-run", "with --sflow DIRECTORY, from the directory with ipv4 and ipv6 in it, which the older system read in /srv/ixpmatrix.",
		"traffic_daily: 2 × a row covers 33 hours", "traffic_daily_phys_ints: 1 × a row covers 33 hours"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "Table traffic_daily") {
		t.Errorf("the report has the daily figures twice\n%s", out)
	}
	if _, out = moveWith(t, edgeCases(), "APP_TIMEZONE=UTC"); !strings.Contains(out, "from the files of MRTG. Copy that directory") || strings.Contains(out, "--sflow") {
		t.Errorf("without a setting:\n%s", out)
	}
	fresh := target(t)
	if got, err := Numbers(t.Context(), fresh.DB); err != nil || got != nil {
		t.Errorf("a database that was not imported: %v %v", got, err)
	}
}
