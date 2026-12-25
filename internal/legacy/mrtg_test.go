package legacy

import (
	"strings"
	"testing"
)

// MRTG begins new files when its directory or their kind changes, so what the
// older system wrote for it comes along, also where that was only its default.
func TestMRTGKeepsItsFiles(t *testing.T) {
	const told = "If you keep MRTG running, its configuration can come from Peerloom"
	for env, want := range map[string]string{
		"GRAPHER_BACKENDS=\"mrtg|sflow\"\nGRAPHER_BACKEND_MRTG_WORKDIR=/srv/mrtg\nGRAPHER_BACKEND_MRTG_DBTYPE=rrd": "/srv/mrtg rrd",
		"GRAPHER_BACKENDS=sflow|mrtg\nGRAPHER_BACKEND_MRTG_DBTYPE=log\nGRAPHER_ACCESS_IXP=0":                       "/tmp log",
		"GRAPHER_BACKENDS=mrtg": "/tmp log",
		"GRAPHER_BACKENDS=dummy\nGRAPHER_BACKEND_MRTG_WORKDIR=/srv/mrtg": "",
		"GRAPHER_BACKEND_MRTG_WORKDIR=/srv/mrtg":                         "", // no graphs of MRTG without the first line
	} {
		o, out := moveWith(t, edgeCases(), env)
		expect(t, o.DB, want, `SELECT coalesce((SELECT (value->>'mrtgWorkDir') || ' ' || (value->>'mrtgFormat') FROM settings WHERE key = 'traffic'), '')`)
		if strings.Contains(out, told) != (want != "") {
			t.Errorf("%q: %s", env, out)
		}
	}
	if _, out := moveWith(t, edgeCases()); !strings.Contains(out, "If you keep MRTG running, enter its directory") {
		t.Errorf("without .env nobody hears that the directory is unknown:\n%s", out)
	}
}
