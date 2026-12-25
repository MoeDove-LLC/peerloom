package legacy

import (
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/settings"
)

const exportPrefix = "IXP_API_JSONEXPORTSCHEMA_"

// hiddenFields maps the older lists of what the member export leaves out to
// the settings here. Both use the names in the exported file.
var hiddenFields = []struct{ old, key string }{
	{exportPrefix + "EXCLUDE_IXP", "hideExchangeKeys"}, {exportPrefix + "EXCLUDE_SWITCH", "hideSwitchKeys"},
	{exportPrefix + "EXCLUDE_MEMBER", "hideMemberKeys"}, {exportPrefix + "EXCLUDE_INTINFO", "hideSessionKeys"},
}

// doors are the older settings about who gets in.
var doors = []string{"IXP_FE_CUSTOMER_DETAILS_PUBLIC", "TWO_FACTOR_ENABLED", "2FA_ENABLED", "TWO_FACTOR_ENFORCE_FOR_USERS", "2FA_ENFORCE_FOR_USERS",
	exportPrefix + "PUBLIC", exportPrefix + "ACCESS_KEY", exportPrefix + "EXCLUDE_RFC5398", exportPrefix + "EXCLUDE_RFC6996", exportPrefix + "EXCLUDE_TAGS", exportPrefix + "EXCLUDE_ASNUM"}

// off reads a switch the way PHP did, where an empty value means no.
func off(v string) bool {
	return slices.Contains([]string{"", "false", "0", "null", "empty"}, strings.Trim(strings.ToLower(v), "()"))
}

// list splits what the older system separated with bars.
func (im *importer) list(key string) (out []string) {
	if off(im.env[key]) {
		return nil
	}
	for s := range strings.SplitSeq(im.env[key], "|") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// visitorSettings keeps closed to visitors what the older system kept closed.
func (im *importer) visitorSettings() error {
	if im.env == nil {
		im.todo("If the older system kept the member export, the member directory or the peering matrix from visitors, close them again under Settings: Member export, Members and Peering. They are open at first.")
		return nil
	}
	if v, ok := im.env["IXP_FE_CUSTOMER_DETAILS_PUBLIC"]; ok && off(v) {
		if err := im.setting("members", map[string]bool{"publicDirectory": false}); err != nil {
			return err
		}
	}
	set := map[string]any{}
	for old, key := range map[string]string{"PUBLIC": "public", "EXCLUDE_RFC6996": "hidePrivateAsns", "EXCLUDE_RFC5398": "hideDocumentationAsns"} {
		if v, ok := im.env[exportPrefix+old]; ok && off(v) { // all three are on by default in both systems
			set[key] = false
		}
	}
	if key := im.env[exportPrefix+"ACCESS_KEY"]; !off(key) {
		set["accessKeyEnc"] = im.box.Seal("settings:ixf:accessKey", key)
	}
	if tags := im.list(exportPrefix + "EXCLUDE_TAGS"); len(tags) > 0 {
		set["hideTags"] = tags
	}
	if asns := im.asnList(exportPrefix+"EXCLUDE_ASNUM", strings.Join(im.list(exportPrefix+"EXCLUDE_ASNUM"), ",")); len(asns) > 0 {
		set["hideAsns"] = asns
	}
	for _, h := range hiddenFields {
		known, unknown := []string{}, []string{}
		for _, name := range im.list(h.old) {
			if slices.Contains(options("ixf."+h.key), name) {
				known = append(known, name)
			} else {
				unknown = append(unknown, name)
			}
		}
		if len(known) > 0 {
			set[h.key] = known
		}
		if len(unknown) > 0 {
			im.todo("The older setting %s left out fields that cannot be left out here: %s. Look at the result under Settings, Member export.", h.old, strings.Join(unknown, ", "))
		}
	}
	if len(set) == 0 {
		return nil
	}
	return im.setting("ixf", set)
}

// options lists what a setting may hold.
func options(key string) []string {
	for _, s := range settings.Catalogue {
		for _, f := range s.Fields {
			if f.Key == key {
				return f.Options
			}
		}
	}
	return nil
}

// twoStep reads an older setting about two-step sign-in, which has two names.
func (im *importer) twoStep(name string) (string, bool) {
	if v, ok := im.env["TWO_FACTOR_"+name]; ok {
		return v, true
	}
	v, ok := im.env["2FA_"+name]
	return v, ok
}

// twoStepOff says that nobody was asked for a code, whatever was set up before.
func (im *importer) twoStepOff() bool {
	v, ok := im.twoStep("ENABLED")
	return ok && off(v)
}

// twoStepRule carries over who has to use two-step sign-in. The older system
// demanded it from everybody unless told otherwise, which is only mentioned
// here when nobody had written it down, or the settings were not read.
func (im *importer) twoStepRule() error {
	if im.twoStepOff() {
		return nil
	}
	v, ok := im.twoStep("ENFORCE_FOR_USERS")
	least, err := strconv.Atoi(v)
	if !ok || err != nil {
		im.todo("The older system demanded two-step sign-in from everybody unless told otherwise. Nobody has to use it here until you say so under Settings, Sign-in rules.")
		return nil
	}
	set := map[string]bool{}
	for level, name := range []string{"twoStepViewer", "twoStepManager", "twoStepOperator"} {
		if level+1 >= least {
			set[name] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	im.rep.Notes = append(im.rep.Notes, "Two-step sign-in stays required for the same roles as before. Whoever does not have it sets it up after signing in.")
	return im.setting("security", set)
}

// keepHistory prevents the first night after the import from deleting history
// that the older system had kept. Somebody has to decide that.
func (im *importer) keepHistory() error {
	var limit struct{ AuditMonths, SignInMonths, DownloadMonths int }
	if err := settings.Read(im.ctx, im.tx, "retention", &limit); err != nil {
		return err
	}
	set, long := map[string]int{}, []string{}
	for _, h := range []struct {
		name, label, query string
		months             int
	}{
		{"auditMonths", "audit log", `SELECT min(at) FROM audit_log`, limit.AuditMonths},
		{"signInMonths", "sign-ins", `SELECT min(at) FROM login_events`, limit.SignInMonths},
		// The first time each person fetched a document stays in any case.
		{"downloadMonths", "repeated downloads", `SELECT min(at) FROM document_downloads WHERE id NOT IN (SELECT min(id) FROM document_downloads GROUP BY document_id, user_id)`, limit.DownloadMonths},
	} {
		var oldest sql.NullString
		if err := im.tx.QueryRowContext(im.ctx, h.query).Scan(&oldest); err != nil {
			return err
		}
		// A month more, because the housekeeping runs some time after the import.
		if at, err := time.Parse(time.RFC3339, oldest.String); err == nil && at.Before(im.now.AddDate(0, 1-h.months, 0)) {
			set[h.name] = 0
			long = append(long, fmt.Sprintf("%s since %s", h.label, at.Format(time.DateOnly)))
		}
	}
	if len(set) == 0 {
		return nil
	}
	im.todo("The history reaches further back than Peerloom keeps records by itself: %s. None of it is deleted until you choose how long to keep it, under Settings, Data retention.", strings.Join(long, ", "))
	return im.setting("retention", set)
}
