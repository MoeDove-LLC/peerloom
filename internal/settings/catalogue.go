package settings

import "peerloom/internal/atlas"

// Kind decides how a value is checked, stored and edited.
type Kind string

const (
	Text    Kind = "text"
	Email   Kind = "email"
	URL     Kind = "url"
	Country Kind = "country"
	Int     Kind = "int"
	Bool    Kind = "bool"
	Secret  Kind = "secret"  // sealed; can be replaced or cleared, never read back
	List    Kind = "list"    // short words, such as tag names
	Choices Kind = "choices" // any of Options
	Choice  Kind = "choice"  // exactly one of Options
	ASNs    Kind = "asns"
	Numbers Kind = "numbers"
	Emails  Kind = "emails" // a list of addresses

	TimeZone Kind = "timezone" // a name such as Asia/Shanghai
	Host     Kind = "host"     // the name or address of a server, without a port
)

// Field is one typed setting. Key is "section.name". A secret is stored under
// its name followed by "Enc", the way sealed columns end in "_enc".
type Field struct {
	Key     string   `json:"key"`
	Kind    Kind     `json:"kind"`
	Default any      `json:"default"` // nil for secrets
	Min     int      `json:"min"`     // smallest number
	Max     int      `json:"max"`     // largest number, longest text or longest list
	Options []string `json:"options,omitempty"`
	SentTo  string   `json:"-"` // for a secret: the address it is sent to, which must not change without it
}

type Section struct {
	ID     string  `json:"id"`
	Fields []Field `json:"fields"`
}

func text(key string, longest int) Field {
	return Field{Key: key, Kind: Text, Default: "", Max: longest}
}
func email(key string) Field        { return Field{Key: key, Kind: Email, Default: "", Max: 255} }
func link(key string) Field         { return Field{Key: key, Kind: URL, Default: "", Max: 255} }
func yes(key string, on bool) Field { return Field{Key: key, Kind: Bool, Default: on} }
func number(key string, def, lo, hi int) Field {
	return Field{Key: key, Kind: Int, Default: def, Min: lo, Max: hi}
}
func emails(key string) Field {
	return Field{Key: key, Kind: Emails, Default: []string{}, Max: 20}
}

// audience says who may see something. Operators always do.
func audience(key, def string, options ...string) Field {
	return Field{Key: key, Kind: Choice, Default: def, Options: options}
}
func hide(key string, options ...string) Field {
	return Field{Key: key, Kind: Choices, Default: []string{}, Max: len(options), Options: options}
}

// Catalogue lists the settings on the general settings page. Add a field here
// only together with the code that reads it. Modules with a page of their own,
// such as mail or routing, keep their rows out of this list.
var Catalogue = []Section{
	{"exchange", []Field{
		text("exchange.siteName", 100), text("exchange.legalName", 255), text("exchange.orgName", 255),
		text("exchange.city", 100), {Key: "exchange.country", Kind: Country, Default: ""}, link("exchange.website"),
		{Key: "exchange.timeZone", Kind: TimeZone, Default: "UTC", Max: 64}, {Key: "exchange.language", Kind: Choice, Default: "en", Options: []string{"en", "zh"}},
		email("exchange.supportEmail"), text("exchange.supportPhone", 64), text("exchange.supportHours", 100),
		email("exchange.billingEmail"), text("exchange.billingPhone", 64), text("exchange.billingHours", 100),
	}},
	{"ixf", []Field{
		yes("ixf.public", true), {Key: "ixf.accessKey", Kind: Secret, Max: 255},
		yes("ixf.hidePrivateAsns", true), yes("ixf.hideDocumentationAsns", true),
		{Key: "ixf.hideAsns", Kind: ASNs, Default: []uint32{}, Max: 1000}, {Key: "ixf.hideTags", Kind: List, Default: []string{}, Max: 200},
		link("ixf.lookingGlassUrl"),
		hide("ixf.hideExchangeKeys", "country", "url", "peeringdb_id", "support_email", "support_phone", "support_contact_hours", "emergency_email", "emergency_phone",
			"emergency_contact_hours", "billing_contact_hours", "billing_email", "billing_phone", "peering_policy_list"),
		hide("ixf.hideSwitchKeys", "name", "colo", "city", "country", "pdb_facility_id", "manufacturer", "model", "software"),
		hide("ixf.hideMemberKeys", "member_since", "url", "peering_policy", "member_type", "contact_email", "contact_phone", "peering_policy_url", "contact_hours"),
		hide("ixf.hideSessionKeys", "as_macro", "routeserver", "mac_addresses", "max_prefix", "service_type", "services"),
	}},
	{"documents", []Field{yes("documents.open", true), number("documents.maxMegabytes", 50, 1, 2048)}},
	{"queue", []Field{
		number("queue.routerStaleHours", 24, 1, 720), number("queue.routerStuckMinutes", 15, 1, 1440), number("queue.switchStaleMinutes", 15, 5, 1440),
		number("queue.irrStaleHours", 24, 1, 720), number("queue.leavingDays", 30, 1, 365), number("queue.keyExpiryDays", 14, 1, 90),
		yes("queue.setupList", true),
	}},
	{"retention", []Field{
		number("retention.auditMonths", 24, 0, 240), number("retention.signInMonths", 6, 0, 120), number("retention.downloadMonths", 6, 0, 120), number("retention.jobRunDays", 90, 7, 3650),
		number("retention.mailDays", 90, 7, 3650),
	}},
	{"notify", []Field{
		yes("notify.welcome", true), emails("notify.welcomeCopy"), yes("notify.notes", true), emails("notify.notesTo"),
		yes("notify.switches", true), yes("notify.irr", true), emails("notify.alertsTo"), yes("notify.billing", true), emails("notify.billingTo"),
		yes("notify.macs", true), emails("notify.macsTo"),
	}},
	{"security", []Field{
		yes("security.twoStepOperator", false), yes("security.twoStepManager", false), yes("security.twoStepViewer", false),
		yes("security.leakCheck", false), {Key: "security.leakUrl", Kind: URL, Default: "https://api.pwnedpasswords.com/range/", Max: 255},
		yes("security.appPasswords", true),
	}},
	{"members", []Field{yes("members.publicDirectory", true), yes("members.billedByReseller", false),
		// Off at first, as in the older system. A logo is refused when less of its edge than this is see-through.
		yes("members.logos", false), yes("members.logosTransparent", true), number("members.logosTransparentPercent", 20, 1, 100),
		yes("members.manrsCheck", false), {Key: "members.manrsUrl", Kind: URL, Default: "https://observatory.manrs.org/api/v2/asns", Max: 255}}},
	{"network", []Field{yes("network.membersSeePorts", true), {Key: "network.interfaceTypes", Kind: Numbers, Default: []int{6, 135, 136}, Min: 1, Max: 1024}}},
	{"traffic", []Field{
		audience("traffic.exchange", "viewer", "public", "viewer", "manager", "operator"), audience("traffic.infrastructures", "viewer", "public", "viewer", "manager", "operator"),
		audience("traffic.facilities", "viewer", "public", "viewer", "manager", "operator"), audience("traffic.vlans", "viewer", "public", "viewer", "manager", "operator"),
		audience("traffic.switches", "operator", "public", "viewer", "manager", "operator"), audience("traffic.core", "operator", "public", "viewer", "manager", "operator"),
		audience("traffic.members", "own", "public", "viewer", "manager", "own"),
		audience("traffic.latency", "own", "public", "viewer", "manager", "own"), link("traffic.smokepingUrl"),
		audience("traffic.pairs", "own", "public", "viewer", "manager", "own"),
		{Key: "traffic.flowMacs", Kind: Choice, Default: "both", Options: []string{"both", "learned", "configured"}},
		// Last, under a heading of their own that says who can leave them alone.
		{Key: "traffic.mrtgWorkDir", Kind: Text, Default: "/var/lib/mrtg", Max: 255}, {Key: "traffic.mrtgFormat", Kind: Choice, Default: "rrd", Options: []string{"rrd", "log"}},
	}},
	{"peering", []Field{
		audience("peering.matrixAccess", "public", "public", "viewer", "manager", "operator"),
		number("peering.lookbackDays", 28, 1, 365), yes("peering.manager", true), yes("peering.viewersAct", true), number("peering.requestsPerDay", 50, 1, 1000),
	}},
	{"peeringdb", []Field{
		yes("peeringdb.enabled", false), {Key: "peeringdb.url", Kind: URL, Default: "https://www.peeringdb.com/api", Max: 255}, {Key: "peeringdb.apiKey", Kind: Secret, Max: 255, SentTo: "peeringdb.url"},
		// Sign-in does not depend on the lookups above. Its addresses are fixed in the
		// code (internal/api/people_peeringdb.go), so the secret needs no SentTo.
		yes("peeringdb.signIn", false), text("peeringdb.clientId", 255), {Key: "peeringdb.clientSecret", Kind: Secret, Max: 255},
		{Key: "peeringdb.newPeople", Kind: Choice, Default: "viewer", Options: []string{"viewer", "manager", "none"}},
	}},
	{"lookup", []Field{
		yes("lookup.names", false), {Key: "lookup.namesUrl", Kind: URL, Default: "https://bgp.tools/asns.csv", Max: 255}, email("lookup.contact"),
		yes("lookup.whois", false), {Key: "lookup.whoisHost", Kind: Host, Default: "bgp.tools", Max: 253}, number("lookup.whoisPort", 43, 1, 65535),
	}},
	{"registry", []Field{
		// The addresses of the RIPE database are fixed in the code (internal/registry/ripe.go),
		// so its keys need no SentTo.
		yes("registry.ripe", false), {Key: "registry.ripeKey", Kind: Secret, Max: 255}, {Key: "registry.ripeTestKey", Kind: Secret, Max: 255},
		email("registry.mailTo"), {Key: "registry.password", Kind: Secret, Max: 255, SentTo: "registry.mailTo"}, email("registry.replyTo"),
	}},
	// Nothing is asked of RIPE Atlas before there is a key. Its address is fixed in
	// the code (internal/atlas), so the key needs no SentTo.
	{"atlas", []Field{{Key: "atlas.apiKey", Kind: Secret, Max: 255}, number("atlas.maxCredits", 10_000, 2*atlas.Credits, 1_000_000), yes("atlas.membersSee", false)}},
}
