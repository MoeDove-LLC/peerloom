package snmp

import (
	"cmp"
	"context"
	"database/sql"
	"regexp"
	"strings"
	"time"
)

// Platform is the software and hardware behind a switch. Values that cannot
// be determined stay empty.
type Platform struct {
	Vendor    string `json:"vendor"` // matches a name in the vendors table
	Model     string `json:"model"`
	OS        string `json:"os"`
	OSVersion string `json:"osVersion"`
	OSDate    string `json:"osDate"` // 2006-01-02
	Serial    string `json:"serial"`
	Known     bool   `json:"known"` // false when only the generic values were available
}

// Each pattern names the groups it can fill: model, os, version, date.
var platforms = []struct {
	vendor, os string
	re         *regexp.Regexp
}{
	{"Arista", "EOS", regexp.MustCompile(`^Arista Networks EOS version (?P<version>\S+) running on an Arista Networks (?P<model>\S+)`)},
	{"Cisco Systems", "NX-OS", regexp.MustCompile(`(?s)^Cisco NX-OS.*?Version (?P<version>[^\s,]+).*?(?:Compiled (?P<date>\S+)|$)`)},
	{"Cisco Systems", "IOS-XR", regexp.MustCompile(`(?s)^Cisco IOS XR Software.*?Version (?P<version>[^\s,\[]+)`)},
	{"Cisco Systems", "IOS-XE", regexp.MustCompile(`(?s)^Cisco IOS Software.*?(?:IOS-XE|IOSXE|Software \[).*?Version (?P<version>[^\s,]+).*?(?:Compiled \w{3} (?P<date>\S+)|$)`)},
	{"Cisco Systems", "IOS", regexp.MustCompile(`(?s)^Cisco (?:IOS|Internetwork Operating System) Software.*?Version (?P<version>[^\s,]+).*?(?:Compiled \w{3} (?P<date>\S+)|$)`)},
	{"Juniper Networks", "JUNOS", regexp.MustCompile(`(?is)^Juniper Networks, Inc\. (?P<model>\S+) .*?kernel JUNOS (?P<version>[^\s,]+).*?(?:Build date: (?P<date>\S+)|$)`)},
	{"Extreme Networks", "EXOS", regexp.MustCompile(`(?s)^ExtremeXOS (?:\((?P<model>[^)]+)\) )?version (?P<version>\S+).*?(?: on \w{3} (?P<date>\w{3} +\d+ [\d:]+ \w+ \d{4})|$)`)},
	{"Brocade", "IronWare", regexp.MustCompile(`(?s)^Brocade (?:Communications Systems, Inc\. |Communications Systems LLC\. )?(?P<model>[^,]+), IronWare Version (?P<version>\S+).*?(?:Compiled on (?P<date>\w{3} +\d+ \d{4})|$)`)},
	{"Foundry Networks", "IronWare", regexp.MustCompile(`(?s)^Foundry Networks, Inc\. (?P<model>[^,]+), IronWare Version (?P<version>\S+).*?(?:Compiled on (?P<date>\w{3} +\d+ \d{4})|$)`)},
	{"Dell", "OS10", regexp.MustCompile(`(?s)^Dell (?:EMC )?Networking OS10.*?OS Version: (?P<version>[\w.()-]*[\w)])\.?\s.*?System Type: (?P<model>\S+)`)},
	{"Force10 Networks", "FTOS", regexp.MustCompile(`(?s)^Dell Force10.*?Application Software Version: (?P<version>\S+).*?Series: (?P<model>\S+)`)},
	{"Dell", "OS9", regexp.MustCompile(`(?s)^Dell .*?Application Software Version: *(?P<version>\S+).*?Series: *(?P<model>\S+)`)},
	{"Cumulus Networks", "Cumulus Linux", regexp.MustCompile(`^Cumulus[ -]Linux(?: version)? (?P<version>\d\S*)(?: running on (?P<model>[^\n]+))?`)},
	{"Linux", "Linux", regexp.MustCompile(`^Linux \S+ (?P<version>\d\S*)`)},
}

// enterprises maps the vendor part of sysObjectID, for devices whose
// description no pattern above understands.
var enterprises = map[string]string{
	"9": "Cisco Systems", "11": "Hewlett-Packard", "207": "Allied Telesis", "674": "Dell", "1588": "Brocade", "1916": "Extreme Networks",
	"1991": "Foundry Networks", "2011": "Huawei", "2636": "Juniper Networks", "5624": "Enterasys", "6027": "Force10 Networks", "6527": "Nokia",
	"8072": "Linux", "14988": "MikroTik", "25506": "H3C", "30065": "Arista", "40310": "Cumulus Networks",
}

// Detect names the platform from sysDescr and sysObjectID.
func Detect(descr, objectID string) Platform {
	for _, p := range platforms {
		m := p.re.FindStringSubmatch(descr)
		if m == nil {
			continue
		}
		group := func(name string) string {
			if i := p.re.SubexpIndex(name); i >= 0 {
				return clip(strings.TrimSpace(m[i]))
			}
			return ""
		}
		return Platform{Vendor: p.vendor, OS: p.os, Model: group("model"), OSVersion: group("version"), OSDate: date(group("date")), Known: true}
	}
	rest, _ := strings.CutPrefix(strings.TrimPrefix(objectID, "."), "1.3.6.1.4.1.")
	number, _, _ := strings.Cut(rest, ".")
	return Platform{Vendor: enterprises[number]}
}

func date(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	for _, layout := range []string{"2006-01-02", "02-Jan-06", "2-Jan-06", "1/2/2006", "Jan 2 2006", "Jan 2 15:04:05 MST 2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format(time.DateOnly)
		}
	}
	return ""
}

// SeedVendors adds common vendors to an installation that has none. The names
// are the ones Detect returns. Some prefixes end in a space on purpose.
func SeedVendors(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The marker keeps vendors deleted by an operator from coming back.
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO settings (key, value) VALUES ('network.vendors_seeded', 'true')`)
	if err != nil {
		return err
	}
	var have int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM vendors`).Scan(&have); err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 && have == 0 {
		for _, v := range [][3]string{
			{"Allied Telesis"}, {"Arista", "", "Port-channel"}, {"Brocade"}, {"Cisco Systems", "Cisco", "Port-channel"}, {"Cumulus Networks", "Cumulus", "bond"},
			{"Dell", "", "port-channel"}, {"Enterasys"}, {"Extreme Networks", "Extreme"}, {"Force10 Networks", "Force10", "Port-channel "}, {"Foundry Networks", "Foundry"},
			{"H3C", "", "Bridge-Aggregation"}, {"Hewlett-Packard", "HP", "Trk"}, {"Hitachi Cable", "Hitachi"}, {"Huawei", "", "Eth-Trunk"}, {"Juniper Networks", "Juniper", "ae"},
			{"Linux", "", "bond"}, {"MikroTik"}, {"MRV"}, {"Nokia", "", "lag-"}, {"Transmode"},
		} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO vendors (name, short_name, lag_prefix) VALUES (?, ?, nullif(?, ''))`, v[0], cmp.Or(v[1], v[0]), v[2]); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
