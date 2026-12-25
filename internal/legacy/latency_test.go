package legacy

import (
	"strings"
	"testing"
)

func TestLatencySettings(t *testing.T) {
	const access, url, backends = "GRAPHER_ACCESS_LATENCY=", "GRAPHER_BACKEND_SMOKEPING_URL=", "GRAPHER_BACKENDS=\"mrtg|sflow|smokeping\"\n"
	for env, want := range map[string]struct{ setting, says string }{
		"APP_TIMEZONE=UTC": {"|", ""},
		access + "0":       {"public|", ""}, access + "1": {"viewer|", ""}, access + "2": {"manager|", ""}, access + "3": {"own|", ""}, access + "own_graphs_only": {"own|", ""},
		backends + url + "https://ping.ix.example/smokeping/":                             {"|https://ping.ix.example/smokeping", "come from your Smokeping as before"},
		"GRAPHER_BACKEND_SMOKEPING_ENABLED=true\n" + url + "http://10.0.0.5/cgi":          {"|http://10.0.0.5/cgi", "come from your Smokeping as before"},
		"GRAPHER_BACKENDS=mrtg\n" + url + "https://ping.ix.example/smokeping":             {"|", ""}, // written down, not used
		"GRAPHER_BACKEND_SMOKEPING_ENABLED=true\n" + url + "http://www.example.com/smoke": {"|", "name no address"},
		backends: {"|", "name no address"},
	} {
		o, out := moveWith(t, edgeCases(), env)
		expect(t, o.DB, want.setting, `SELECT coalesce((SELECT coalesce(value->>'latency', '') || '|' || coalesce(value->>'smokepingUrl', '') FROM settings WHERE key = 'traffic'), '|')`)
		if strings.Contains(out, "Smokeping") != (want.says != "") || !strings.Contains(out, want.says) {
			t.Errorf("%q: %s", env, out)
		}
	}
}
