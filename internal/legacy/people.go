package legacy

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"peerloom/internal/auth"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
)

// facts are lookups that later steps need from earlier ones.
type facts struct {
	member     map[int64]memberFact
	membership map[int64][2]int64            // id → user, member
	byUser     map[int64]map[int64]linkFact  // user → member → membership
	current    map[int64]int64               // user → member they acted for
	readNotes  map[int64]map[int64]time.Time // user → member (0 for all) → when they last read its notes
	watching   map[int64][2][]int64          // user → members and notes they watch
	portMember map[int64]int64
	portVLANs  map[int64][]int64              // port → VLANs, for data the older system did not tie to one
	attached   map[int64]int64                // attachment → VLAN
	address    map[int]map[int64]*addressFact // by family and older id
	pool       map[spot]*addressFact
	coreSide   map[int64]int64 // core interface → link
	strandOf   map[int64]int64 // archived second strand → first
	missing    int             // files
	rpki       bool            // some router checks RPKI
	vlanName   map[int64]string
	answers    map[string]map[int64]bool // mailing list → user → wants it

	lastAddress int64
}

type memberFact struct {
	name     string
	asn      int64
	internal bool
}

type linkFact struct {
	id   int64
	role string
}

func newFacts() facts {
	return facts{member: map[int64]memberFact{}, membership: map[int64][2]int64{}, byUser: map[int64]map[int64]linkFact{}, current: map[int64]int64{}, readNotes: map[int64]map[int64]time.Time{}, watching: map[int64][2][]int64{},
		portMember: map[int64]int64{}, portVLANs: map[int64][]int64{}, attached: map[int64]int64{}, address: map[int]map[int64]*addressFact{4: {}, 6: {}}, pool: map[spot]*addressFact{}, coreSide: map[int64]int64{}, strandOf: map[int64]int64{}, vlanName: map[int64]string{}}
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n]))
}

func (im *importer) irrSources() error {
	return im.each("irrdbconfig", "irr_sources", func(r *row) error {
		var names []string
		for _, s := range strings.FieldsFunc(r.text("source"), func(c rune) bool { return c == ',' || c == ' ' || c == ';' }) {
			names = append(names, strings.ToUpper(s))
		}
		if len(names) == 0 {
			return r.skip("lists no source")
		}
		return im.put("irr_sources", cols{"id": r.int("id"), "host": first(r.text("host"), "whois.radb.net"), "sources": strings.Join(names, ","), "notes": r.opt("notes")})
	})
}

var (
	invoicing   = map[string]string{"EMAIL": "email", "POST": "post"}
	frequencies = map[string]string{"MONTHLY": "monthly", "2MONTHLY": "bimonthly", "QUARTERLY": "quarterly", "HALFYEARLY": "half_yearly", "ANNUALLY": "annually", "NOBILLING": "none"}
	hours       = []string{"24x7", "8x5", "8x7", "12x5", "12x7"}
	policies    = []string{"open", "selective", "mandatory", "closed"}
)

func (r *row) word(name string, codes map[string]string) string {
	s := r.text(name)
	v, ok := codes[strings.ToUpper(s)]
	if s != "" && !ok {
		r.warn("unknown value in " + name + "; left empty")
	}
	return v
}

func (im *importer) members() error {
	// Both side tables are one row per member and move into the member itself.
	company, billing := map[int64]string{}, map[int64]string{}
	if err := im.each("company_registration_detail", "members", func(r *row) error {
		company[r.int("id")] = object(map[string]any{"registeredName": r.text("registeredName"), "number": r.text("companyNumber"), "jurisdiction": r.text("jurisdiction"),
			"address1": r.text("address1"), "address2": r.text("address2"), "address3": r.text("address3"), "city": r.text("townCity"), "postcode": r.text("postcode"),
			"country": r.country("country"), "notes": r.text("notes")})
		return nil
	}); err != nil {
		return err
	}
	if err := im.each("company_billing_detail", "members", func(r *row) error {
		billing[r.int("id")] = object(map[string]any{"contactName": r.text("billingContactName"), "address1": r.text("billingAddress1"), "address2": r.text("billingAddress2"),
			"address3": r.text("billingAddress3"), "city": r.text("billingTownCity"), "postcode": r.text("billingPostcode"), "country": r.country("billingCountry"), "email": r.email("billingEmail"),
			"phone": r.text("billingTelephone"), "invoiceEmail": r.text("invoiceEmail"), "vatNumber": r.text("vatNumber"), "vatRate": r.text("vatRate"),
			"purchaseOrderRequired": r.bool("purchaseOrderRequired"), "purchaseOrderNumber": r.text("purchaseOrderNumber"),
			"invoiceMethod": r.word("invoiceMethod", invoicing), "frequency": r.word("billingFrequency", frequencies), "notes": r.text("notes")})
		return nil
	}); err != nil {
		return err
	}
	claimed := map[string]map[int64]bool{"company_registration_detail": {}, "company_billing_detail": {}}
	taken := map[string]bool{}
	sharedASN := map[int64][]string{}
	resellers := map[int64]int64{} // stored afterwards, when every member is known
	resells := map[int64]bool{}
	err := im.each("cust", "members", func(r *row) error {
		id := r.int("id")
		short := strings.ToLower(r.text("shortname"))
		if short == "" || taken[short] {
			short = fmt.Sprintf("member%d", id)
			r.warn("had no usable short name; named after its number")
		}
		taken[short] = true
		name := first(r.text("name"), short)
		display := first(r.text("abbreviatedName"), cut(name, 30))
		kind := r.code("type", map[int64]string{1: "full", 2: "associate", 3: "internal", 4: "probono"}, "", "full")
		if kind == "" {
			kind = "full"
			r.warn("had no membership type; stored as full")
		}
		// Without a status the older system treated a member as inactive.
		status := r.code("status", map[int64]string{1: "normal", 2: "not_connected", 3: "suspended"}, "", "suspended")
		if status == "" {
			status = "suspended"
			r.warn("had no status and so no service; stored as suspended")
		}
		policy := strings.ToLower(r.text("peeringpolicy"))
		if !slices.Contains(policies, policy) {
			if policy != "" {
				r.warn("unknown peering policy; stored as open")
			}
			policy = "open"
		}
		hour := strings.ToLower(r.text("nochours"))
		if !slices.Contains(hours, hour) {
			if hour != "" && hour != "0" {
				r.warn("unknown NOC hours; left empty")
			}
			hour = ""
		}
		limit4, limit6 := r.positive("maxprefixes"), r.positive("maxprefixesv6")
		if !r.has("maxprefixesv6") {
			limit6 = limit4 // what the older system's own upgrade did
		}
		asn := r.asn("autsys")
		m := memberFact{name: display, internal: kind == "internal"}
		if n, ok := asn.(int64); ok {
			m.asn = n
			sharedASN[n] = append(sharedASN[n], display)
		}
		im.member[id] = m
		if n := r.int("reseller"); n != 0 {
			resellers[id] = n
		}
		resells[id] = r.bool("isReseller")
		created := r.created("created_at", "created", "datejoin")
		regs, bills := r.int("company_registered_detail_id"), r.int("company_billing_details_id")
		v := cols{"id": id, "name": name, "short_name": short, "display_name": display, "kind": kind, "status": status, "asn": asn,
			"as_set_v4": r.asSet("peeringmacro"), "as_set_v6": r.asSet("peeringmacrov6"), "irr_source_id": r.im.link(r, "irrdb", "irrdbconfig"),
			"max_prefixes_v4": limit4, "max_prefixes_v6": limit6, "peering_policy": policy, "peering_email": r.email("peeringemail"), "website": r.opt("corpwww"),
			"noc_email": r.email("nocemail"), "noc_phone": r.opt("nocphone"), "noc_phone_24h": r.opt("noc24hphone"), "noc_hours": orNil(hour), "noc_url": r.opt("nocwww"),
			"joined_on": r.day("datejoin"), "left_on": r.day("dateleave"), "is_reseller": resells[id], "in_matrix": r.isNull("activepeeringmatrix") || r.bool("activepeeringmatrix"),
			"in_manrs": r.bool("in_manrs"), "in_peeringdb": r.bool("in_peeringdb"), "allow_peeringdb_login": !r.has("peeringdb_oauth") || r.bool("peeringdb_oauth"),
			"company": first(company[regs], "{}"), "billing": first(billing[bills], "{}"), "created_at": created, "updated_at": r.created("updated_at", "lastupdated", "created_at", "created")}
		claimed["company_registration_detail"][regs], claimed["company_billing_detail"][bills] = true, true
		return im.put("members", v)
	})
	if err != nil {
		return err
	}
	for name, details := range map[string]map[int64]string{"company_registration_detail": company, "company_billing_detail": billing} {
		for _, id := range slices.Sorted(maps.Keys(details)) {
			if !claimed[name][id] {
				t := im.rep.table(name)
				t.Written--
				t.Skipped.add("belongs to no member", strconv.FormatInt(id, 10))
			}
		}
	}
	t := im.rep.table("cust")
	for _, id := range slices.Sorted(maps.Keys(resellers)) {
		seller, key := resellers[id], strconv.FormatInt(id, 10)
		reason := ""
		switch {
		case !im.known("cust", seller):
			reason = "reseller is missing; link removed"
		case seller == id:
			reason = "was its own reseller; link removed"
		case resells[id]:
			reason = "is a reseller and was resold too; link to its own reseller removed"
		case !resells[seller] && resellers[seller] != 0:
			reason = "its reseller is resold itself; link removed"
		}
		if reason != "" {
			t.Warn.add(reason, key)
			continue
		}
		if !resells[seller] {
			resells[seller] = true
			t.Warn.add("resold other members without being marked as a reseller; marked now", strconv.FormatInt(seller, 10))
			if _, err := im.tx.ExecContext(im.ctx, `UPDATE members SET is_reseller = 1 WHERE id = ?`, seller); err != nil {
				return err
			}
		}
		if _, err := im.tx.ExecContext(im.ctx, `UPDATE members SET reseller_id = ? WHERE id = ?`, seller, id); err != nil {
			return err
		}
	}
	for _, n := range slices.Sorted(maps.Keys(sharedASN)) {
		if who := sharedASN[n]; len(who) > 1 {
			im.rep.Notes = append(im.rep.Notes, fmt.Sprintf("AS%d belongs to more than one member: %s.", n, strings.Join(who, ", ")))
		}
	}
	return nil
}

// asSet follows the older system, which ignored sets of up to three letters
// such as "-" and "N/A".
func (r *row) asSet(name string) any {
	s := strings.ToUpper(r.text(name))
	if len(s) > 3 {
		return s
	}
	if !slices.Contains([]string{"", "-", "N/A", "NA"}, s) {
		r.warn("AS-SET in " + name + " has fewer than four letters, so the older system ignored it; left empty")
	}
	return nil
}

func (im *importer) tags() error {
	if err := im.each("cust_tag", "tags", func(r *row) error {
		slug := first(strings.ToLower(r.text("tag")), "tag"+r.key)
		return im.put("tags", cols{"id": r.int("id"), "slug": slug, "label": first(r.text("display_as"), slug), "description": r.opt("description"), "internal": r.bool("internal_only")})
	}); err != nil {
		return err
	}
	return im.each("cust_to_cust_tag", "member_tags", func(r *row) error {
		tag, member := r.int("customer_tag_id"), r.int("customer_id")
		r.key = fmt.Sprintf("tag %d on member %d", tag, member)
		if !im.known("cust_tag", tag) || !im.known("cust", member) {
			return r.skip("names a missing tag or member")
		}
		return im.put("member_tags", cols{"member_id": member, "tag_id": tag})
	})
}

func (im *importer) users() error {
	pdb, taken := map[int64]bool{}, map[string]string{}
	if err := im.each("user", "users", func(r *row) error {
		id, name := r.int("id"), strings.ToLower(r.text("username"))
		if name == "" {
			return r.skip("has no username, so nobody could sign in with it")
		}
		if taken[name] != "" {
			im.block("the users %s and %s have the same username; rename one of them", taken[name], r.key)
			return r.skip("has the username of another user")
		}
		taken[name] = r.key
		hash, ok := passwordHash(r.text("password"))
		if !ok {
			if hash != "" {
				r.warn("password is stored in an unknown format; the user has to reset it")
			}
			hash = ""
		}
		peeringdb := r.positive("peeringdb_id")
		if n, ok := peeringdb.(int64); ok && pdb[n] {
			peeringdb = nil
			r.warn("shares a PeeringDB account with another user; link removed")
		} else if ok {
			pdb[n] = true
		}
		prefs, err := im.preferences(r, id)
		if err != nil {
			return err
		}
		member := r.int("custid")
		if im.known("cust", member) {
			im.current[id] = member
		}
		return im.put("users", cols{"id": id, "username": name, "name": r.text("name"), "email": str(r.email("email")), "phone": r.opt("authorisedMobile"), "password_hash": hash, "disabled": r.bool("disabled"),
			// The older system overwrote name and address of these at every sign-in.
			"peeringdb_id": peeringdb, "follows_peeringdb": peeringdb != nil && r.text("creator") == "OAuth-PeeringDB", "default_member_id": r.im.link(r, "custid", "cust"), "prefs": prefs, "created_at": r.created("created_at", "created"), "updated_at": r.created("updated_at", "lastupdated", "created_at")})
	}); err != nil {
		return err
	}
	return im.each("customer_to_users", "memberships", func(r *row) error {
		id, user, member := r.int("id"), r.int("user_id"), r.int("customer_id")
		if !im.known("user", user) || !im.known("cust", member) {
			return r.skip("names a missing user or member")
		}
		role, ok := map[int64]string{1: "viewer", 2: "manager", 3: "operator"}[r.int("privs")]
		if !ok {
			return r.skip("grants no known privilege")
		}
		if role == "operator" && !im.member[member].internal {
			r.warn("grants exchange-wide rights through an ordinary member; check that this is wanted")
		}
		origin := "manual"
		if strings.Contains(r.text("extra_attributes"), `"PeeringDB"`) {
			origin = "peeringdb"
		}
		im.membership[id] = [2]int64{user, member}
		if im.byUser[user] == nil {
			im.byUser[user] = map[int64]linkFact{}
		}
		im.byUser[user][member] = linkFact{id, role}
		return im.put("memberships", cols{"id": id, "user_id": user, "member_id": member, "role": role, "source": origin, "last_login_at": r.at("last_login_date"), "last_login_ip": r.addr(0, "last_login_from")})
	})
}

func str(v any) string { s, _ := v.(string); return s }

// setPassword is the command as the guide has it. Without the helper, it would
// look for the database in the wrong place.
const setPassword = "sudo peerloom-run user set-password NAME"

// someoneIsInCharge warns when the import leaves nobody able to run things.
func (im *importer) someoneIsInCharge() error {
	var n int
	if err := im.tx.QueryRowContext(im.ctx, `SELECT count(DISTINCT u.id) FROM memberships ms JOIN users u ON u.id = ms.user_id JOIN members m ON m.id = ms.member_id
		WHERE ms.role = 'operator' AND u.disabled = 0 AND u.password_hash <> '' AND m.status <> 'suspended' AND (m.left_on IS NULL OR m.left_on >= `+settings.DayAt(`?`)+`)`, im.now.UTC().Format(time.RFC3339)).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		im.todo("No imported operator can sign in with a password. Correct that in the older system and import again, or set one on the server: %s", setPassword)
	} else {
		im.todo("Old passwords that break the rules here, such as those with fewer than 12 characters, are refused at the first sign-in, and the person gets a link for a new one by mail. Set up the mail server before people sign in. Operators can also hand out links, and this command on the server always works: %s", setPassword)
	}
	rs, err := im.tx.QueryContext(im.ctx, `SELECT display_name, left_on FROM members m WHERE left_on IS NOT NULL AND EXISTS (SELECT 1 FROM memberships WHERE member_id = m.id AND role = 'operator') ORDER BY id`)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		var name, day string
		if err := rs.Scan(&name, &day); err != nil {
			return err
		}
		im.todo("%s has the leave date %s. Nobody in charge can sign in after that day. Remove the date unless that is intended.", name, day)
	}
	return rs.Err()
}

func (im *importer) signIn() error {
	left := []string{}
	if err := im.each("user_2fa", "totp", func(r *row) error {
		user := r.int("user_id")
		if !im.known("user", user) {
			return r.skip("names a missing user")
		}
		if !r.bool("enabled") {
			return r.skip("was never confirmed with a code, so it was not in use")
		}
		if im.twoStepOff() {
			var name string
			if err := im.tx.QueryRowContext(im.ctx, `SELECT username FROM users WHERE id = ?`, user).Scan(&name); err != nil {
				return err
			}
			left = append(left, name)
			return r.skip("two-step sign-in was switched off, so nobody was asked for a code")
		}
		secret, ok := totpSecret(r.text("secret"))
		if !ok {
			// Dropping the second factor would weaken the account silently.
			im.block("user %d has two-factor sign-in with a seed that cannot be read; reset it there and import again", user)
			return r.skip("holds no readable seed")
		}
		return im.put("totp", cols{"user_id": user, "secret_enc": im.box.Seal(fmt.Sprintf("totp:%d", user), secret), "enabled": 1, "failures": r.int("fail_count")})
	}); err != nil {
		return err
	}
	if len(left) > 0 {
		im.todo("Two-step sign-in was switched off in the older system, so nobody is asked for a code here either, and what was set up before was left out. These people can set it up again under My account, Security (%d): %s.", len(left), strings.Join(left, ", "))
	}
	if err := im.each("api_keys", "api_keys", im.apiKey); err != nil {
		return err
	}
	if err := im.each("user_logins", "login_events", func(r *row) error {
		link, linked := im.membership[r.int("customer_to_user_id")]
		user := r.int("user_id")
		var member any
		if linked {
			user, member = link[0], link[1]
		}
		if !im.known("user", user) {
			return r.skip("names a missing user")
		}
		at, ok := r.at("at").(string)
		if !ok {
			return r.skip("has no time")
		}
		method := first(map[string]string{"Login": "password", "RememberMe": "remembered", "SwitchCustomer": "switched"}[r.text("via")], "unknown")
		return im.put("login_events", cols{"id": r.int("id"), "user_id": user, "member_id": member, "method": method, "ip": r.text("ip"), "at": at})
	}); err != nil {
		return err
	}
	// The older system wrote the same for a password and for PeeringDB.
	_, err := im.tx.ExecContext(im.ctx, `UPDATE login_events SET method = 'unknown' WHERE method = 'password' AND user_id IN (SELECT id FROM users WHERE peeringdb_id IS NOT NULL)`)
	return err
}

func (im *importer) apiKey(r *row) error {
	user := r.int("user_id")
	if !im.known("user", user) {
		return r.skip("names a missing user")
	}
	id, digest := r.text("token_identifier"), strings.ToLower(r.text("token_hash"))
	if plain := r.text("api_key", "apiKey"); id == "" || digest == "" {
		var secret string
		var ok bool
		if id, secret, ok = identity.OldKey(plain); !ok {
			if plain == "" {
				return r.skip("holds no key")
			}
			return r.skip("the key is too short to be safe; create a new one")
		}
		digest = auth.Digest(secret)
		r.warn("was stored as readable text; only a digest was kept and the key still works")
	} else if len(id) != 12 || len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" {
		return r.skip("identifier or digest is damaged")
	}
	expires, ok := r.at("expires").(string)
	if !ok {
		expires = stamp(im.now.AddDate(1, 0, 0))
		r.warn("had no expiry date; it now ends in 12 months")
	}
	if expires <= stamp(im.now) {
		return r.skip("has expired")
	}
	// A key used to follow whichever member its owner had selected last. Here
	// it belongs to one membership, so take the one it acts for today.
	links := im.byUser[user]
	link, ok := links[im.current[user]]
	if !ok && len(links) == 1 {
		for _, link = range links {
			ok = true
		}
	}
	if !ok {
		return r.skip("its owner acts for no member")
	}
	for member, l := range links {
		if l != link {
			r.warn(fmt.Sprintf("now always acts as %s; its owner also has %s rights elsewhere", link.role, im.byUser[user][member].role))
			break
		}
	}
	networks := []netip.Prefix{}
	for _, s := range strings.FieldsFunc(r.text("allowed_ips", "allowedIPs"), func(c rune) bool { return c == ',' || c == ';' || c == ' ' || c == '\n' || c == '\r' }) {
		p, _, ok := subnet(s)
		if a, single := parseAddr(s); single {
			p, ok = netip.PrefixFrom(a, a.BitLen()), true
		}
		if !ok {
			networks = nil
			break
		}
		networks = append(networks, p)
	}
	switch {
	case networks == nil:
		networks = []netip.Prefix{}
		r.warn("lists source addresses that cannot be read; the key works from anywhere, as it did before")
	case len(networks) > 0:
		r.warn("lists source addresses, which the older system ignored; from now on the key works only from there")
	}
	list, err := json.Marshal(networks)
	if err != nil {
		return err
	}
	return im.put("api_keys", cols{"id": r.int("id"), "membership_id": link.id, "identifier": id, "digest": digest, "description": first(r.text("description"), "Imported key "+r.key), "allowed_networks": string(list),
		"expires_at": expires, "last_used_at": r.at("last_seen_at", "lastseenAt"), "last_used_ip": r.addr(0, "last_seen_from"), "created_at": r.created("created_at", "created")})
}

func (im *importer) contacts() error {
	if err := im.each("contact", "contacts", func(r *row) error {
		member := r.int("custid")
		if !im.known("cust", member) {
			return r.skip("belongs to no member")
		}
		name := first(r.text("name"), r.text("email"), "Contact "+r.key)
		return im.put("contacts", cols{"id": r.int("id"), "member_id": member, "name": name, "position": r.opt("position"), "email": r.email("email"), "phone": r.opt("phone"), "mobile": r.opt("mobile"), "notes": r.opt("notes")})
	}); err != nil {
		return err
	}
	if err := im.each("contact_group", "contact_groups", func(r *row) error {
		return im.put("contact_groups", cols{"id": r.int("id"), "name": im.unique(r, "contact_groups", first(r.text("name"), "Group "+r.key)), "kind": first(strings.ToLower(r.text("type")), "role"),
			"description": r.opt("description"), "active": r.isNull("active") || r.bool("active"), "max_per_member": max(r.int("limited_to"), 0)})
	}); err != nil {
		return err
	}
	return im.each("contact_to_group", "contact_group_members", func(r *row) error {
		contact, group := r.int("contact_id"), r.int("contact_group_id")
		r.key = fmt.Sprintf("contact %d in group %d", contact, group)
		if !im.known("contact", contact) || !im.known("contact_group", group) {
			return r.skip("names a missing contact or group")
		}
		return im.put("contact_group_members", cols{"contact_id": contact, "group_id": group})
	})
}

func (im *importer) memberNotes() error {
	noted, notes := map[int64]bool{}, map[int64]bool{}
	if err := im.each("cust_notes", "member_notes", func(r *row) error {
		member := r.int("customer_id")
		if !im.known("cust", member) {
			return r.skip("belongs to no member")
		}
		noted[member], notes[r.int("id")] = true, true
		created := r.created("created_at", "created")
		updated, ok := r.at("updated_at", "updated").(string)
		if !ok {
			updated = created
		}
		// A note without a clear marking stays with the exchange's own staff.
		return im.put("member_notes", cols{"id": r.int("id"), "member_id": member, "title": first(r.text("title"), "Note"), "body": r.text("note"), "internal": r.isNull("private") || r.bool("private"), "created_at": created, "updated_at": updated})
	}); err != nil {
		return err
	}
	for user, read := range im.readNotes {
		for member := range noted {
			if at := later(read[0], read[member]); !at.IsZero() {
				if err := im.put("member_note_reads", cols{"user_id": user, "member_id": member, "read_at": stamp(at)}); err != nil {
					return err
				}
			}
		}
	}
	for user, watched := range im.watching {
		for _, member := range watched[0] {
			if im.known("cust", member) {
				if err := im.put("member_watches", cols{"user_id": user, "member_id": member}); err != nil {
					return err
				}
			}
		}
		for _, note := range watched[1] {
			if notes[note] {
				if err := im.put("note_watches", cols{"user_id": user, "note_id": note}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
