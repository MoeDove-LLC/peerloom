package legacy

import (
	"strings"
	"testing"
)

// What the older system did not offer its members does not open by moving. It
// had two functions switched off unless its .env said otherwise.
func TestFunctionsStayClosed(t *testing.T) {
	const access = `SELECT coalesce(value->>'memberRules','managers') || ' ' || coalesce(value->>'filteredRoutes',1) FROM settings WHERE key = 'routing'`
	const documents = `SELECT coalesce((SELECT value->>'open' FROM settings WHERE key = 'documents'), 1) || ' ' || (SELECT count(*) FROM documents WHERE member_id IS NULL AND min_role <> 'operator') || ' ' || (SELECT count(*) FROM documents WHERE member_id IS NOT NULL AND min_role <> 'operator')`
	const manager = `SELECT coalesce((SELECT value->>'manager' FROM settings WHERE key = 'peering'), 1)`
	o, _ := moveWith(t, edgeCases(), "IXP_FE_FRONTEND_DISABLED_RS_FILTERS=false", "IXP_FE_FRONTEND_DISABLED_FILTERED_PREFIXES=false")
	open := value(t, o.DB, documents)
	expect(t, o.DB, "managers 1", access)
	expect(t, o.DB, "1", manager)
	if strings.Contains(open, " 0") {
		t.Fatalf("the fixture has no documents of both kinds that members may read: %s", open)
	}
	all := strings.Fields(open)

	o, out := moveWith(t, edgeCases(), "APP_TIMEZONE=UTC")
	expect(t, o.DB, "nobody 0", access)
	expect(t, o.DB, open, documents)
	for _, said := range []string{"Members could not set route-server rules themselves", "which of their routes the route servers keep back"} {
		if !strings.Contains(out, said) {
			t.Errorf("the report does not say %q:\n%s", said, out)
		}
	}
	// The other routing settings stay beside them.
	expect(t, o.DB, "24", `SELECT value->>'maxLen4' FROM settings WHERE key = 'routing'`)

	for env, want := range map[string]string{
		"IXP_FE_FRONTEND_DISABLED_DOCSTORE=true":                                                    "1 0 " + all[2],
		"IXP_FE_FRONTEND_DISABLED_DOCSTORE_CUSTOMER=1":                                              "1 " + all[1] + " 0",
		"IXP_FE_FRONTEND_DISABLED_DOCSTORE=true\nIXP_FE_FRONTEND_DISABLED_DOCSTORE_CUSTOMER=(true)": "0 " + all[1] + " " + all[2],
	} {
		o, out = moveWith(t, edgeCases(), env)
		expect(t, o.DB, want, documents)
		if !strings.Contains(out, "switched off in the older installation, so only operators see") {
			t.Errorf("%s: the report says nothing about documents", env)
		}
	}
	o, _ = moveWith(t, edgeCases(), "IXP_FE_FRONTEND_DISABLED_PEERING_MANAGER=true")
	expect(t, o.DB, "0", manager)
	if _, out = moveWith(t, edgeCases()); !strings.Contains(out, "Without them, members cannot set route-server rules") {
		t.Errorf("without .env the report says nothing about what members may do:\n%s", out)
	}
}
