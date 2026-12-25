package legacy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"peerloom/internal/ixf"
	"peerloom/internal/settings"
)

// moveWith imports the fixture with the given .env, or without one.
func moveWith(t *testing.T, src memory, env ...string) (Options, string) {
	t.Helper()
	o, rep := target(t), &Report{}
	o.Files = oldInstallation(t)
	name := filepath.Join(o.Files, ".env")
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if len(env) > 0 {
		if err := os.WriteFile(name, []byte(strings.Join(env, "\n")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(t.Context(), o, src, rep); err != nil {
		t.Fatal(err)
	}
	return o, text(t, rep)
}

// What an exchange had closed to visitors must not become public by moving.
func TestClosedStaysClosed(t *testing.T) {
	o, out := moveWith(t, edgeCases(), "IXP_FE_CUSTOMER_DETAILS_PUBLIC=false", "IXP_API_JSONEXPORTSCHEMA_PUBLIC=(false)", `IXP_API_JSONEXPORTSCHEMA_ACCESS_KEY="let me in"`,
		"IXP_API_JSONEXPORTSCHEMA_EXCLUDE_RFC5398=false", "IXP_API_JSONEXPORTSCHEMA_EXCLUDE_RFC6996=true", "IXP_API_JSONEXPORTSCHEMA_EXCLUDE_TAGS=Big|small", `IXP_API_JSONEXPORTSCHEMA_EXCLUDE_ASNUM="65001|AS65002|x"`,
		"IXP_API_JSONEXPORTSCHEMA_EXCLUDE_IXP=false", `IXP_API_JSONEXPORTSCHEMA_EXCLUDE_SWITCH="model|serial"`, "IXP_API_JSONEXPORTSCHEMA_EXCLUDE_MEMBER=", `IXP_API_JSONEXPORTSCHEMA_EXCLUDE_INTINFO="mac_addresses | routeserver"`)
	expect(t, o.DB, `{"publicDirectory":false}`, `SELECT value FROM settings WHERE key = 'members'`)
	var got ixf.Settings
	if err := settings.Read(t.Context(), o.DB, "ixf", &got); err != nil {
		t.Fatal(err)
	}
	if got.Public || !got.HidePrivateASNs || got.HideDocumentationASNs || strings.Join(got.HideTags, " ") != "Big small" || len(got.HideASNs) != 2 || got.HideASNs[1] != 65002 ||
		strings.Join(got.HideSwitchKeys, " ") != "model" || strings.Join(got.HideSessionKeys, " ") != "mac_addresses routeserver" || len(got.HideExchangeKeys)+len(got.HideMemberKeys) != 0 {
		t.Errorf("the member export: %+v", got)
	}
	if key, err := settings.OpenSecret(t.Context(), o.DB, o.Box, "ixf.accessKey"); err != nil || key != "let me in" {
		t.Errorf("the access key is %q %v", key, err)
	}
	if strings.Contains(out, "let me in") || !strings.Contains(out, "EXCLUDE_SWITCH left out fields that cannot be left out here: serial.") || !strings.Contains(out, `EXCLUDE_ASNUM held "X"`) && !strings.Contains(out, `EXCLUDE_ASNUM held "x"`) {
		t.Errorf("the report:\n%s", out)
	}

	// Nothing written down means open, here and there.
	o, out = moveWith(t, edgeCases(), "APP_TIMEZONE=UTC", "IXP_API_JSONEXPORTSCHEMA_ACCESS_KEY=false")
	expect(t, o.DB, "0", `SELECT count(*) FROM settings WHERE key IN ('ixf', 'members')`)
	if strings.Contains(out, "were not read") {
		t.Errorf("the report:\n%s", out)
	}
	if _, out = moveWith(t, edgeCases()); !strings.Contains(out, "The settings of the older system were not read") {
		t.Errorf("without .env the report says nothing about what is open:\n%s", out)
	}
}

// The looking glass was off unless somebody had switched it on, although every
// router said "public". What the routers said is kept for the day it is opened.
func TestLookingGlassStaysClosed(t *testing.T) {
	for env, want := range map[string]struct{ open, told string }{
		"":                 {"0", "Without them, members cannot set route-server rules, see their filtered routes or use the looking glass"},
		"APP_TIMEZONE=UTC": {"0", "The looking glass was switched off"},
		"IXP_FE_FRONTEND_DISABLED_LOOKING_GLASS=(true)": {"0", "The looking glass was switched off"},
		"IXP_FE_FRONTEND_DISABLED_LOOKING_GLASS=false":  {"1", ""},
	} {
		given := []string{env}
		if env == "" {
			given = nil
		}
		o, out := moveWith(t, edgeCases(), given...)
		expect(t, o.DB, want.open, `SELECT coalesce((SELECT value->>'lookingGlass' FROM settings WHERE key = 'routing'), 1)`)
		expect(t, o.DB, "public public operator", `SELECT group_concat(looking_glass_access, ' ') FROM (SELECT looking_glass_access FROM routers WHERE id IN (1, 2, 3) ORDER BY id)`)
		if want.told != "" && !strings.Contains(out, want.told) || want.told == "" && strings.Contains(out, "looking glass was") {
			t.Errorf("%q: the report should say %q\n%s", env, want.told, out)
		}
	}
}

// Two numbers that make a range are taken together, or not at all. The older
// system stopped before the second.
func TestOlderRanges(t *testing.T) {
	const start, end, bad = "IXP_FE_CHANNELGROUP_START=", "IXP_FE_CHANNELGROUP_END=", "no range"
	for env, want := range map[string]string{
		start + "500": "500 999", end + "800": "1 799", start + "100\n" + end + "300": "100 299", start + "10\n" + end + "11": "10 10", start + "\n" + end: "",
		start + "10\n" + end + "10": bad,
		start + "2000":              bad, start + "0": bad, end + "many": bad, start + "10\n" + end + "70000": bad,
	} {
		o, out := moveWith(t, edgeCases(), env)
		if strings.Contains(out, "are no range that can be used here") != (want == bad) {
			t.Errorf("%q: %s", env, out)
		}
		expect(t, o.DB, strings.TrimPrefix(want, bad), `SELECT coalesce((SELECT (value->>'lagFirst') || ' ' || (value->>'lagLast') FROM settings WHERE key = 'ports'), '')`)
	}
}

// What has a counterpart comes along, and the report names the rest.
func TestOlderSettingsAreCarriedOrNamed(t *testing.T) {
	o, out := moveWith(t, edgeCases(), `IDENTITY_EMAIL=noc@ix.example`, `IDENTITY_SUPPORT_EMAIL="${IDENTITY_EMAIL}"`, `IDENTITY_ALERTS_EMAIL=${IDENTITY_EMAIL}`, `IDENTITY_CITY='${IDENTITY_EMAIL}'`, `IDENTITY_ORGNAME="${NOBODY_KNOWS}"`,
		"IXP_FE_CUSTOMER_BILLING_UPDATES_NOTIFY=accounts@ix.example", "IXP_FE_CUSTOMER_NOTES_ONLYSENDTO=nobody", "IXP_FE_LAYER2_ADDRESSES_EMAIL_ON_CHANGE_DEST=ops@ix.example",
		"IXP_FE_LAYER2_ADDRESSES_CUST_CAN_EDIT=true", "IXP_FE_LAYER2_ADDRESSES_CUST_PARAMS_MIN_ADDRESSES=0", "IXP_FE_LAYER2_ADDRESSES_CUST_PARAMS_MAX_ADDRESSES=5",
		"IXP_FE_VLANINTERFACES_HOSTNAME_REQUIRED=false", "IXP_RESELLER_ENABLED=true", "IXP_RESELLER_RESOLD_BILLING=true", "IXP_FE_CUSTOMER_DETAILS_PUBLIC=false", `IXP_SNMP_ALLOWED_INTERFACE_TYPES="6, 161"`,
		"IXP_FE_FRONTEND_CUSTOMER_ONE=customer", "IXP_FE_CUSTOMER_NAME_FORMAT=%n", "IXP_FE_LOGIN_HISTORY_ENABLED=false", "SESSION_LIFETIME=60", "PEERING_MANAGER_TESTMODE=true", "GRAPHER_BACKEND_SFLOW_ENABLED=false",
		"IXP_FE_FRONTEND_DISABLED_LOGS=true", "IXP_FE_FRONTEND_DISABLED_CONSOLE=true", "IXP_FE_FRONTEND_DISABLED_CUSTKIT=false", "DB_PASSWORD=do-not-read-me")
	for key, want := range map[string]string{
		"notify": `{"alertsTo":["noc@ix.example"],"billingTo":["accounts@ix.example"],"macsTo":["ops@ix.example"]}`,
		"ports":  `{"hostnameRequired":false,"maxMacs":5,"memberMacs":"everyone","minMacs":0}`, "members": `{"billedByReseller":true,"publicDirectory":false}`, "network": `{"interfaceTypes":[6,161]}`,
	} {
		expect(t, o.DB, want, `SELECT value FROM settings WHERE key = ?`, key)
	}
	expect(t, o.DB, "noc@ix.example|${IDENTITY_EMAIL}|${NOBODY_KNOWS}", `SELECT value->>'supportEmail', value->>'city', value->>'orgName' FROM settings WHERE key = 'exchange'`)
	section := out[strings.Index(out, "Older settings that were set"):]
	section = section[:strings.Index(section, "\n\n")]
	for _, want := range []string{"IXP_FE_FRONTEND_CUSTOMER_ONE: a member is always called a member", "IXP_FE_CUSTOMER_NAME_FORMAT: ", "IXP_FE_LOGIN_HISTORY_ENABLED: sign-ins are always recorded", "PEERING_MANAGER_TESTMODE: ",
		"IXP_FE_FRONTEND_DISABLED_CONSOLE, IXP_FE_FRONTEND_DISABLED_LOGS: this page cannot be switched off. Only operators see it"} {
		if !strings.Contains(section, "  - "+want) {
			t.Errorf("not named: %s", want)
		}
	}
	if n := strings.Count(section, "\n"); n != 5 {
		t.Errorf("%d lines, want 5:\n%s", n, section)
	}
	for _, want := range []string{"IXP_FE_CUSTOMER_NOTES_ONLYSENDTO held no mail address"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q", want)
		}
	}
	if strings.Contains(out, "eseller mode") {
		t.Errorf("reseller mode was on, but the report says\n%s", out)
	}
	if strings.Contains(out, "do-not-read-me") {
		t.Errorf("the report:\n%s", out)
	}
	if _, out := moveWith(t, edgeCases(), "APP_TIMEZONE=UTC"); strings.Contains(out, "Older settings that were set") {
		t.Errorf("nothing was set, but the report says\n%s", out)
	}
}

// Without reseller mode nobody saw who connects through whom, and nobody was
// billed through a reseller.
func TestResellerModeOff(t *testing.T) {
	const links = "These links are still entered: Beta through Alpha."
	for env, says := range map[string]string{
		"IXP_RESELLER_ENABLED=false\nIXP_RESELLER_RESOLD_BILLING=true": "Reseller mode was off", "IXP_RESELLER_RESOLD_BILLING=true": "Reseller mode was off", "": "would have said whether reseller mode was on",
	} {
		given := []string{env}
		if env == "" {
			given = nil
		}
		o, out := moveWith(t, edgeCases(), given...)
		expect(t, o.DB, "0|1|2", `SELECT (SELECT count(*) FROM settings WHERE key = 'members'), is_reseller, (SELECT reseller_id FROM members WHERE id = 3) FROM members WHERE id = 2`)
		if !strings.Contains(out, says) || !strings.Contains(out, links) {
			t.Errorf("%q: the report should say %q and %q\n%s", env, says, links, out)
		}
	}
	src := edgeCases().change(t, "cust", 3, "reseller", nil)
	if _, out := moveWith(t, src, "IXP_RESELLER_ENABLED=false"); strings.Contains(out, "eseller mode") {
		t.Errorf("no links, but the report says\n%s", out)
	}
}

// Names arrive whole, and what the older system read as nothing stays empty.
func TestOlderText(t *testing.T) {
	o, out := moveWith(t, edgeCases(), `HOST=ix.example`, `IDENTITY_LEGALNAME="OOO \"MSK-IX\"" # the "company"`, `IDENTITY_SITENAME="My \"Best\" Exchange"`, `IDENTITY_SUPPORT_HOURS="C:\\a \${HOST} ${HOST} \n"`, `IDENTITY_BILLING_HOURS='a \"b\" ${HOST}'`, `IDENTITY_SUPPORT_PHONE="open`,
		`IDENTITY_ORGNAME=null`, `IDENTITY_CITY=(empty)`, `IDENTITY_COUNTRY="(null)"`, `IDENTITY_BILLING_PHONE=false`, `APP_TIMEZONE=null`, `IXP_RPKI_RTR1_HOST=(null)`, `IXP_NO_TRANSIT_ASNS_OVERRIDE=false`, `IXP_API_JSONEXPORTSCHEMA_ACCESS_KEY="a\"b"`)
	expect(t, o.DB, `{"billingHours":"a \\\"b\\\" ${HOST}","legalName":"OOO \"MSK-IX\"","siteName":"My \"Best\" Exchange","supportHours":"C:\\a ${HOST} ix.example \\n","supportPhone":"\"open"}`, `SELECT value FROM settings WHERE key = 'exchange'`)
	expect(t, o.DB, "[]|1", `SELECT value->>'rtr', json_array_length(value->'transitAsns') > 0 FROM settings WHERE key = 'routing'`)
	if key, err := settings.OpenSecret(t.Context(), o.DB, o.Box, "ixf.accessKey"); err != nil || key != `a"b` {
		t.Errorf("the access key is %q %v", key, err)
	}
	if !strings.Contains(out, "read as UTC") {
		t.Errorf("the report:\n%s", out)
	}
}

// Every key and section here has to exist on the settings pages.
func TestCarriedSettingsExist(t *testing.T) {
	keys := []string{"network.interfaceTypes"}
	for _, m := range []map[string]string{switchesHere, addressesHere} {
		for _, key := range m {
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		if strings.HasPrefix(key, "ports.") { // has a page of its own, see TestOlderSettingsAreCarriedOrNamed
			continue
		}
		if !slices.ContainsFunc(settings.Catalogue, func(s settings.Section) bool {
			return slices.ContainsFunc(s.Fields, func(f settings.Field) bool { return f.Key == key })
		}) {
			t.Errorf("there is no setting %s", key)
		}
	}
	seen := map[string]bool{}
	for _, key := range slices.Concat(wanted, doors, registryKeys) {
		if seen[key] {
			t.Errorf("%s is read twice", key)
		}
		seen[key] = true
	}
}

func TestTwoStepRuleIsKept(t *testing.T) {
	const unsaid, kept = "Nobody has to use it here", "stays required"
	for env, want := range map[string]struct{ rule, note string }{
		"TWO_FACTOR_ENFORCE_FOR_USERS=1":                             {`{"twoStepManager":true,"twoStepOperator":true,"twoStepViewer":true}`, kept},
		"2FA_ENFORCE_FOR_USERS=2":                                    {`{"twoStepManager":true,"twoStepOperator":true}`, kept},
		"TWO_FACTOR_ENFORCE_FOR_USERS=3\n2FA_ENFORCE_FOR_USERS=1":    {`{"twoStepOperator":true}`, kept},
		"TWO_FACTOR_ENFORCE_FOR_USERS=4":                             {},
		"TWO_FACTOR_ENFORCE_FOR_USERS=1\nTWO_FACTOR_ENABLED=(false)": {},
		"APP_TIMEZONE=UTC":                                           {"", unsaid},
		"TWO_FACTOR_ENFORCE_FOR_USERS=all":                           {"", unsaid},
		"":                                                           {"", unsaid}, // no .env at all
	} {
		given := []string{env}
		if env == "" {
			given = nil
		}
		o, out := moveWith(t, edgeCases(), given...)
		if got := value(t, o.DB, `SELECT value FROM settings WHERE key = 'security'`); got != want.rule {
			t.Errorf("%s: %s, want %s", env, got, want.rule)
		}
		for _, note := range []string{unsaid, kept} {
			if strings.Contains(out, note) != (note == want.note) {
				t.Errorf("%s: the report is wrong about %q", env, note)
			}
		}
	}
}

// Where nobody was asked for a code, nobody is asked for one after the import.
func TestTwoStepOffStaysOff(t *testing.T) {
	src := edgeCases().with("user_2fa", []any{3, 3, 1, "eyJpdiI6", 0}) // a seed that cannot be read is no obstacle then
	o, out := moveWith(t, src, "2FA_ENABLED=false")
	expect(t, o.DB, "0", `SELECT count(*) FROM totp`)
	for _, want := range []string{"under My account, Security (2): admin, carol.", "2 × two-step sign-in was switched off, so nobody was asked for a code"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q\n%s", want, out)
		}
	}
	for _, env := range []string{"2FA_ENABLED=true", "APP_TIMEZONE=UTC"} {
		o, out := moveWith(t, edgeCases(), env)
		if expect(t, o.DB, "1", `SELECT count(*) FROM totp`); strings.Contains(out, "was switched off, so nobody was asked") {
			t.Errorf("%s: %s", env, out)
		}
	}
}

// The first night after the import must not delete what was imported.
func TestOldHistoryIsKept(t *testing.T) {
	o, out := moveWith(t, edgeCases(), "APP_TIMEZONE=UTC")
	expect(t, o.DB, `{"auditMonths":0,"signInMonths":0}`, `SELECT value FROM settings WHERE key = 'retention'`)
	if !strings.Contains(out, "audit log since 2022-07-01, sign-ins since 2015-07-01. None of it is deleted") {
		t.Errorf("the report:\n%s", out)
	}
	young := edgeCases()
	for _, table := range []string{"log", "user_logins", "docstore_logs"} {
		young = young.without(table)
	}
	o, out = moveWith(t, young, "APP_TIMEZONE=UTC")
	expect(t, o.DB, "0", `SELECT count(*) FROM settings WHERE key = 'retention'`)
	if strings.Contains(out, "Data retention") {
		t.Errorf("the report:\n%s", out)
	}
}
