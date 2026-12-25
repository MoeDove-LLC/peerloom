package legacy

import (
	"maps"
	"net/mail"
	"slices"
	"strconv"
	"strings"
)

// Older settings that only have another name here, by what they hold.
var (
	// Smallest and largest number. usual is what the older system took when one
	// of them was not set, and past is 1 where it stopped before the second.
	rangesHere = []struct {
		old, key    [2]string
		usual       [2]int
		past        int
		least, most int
	}{
		{[2]string{"IXP_FE_LAYER2_ADDRESSES_CUST_PARAMS_MIN_ADDRESSES", "IXP_FE_LAYER2_ADDRESSES_CUST_PARAMS_MAX_ADDRESSES"}, [2]string{"ports.minMacs", "ports.maxMacs"}, [2]int{1, 2}, 0, 0, 100},
		{[2]string{"IXP_FE_CHANNELGROUP_START", "IXP_FE_CHANNELGROUP_END"}, [2]string{"ports.lagFirst", "ports.lagLast"}, [2]int{1, 1000}, 1, 1, 65535},
	}
	switchesHere = map[string]string{"IXP_FE_VLANINTERFACES_HOSTNAME_REQUIRED": "ports.hostnameRequired", "IXP_RESELLER_RESOLD_BILLING": "members.billedByReseller"}
	// Peerloom sends such mail to all operators when no address is given.
	addressesHere = map[string]string{"IDENTITY_ALERTS_EMAIL": "notify.alertsTo", "IXP_FE_CUSTOMER_BILLING_UPDATES_NOTIFY": "notify.billingTo", "IXP_FE_CUSTOMER_NOTES_ONLYSENDTO": "notify.notesTo", "IXP_FE_LAYER2_ADDRESSES_EMAIL_ON_CHANGE_DEST": "notify.macsTo"}
)

const (
	pagesOff  = "IXP_FE_FRONTEND_DISABLED_"
	portTypes = "IXP_SNMP_ALLOWED_INTERFACE_TYPES"
	resellers = "IXP_RESELLER_ENABLED"
)

// notHere are older settings that change what people see or get and have no
// counterpart, with what applies instead. usual is the value that needs no line
// in the report. Settings of the machine, such as those of the older database
// or its cache, are left out.
var notHere = []struct{ usual, what, keys string }{
	{"member", "a member is always called a member", "IXP_FE_FRONTEND_CUSTOMER_ONE"},
	{"%a (AS%i)", "how the names of members are written cannot be chosen", "IXP_FE_CUSTOMER_NAME_FORMAT"},
	{"IXP Manager", "graphs carry the name of the exchange and no other text", "IDENTITY_WATERMARK"},
	{"1", "the VLAN that pages show first cannot be chosen", "IDENTITY_DEFAULT_VLAN"},
	{"", "this page cannot be switched off. Only operators see it", pagesOff + "CONSOLE " + pagesOff + "CUSTKIT " + pagesOff + "LOGS " + pagesOff + "SETTINGS"},
	{"", "no mail is sent when an operator changes MAC addresses", "IXP_FE_LAYER2_ADDRESSES_EMAIL_ON_SUPERUSER_CHANGE"},
	{"", "the phone numbers of people are shown", "IXP_FE_USER_HIDE_MOBILE"},
	{"true", "sign-ins are always recorded. Choose how long under Settings, Data retention", "IXP_FE_LOGIN_HISTORY_ENABLED"},
	{"true", "a port always has fields for its prefix limits", "IXP_FE_VLANINTERFACES_MAX_PREFIX_ENABLED"},
	{"10", "one person can have ten API keys", "IXP_FE_API_KEYS_MAX"},
	{"1 year", "an API key lasts for one year at most", "IXP_FE_API_KEYS_MAX_EXPIRES_DURATION"},
	{"50", "one person can have 50 application passwords", "IXP_FE_APP_PASSWORDS_MAX"},
	{"1 year", "an application password lasts for one year at most", "IXP_FE_APP_PASSWORDS_MAX_EXPIRES_DURATION"},
	{"90", "the uses of an application password are kept for 90 days", "IXP_FE_APP_PASSWORDS_HISTORY_RETENTION_DAYS"},
	{"bcrypt", "new application passwords are stored as bcrypt, which every program can check. Those that came over keep their kind", "IXP_FE_APP_PASSWORDS_DEFAULT_ALGO IXP_FE_APP_PASSWORDS_USER_CAN_CHANGE"},
	{"", "a key in the address of a request is not read. It belongs in the header", "IXP_ALLOW_DEPRECATED_APIKEYS_VIA_GET"},
	{"", "addresses for operators exist only under /admin/api/v4", "UNSECURED_API_ACCESS"},
	{"", "requests to peer go to the members they are for. There is no test mode", "PEERING_MANAGER_TESTMODE"},
	{"", "a new password needs 12 characters. The other rules are fixed", "PASSWORD_POLICY_MINIMUM_LENGTH PASSWORD_POLICY_REQUIRE_NUMBERS PASSWORD_POLICY_REQUIRE_MIXED_CASE PASSWORD_POLICY_REQUIRE_SYMBOLS"},
	{"", "new passwords are compared with known leaks only when you switch that on under Settings, Sign-in rules", "PASSWORD_POLICY_REQUIRE_NOT_COMPROMISED"},
	{"", "how many wrong passwords or codes lead to a pause cannot be chosen", "AUTH_LOCKOUT_PASSWORD_ATTEMPTS AUTH_LOCKOUT_PASSWORD_ATTEMPTS_EXPIRY AUTH_LOCKOUT_MAX_LOGIN_THROTTLE AUTH_LOCKOUT_2FA_ATTEMPTS"},
	{"60", "how long a session lasts cannot be chosen", "SESSION_LIFETIME"},
	{"", "the version of the protocol to the RPKI validators cannot be chosen", "IXP_RPKI_RTR1_MIN_VERSION IXP_RPKI_RTR1_MAX_VERSION IXP_RPKI_RTR2_MIN_VERSION IXP_RPKI_RTR2_MAX_VERSION"},
	{"60", "the report about unusual changes in traffic compares a day with up to 12 weeks before", "GRAPHER_CLI_TRAFFICDIFFERENTIALS_CALC_LEN"},
}

// carriedKeys are all older settings this file reads.
var carriedKeys = func() []string {
	out := []string{portTypes, resellers, atlasEnv}
	for _, x := range rangesHere {
		out = append(out, x.old[:]...)
	}
	for _, m := range []map[string]string{switchesHere, addressesHere} {
		for old := range m {
			out = append(out, old)
		}
	}
	for _, x := range notHere {
		out = append(out, strings.Fields(x.keys)...)
	}
	return out
}()

// carriedSettings takes over what has a counterpart and was set, and names what
// has none.
func (im *importer) carriedSettings() error {
	set := map[string]map[string]any{}
	put := func(key string, v any) {
		section, name, _ := strings.Cut(key, ".")
		if set[section] == nil {
			set[section] = map[string]any{}
		}
		set[section][name] = v
	}
	for _, x := range rangesHere {
		n, given, wrong := x.usual, false, false
		for i, old := range x.old {
			if s := im.env[old]; s != "" {
				var err error
				n[i], err = strconv.Atoi(s)
				given, wrong = true, wrong || err != nil
			}
		}
		n[1] -= x.past
		if wrong || n[0] < x.least || n[1] < max(n[0], 1) || n[1] > x.most {
			im.todo("The older settings %s and %s are no range that can be used here, so they were ignored. Look at the numbers under Settings, Ports.", x.old[0], x.old[1])
		} else if given {
			put(x.key[0], n[0])
			put(x.key[1], n[1])
		}
	}
	// Off unless somebody had switched it on. The switch for the invoices meant nothing then.
	selling := !off(im.env[resellers])
	if !selling {
		if err := im.resold(); err != nil {
			return err
		}
	}
	for old, key := range switchesHere {
		if v, ok := im.env[old]; ok && (selling || key != "members.billedByReseller") {
			put(key, !off(v))
		}
	}
	// It let every user of a member change the MAC addresses, not only managers.
	if !off(im.env["IXP_FE_LAYER2_ADDRESSES_CUST_CAN_EDIT"]) {
		put("ports.memberMacs", "everyone")
	}
	for _, old := range slices.Sorted(maps.Keys(addressesHere)) {
		v := im.env[old]
		if off(v) {
			continue
		}
		if a, err := mail.ParseAddress(v); err != nil || a.Address != v {
			im.todo("The older setting %s held no mail address that can be used. Enter one under Settings, Notifications.", old)
			continue
		}
		put(addressesHere[old], []string{v})
	}
	if s := im.env[portTypes]; !off(s) {
		types := []int{}
		for _, t := range strings.Split(s, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil && n > 0 && n <= 1024 && !slices.Contains(types, n) {
				types = append(types, n)
			}
		}
		if len(types) > 0 {
			put("network.interfaceTypes", types)
		}
	}
	for section, values := range set {
		if err := im.setting(section, values); err != nil {
			return err
		}
	}
	for _, x := range notHere {
		var given []string
		for _, key := range strings.Fields(x.keys) {
			if v, ok := im.env[key]; ok && !strings.EqualFold(v, x.usual) && (x.usual == "true" || !off(v)) {
				given = append(given, key)
			}
		}
		if len(given) > 0 {
			im.rep.Settings = append(im.rep.Settings, strings.Join(given, ", ")+": "+x.what)
		}
	}
	return nil
}

// resold names the members that are still entered as connected through a reseller
// although the older system did not show that. Here its people see them.
func (im *importer) resold() error {
	rs, err := im.tx.QueryContext(im.ctx, `SELECT m.display_name || ' through ' || r.display_name FROM members m JOIN members r ON r.id = m.reseller_id ORDER BY m.id`)
	if err != nil {
		return err
	}
	defer rs.Close()
	var links []string
	for rs.Next() {
		var link string
		if err := rs.Scan(&link); err != nil {
			return err
		}
		links = append(links, link)
	}
	if len(links) > 0 {
		was := "Reseller mode was off in the older system, so nobody saw there who connects through whom."
		if im.env == nil {
			was = "The settings of the older system would have said whether reseller mode was on. If it was off, nobody saw there who connects through whom."
		}
		im.todo("%s These links are still entered: %s. Here the people of a reseller see its members on their home page, with state, ports and capacity. Look at the links, and empty Connects through in the details of a member where it is no longer true.", was, strings.Join(links, ", "))
	}
	return rs.Err()
}
