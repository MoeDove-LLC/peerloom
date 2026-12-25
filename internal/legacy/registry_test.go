package legacy

import (
	"strings"
	"testing"

	"peerloom/internal/settings"
)

func withNumbers(rows ...[]any) memory {
	m := edgeCases()
	m.defs = append(m.defs, def{"asns", "asn bigint unsigned, name varchar(300), class varchar(16), country_code varchar(2)", rows})
	return m
}

func TestNamesOfNumbersComeOver(t *testing.T) {
	src := withNumbers([]any{15169, "Google LLC", "Content", "us"}, []any{4200000001, "Näme, \"quoted\"", "", ""}, []any{0, "Nobody", "", ""}, []any{7, "", "", "IE"})
	o, out := moveWith(t, src, "APP_TIMEZONE=UTC")
	expect(t, o.DB, "15169|Google LLC|Content|US\n4200000001|Näme, \"quoted\"||", `SELECT * FROM as_names ORDER BY asn`)
	for _, want := range []string{"2 × has no valid AS number or no name", "off until you switch it on under Settings, Lookups. The same goes for whois"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q\n%s", want, out)
		}
	}
	expect(t, o.DB, "0", `SELECT count(*) FROM settings WHERE key IN ('lookup','registry')`)
	if _, out := moveWith(t, edgeCases(), "APP_TIMEZONE=UTC"); strings.Contains(out, "Lookups") || strings.Contains(out, "RIPE") {
		t.Errorf("nothing was in use, but the report says\n%s", out)
	}
}

// What was set up for a registry and whois stays set up; the rest stays off.
func TestRegistryAccessComesOver(t *testing.T) {
	o, out := moveWith(t, edgeCases(), "IXP_RIPE_API_KEY=a2V5", "IXP_API_RIR_EMAIL_TO=auto-dbm@ripe.example", "IXP_API_RIR_EMAIL_FROM=noc@ix.example", `IXP_API_RIR_PASSWORD="so secret"`, "IXP_API_WHOIS_PREFIX_HOST=Whois.Example", "IXP_API_WHOIS_PREFIX_PORT=4343")
	expect(t, o.DB, "1|auto-dbm@ripe.example|noc@ix.example", `SELECT value->>'ripe', value->>'mailTo', value->>'replyTo' FROM settings WHERE key = 'registry'`)
	expect(t, o.DB, `{"whois":true,"whoisHost":"whois.example","whoisPort":4343}`, `SELECT value FROM settings WHERE key = 'lookup'`)
	for key, want := range map[string]string{"registry.ripeKey": "a2V5", "registry.password": "so secret"} {
		if got, err := settings.OpenSecret(t.Context(), o.DB, o.Box, key); err != nil || got != want {
			t.Errorf("%s is %q %v", key, got, err)
		}
	}
	if strings.Contains(out, "so secret") || strings.Contains(out, "a2V5") || !strings.Contains(out, "Add each object once under Administration, Registry objects") {
		t.Errorf("the report:\n%s", out)
	}
	o, out = moveWith(t, edgeCases(), "IXP_API_RIR_EMAIL_TO=nobody", "IXP_API_RIR_PASSWORD=xxxxx", "IXP_API_WHOIS_PREFIX_HOST=", "IXP_API_WHOIS_ASN_HOST=whois.example")
	expect(t, o.DB, "0", `SELECT count(*) FROM settings WHERE key IN ('lookup','registry')`)
	if !strings.Contains(out, "IXP_API_RIR_EMAIL_TO held no mail address") || strings.Contains(out, "IXP_API_RIR_PASSWORD") {
		t.Errorf("the report:\n%s", out)
	}
	// The older command could name the address itself, so it may be missing here.
	if _, out = moveWith(t, edgeCases(), "IXP_API_RIR_PASSWORD=secret-1"); !strings.Contains(out, "IXP_API_RIR_PASSWORD did not come over") || strings.Contains(out, "secret-1") {
		t.Errorf("the report:\n%s", out)
	}
}
