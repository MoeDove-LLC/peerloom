package legacy

import (
	"strings"
	"testing"
)

func TestReportAboutAccess(t *testing.T) {
	const list = "Mailing lists: dev-ops, news, old, tech."
	o, out := moveWith(t, edgeCases(), "IXP_FE_FRONTEND_DISABLED_APP_PASSWORD=true", "IXP_FE_APP_PASSWORDS_MAX=5", "IXP_FE_APP_PASSWORDS_DEFAULT_ALGO=argon2id", "IXP_FE_APP_PASSWORDS_HISTORY_RETENTION_DAYS=90")
	expect(t, o.DB, `{"appPasswords":false}`, `SELECT value FROM settings WHERE key = 'security'`)
	for _, want := range []string{list, "config/mailinglists.php", `The mailing list "dev ops" is called dev-ops here.`, "Application passwords were switched off", "Application passwords came over (3)", "IXP_FE_APP_PASSWORDS_MAX: one person can have 50",
		"IXP_FE_APP_PASSWORDS_DEFAULT_ALGO: new", "app_passwords: 1 × its owner is no operator, and only operators have them (4)", "app_passwords: 1 × is stored in an unknown format (6)", "app_passwords_last_logins: 1 × is older than 90 days (2)"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q", want)
		}
	}
	if strings.Contains(out, "RETENTION_DAYS") || strings.Contains(out, "$2y$") || strings.Contains(out, oldSHA256) {
		t.Errorf("the report says too much\n%s", out)
	}
	src := edgeCases().without("app_passwords").without("app_passwords_last_logins").change(t, "user", 1, "prefs", nil).change(t, "user", 2, "prefs", nil)
	o, out = moveWith(t, src, "IXP_FE_FRONTEND_DISABLED_APP_PASSWORD=(false)")
	expect(t, o.DB, "0|0", `SELECT (SELECT count(*) FROM mailing_lists), (SELECT count(*) FROM settings WHERE key = 'security' AND value LIKE '%app%')`)
	if strings.Contains(out, "Mailing lists") || strings.Contains(out, "pplication password") {
		t.Errorf("nothing of it was used, but the report says\n%s", out)
	}
}
