package legacy

import (
	"context"
	"database/sql"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"peerloom/internal/auth"
)

// The fixture is a small installation in which nearly every row has something
// wrong with it, in ways the older schema allowed. It is served from memory,
// so the tests run anywhere, and loaded into a real MariaDB when one is there.
type def struct {
	name string
	cols string // as in CREATE TABLE
	rows [][]any
}

type memory struct {
	defs   []def
	broken string // reading this table fails half way
}

func (m memory) tables() map[string][]column {
	out := map[string][]column{}
	for _, d := range m.defs {
		for c := range strings.SplitSeq(d.cols, ", ") {
			name, _, _ := strings.Cut(c, " ")
			name = strings.Trim(name, "`")
			out[d.name] = append(out[d.name], column{name, name == clocked[d.name]})
		}
	}
	return out
}

func (m memory) each(_ context.Context, table string, fn func([]sql.NullString) error) error {
	i := slices.IndexFunc(m.defs, func(d def) bool { return d.name == table })
	kinds := m.tables()[table]
	for n, r := range m.defs[i].rows {
		if table == m.broken && n > 0 {
			return errLost
		}
		v := make([]sql.NullString, len(r))
		for i, x := range r {
			if x != nil {
				v[i] = sql.NullString{String: fmt.Sprint(x), Valid: true}
			}
			if kinds[i].clock && x != nil { // as from a server in UTC
				at, err := time.Parse(time.DateTime, x.(string))
				if err != nil {
					return err
				}
				v[i].String = fmt.Sprint(at.Unix())
			}
		}
		if err := fn(v); err != nil {
			return err
		}
	}
	return nil
}

func (m memory) count(_ context.Context, table string) (int, error) {
	i := slices.IndexFunc(m.defs, func(d def) bool { return d.name == table })
	return len(m.defs[i].rows), nil
}

// with returns a copy in which one table holds other rows.
func (m memory) with(table string, rows ...[]any) memory {
	m.defs = slices.Clone(m.defs)
	i := slices.IndexFunc(m.defs, func(d def) bool { return d.name == table })
	m.defs[i].rows = append(slices.Clone(m.defs[i].rows), rows...)
	return m
}

func (m memory) without(table string) memory {
	m.defs = slices.DeleteFunc(slices.Clone(m.defs), func(d def) bool { return d.name == table })
	return m
}

const (
	password  = "correct horse battery"
	plainKey  = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKL"
	community = "s3cret-community"
	md5Key    = "bgp-md5-key"
	seed      = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
)

func bcryptAs(prefix string) string {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		panic(err)
	}
	return prefix + string(b[4:])
}

// newKey builds a key in the current format of the older system.
func newKey(id, secret string) (token, digest string) {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	body := "ixpm_" + id + "_" + secret
	sum := []byte("000000")
	n := crc32.ChecksumIEEE([]byte(body))
	for i := 5; n > 0; i-- {
		sum[i] = alphabet[n%62]
		n /= 62
	}
	return body + string(sum), auth.Digest(secret)
}

// oldSHA256 is the older system's plainest kind: the digest of the password and
// the text of its salt.
var (
	oldSalt   = strings.Repeat("0f", 32)
	oldSHA256 = auth.Digest(password + oldSalt)
)

var tokenID, tokenSecret = "AbCdEf123456", strings.Repeat("k7", 16)

func edgeCases() memory {
	_, digest := newKey(tokenID, tokenSecret)
	hash := bcryptAs("$2y$")
	return memory{defs: []def{
		{"irrdbconfig", "id int, host varchar(255), source varchar(255), notes text", [][]any{{1, nil, "RIPE, RADB", nil}, {2, "whois.example.net", " ", nil}}},
		{"company_registration_detail", "id int, registeredName varchar(255), companyNumber varchar(255), country varchar(2), notes text", [][]any{{1, "Alpha Networks Ltd", "12345", "ie", ""}, {2, "Orphan", "", "", ""}}},
		{"company_billing_detail", "id int, billingContactName varchar(255), billingEmail varchar(255), purchaseOrderRequired tinyint, invoiceMethod varchar(255), billingFrequency varchar(255)", [][]any{{1, "Ann", "billing@alpha.example", 1, "EMAIL", "2MONTHLY"}}},
		{"cust", "id int, name varchar(255), type int, shortname varchar(255), abbreviatedName varchar(30), autsys int unsigned, maxprefixes int, maxprefixesv6 int, peeringemail varchar(255), nochours varchar(40), nocemail varchar(255), peeringmacro varchar(255), peeringmacrov6 varchar(255), peeringpolicy varchar(255), status smallint, irrdb int, datejoin date, dateleave date, reseller int, isReseller tinyint, activepeeringmatrix tinyint, company_registered_detail_id int, company_billing_details_id int, created_at timestamp, updated_at timestamp",
			[][]any{
				{1, "Exchange", 3, "exchange", "Exchange", 64500, nil, nil, "", "0", "noc@ix.example", "", "", "open", 1, nil, "2010-01-01", "0000-00-00", nil, 0, 1, nil, nil, "2020-05-01 10:00:00", "2020-05-01 10:00:00"},
				{2, "Alpha Networks", 1, "alpha", "Alpha", 64501, 100, 0, "peering@alpha.example", "24x7", "noc@alpha.example", "as-alpha", "-", "selective", 1, 1, "2019-01-01", nil, nil, 1, 0, 1, 1, nil, nil},
				{3, "Beta", 1, "beta", nil, 64502, 0, 50, "not an address", "sometimes", nil, "AS-BETA", "AS-BETA-V6", "weird", 1, 9, "0000-00-00", "1970-01-01", 2, 0, 1, nil, nil, nil, nil},
				{4, "Gamma", nil, "", nil, 0, nil, nil, nil, "", nil, nil, nil, nil, nil, nil, nil, nil, 99, 0, 1, nil, nil, nil, nil},
				{5, "Delta", 4, "delta", "Delta", 64505, nil, nil, nil, nil, nil, nil, nil, "open", 2, nil, "2015-01-01", nil, 2, 1, 1, nil, nil, nil, nil},
				{6, "Gone", 1, "alpha", "Gone", 64506, nil, nil, nil, nil, nil, nil, nil, "open", 3, nil, "2015-01-01", "2020-01-01", nil, 0, 1, nil, nil, nil, nil},
			}},
		{"cust_tag", "id int, tag varchar(255), display_as varchar(255), description text, internal_only tinyint", [][]any{{1, "Big", "Big ones", nil, 1}}},
		{"cust_to_cust_tag", "customer_tag_id int, customer_id int", [][]any{{1, 2}, {7, 2}}},
		{"user", "id int, custid int, username varchar(255), password varchar(255), email varchar(255), name varchar(255), authorisedMobile varchar(30), disabled tinyint, peeringdb_id bigint, prefs longtext, created_at timestamp, updated_at timestamp",
			[][]any{
				{1, 1, "admin", hash, "admin@ix.example", "Admin", "", 0, nil, `{"notes":{"global_notifs":"all","read_upto":"2021-01-01 00:00:00","last_read":{"2":"2022-07-01 12:00:00"},"customer_watching":{"3":"2020-01-01 00:00:00"},"note_watching":{"2":"2020-01-01 00:00:00","99":"2020-01-01 00:00:00"}},"mailinglist":{"tech":1,"news":"1","old":0,"Dev Ops":null}}`, nil, nil},
				{2, 2, "Bob", "hunter2", "bob@alpha.example", "Bob", "+353 1", nil, 77, `{"mailinglist":{"tech":null,"news":true}}`, nil, nil},
				{3, 99, "carol", "5f4dcc3b5aa765d61d8327deb882cf99", "carol@alpha.example", nil, nil, 1, 77, "{broken", nil, nil},
				{4, 2, "", "", "", "", nil, 0, nil, nil, nil, nil},
			}},
		{"customer_to_users", "id int, customer_id int, user_id int, privs int, last_login_date datetime, last_login_from varchar(255), extra_attributes longtext",
			[][]any{{1, 1, 1, 3, "2022-07-01 12:00:00", "2001:DB8::5", nil}, {2, 2, 2, 2, "1970-01-01 00:00:00", "", nil}, {3, 3, 2, 1, nil, nil, `{"created_by":{"type":"PeeringDB"}}`}, {4, 3, 3, 9, nil, nil, nil}, {5, 2, 3, 3, nil, "somewhere", nil}, {6, 2, 42, 1, nil, nil, nil}}},
		{"user_2fa", "id int, user_id int, enabled tinyint, secret text, fail_count int", [][]any{{1, 1, 1, seed, 2}, {2, 2, 0, seed, 0}}},
		{"app_passwords", "id bigint, user_id int, password varchar(255), salt varchar(64), expires datetime, last_seen_at datetime, last_seen_from varchar(255), description longtext, created_at timestamp, updated_at timestamp",
			[][]any{
				{1, 1, hash, nil, "2026-07-01 00:00:00", "2026-01-10 09:00:00", "sw1.ix.example", "Switches", "2025-07-01 10:00:00", nil},
				{2, 1, oldSHA256, oldSalt, "2027-01-01 00:00:00", nil, nil, "Wiki\nlogin", "2025-12-01 10:00:00", nil},
				{3, 1, "$argon2i$v=19$m=1024,t=2,p=2$c2l4dGVlbiBieXRlIHNhbA$" + strings.Repeat("A", 43), nil, "2026-01-01 00:00:00", nil, nil, nil, nil, nil}, // two weeks over
				{4, 2, hash, nil, "2027-01-01 00:00:00", nil, nil, "not an operator", nil, nil},
				{5, 1, hash, nil, "2025-12-01 00:00:00", nil, nil, "long over", nil, nil},
				{6, 1, "readable", nil, "2027-01-01 00:00:00", nil, nil, "no hash", nil, nil},
				{7, 99, hash, nil, "2027-01-01 00:00:00", nil, nil, "nobody's", nil, nil},
			}},
		{"app_passwords_last_logins", "id bigint, app_password_id bigint, last_seen_at datetime, last_seen_from varchar(255), created_at timestamp",
			[][]any{{1, 1, "2026-01-10 09:00:00", "sw1.ix.example", "2026-01-10 09:00:00"}, {2, 1, "2025-09-01 09:00:00", "sw1.ix.example", "2025-09-01 09:00:00"}, {3, 4, "2026-01-10 09:00:00", "sw1", nil}, {4, 2, nil, "sw1", nil}}},
		{"api_keys", "id int, user_id int, apiKey varchar(255), token_identifier varchar(32), token_hash varchar(255), expires datetime, allowedIPs text, description varchar(255), lastseenAt datetime, created datetime",
			[][]any{
				{1, 1, nil, tokenID, digest, "2099-01-01 00:00:00", "", "Scripts", "2022-07-01 12:00:00", "2021-01-01 00:00:00"},
				{2, 2, plainKey, nil, nil, nil, nil, "", nil, "2015-01-01 00:00:00"},
				{3, 1, nil, "zzzzzzzzzzzz", digest, "2001-01-01 00:00:00", "", "", nil, nil},
				{4, 1, "tooshort", nil, nil, nil, nil, "", nil, nil},
				{5, 1, nil, tokenID, "nothex", nil, nil, "", nil, nil},
				{6, 3, strings.Repeat("restricted", 4), nil, nil, nil, "192.0.2.0/24, 2001:db8::1", "Restricted", nil, nil},
				{7, 1, strings.Repeat("anywhere", 5), nil, nil, nil, "office", "Garbled", nil, nil},
				{8, 3, "", nil, nil, nil, "", "", nil, nil},
			}},
		{"user_logins", "id int, user_id int, customer_to_user_id int, ip varchar(39), via varchar(50), at datetime",
			[][]any{{1, nil, 1, "192.0.2.9", "Login", "2022-07-01 12:00:00"}, {2, 2, nil, "192.0.2.9", nil, "2015-07-01 12:00:00"}, {3, nil, 2, "192.0.2.9", "SwitchCustomer", "2022-01-01 12:00:00"}, {4, nil, 77, "192.0.2.9", "Login", "2022-01-01 12:00:00"}}},
		{"contact", "id int, custid int, name varchar(255), position varchar(50), email varchar(255)", [][]any{{1, 2, "Ann", "CTO", "ann@alpha.example"}, {2, nil, "Nobody", "", ""}}},
		{"contact_group", "id int, name varchar(20), type varchar(20), active tinyint, limited_to int", [][]any{{1, "Billing", "ROLE", 1, 2}, {2, "Billing", "ROLE", 0, 0}}},
		{"contact_to_group", "contact_id int, contact_group_id int", [][]any{{1, 1}, {2, 1}}},
		{"cust_notes", "id int, customer_id int, private tinyint, title varchar(255), note text, created_at timestamp, updated_at timestamp", [][]any{{1, 2, 0, "Welcome", "Shown to the member", "2022-01-01 00:00:00", "2022-01-02 00:00:00"}, {2, 2, nil, "", "Unmarked", nil, nil}}},
		{"infrastructure", "id int, name varchar(255), shortname varchar(255), isPrimary tinyint, country varchar(2)", [][]any{{1, "LAN One", "lan1", 1, "IE"}, {2, "LAN Two", "lan2", 1, "gb"}}},
		{"location", "id int, name varchar(255), shortname varchar(255), tag varchar(255), nocemail varchar(255)", [][]any{{1, "Data Centre", "dc1", "", "noc@dc.example"}, {2, "Other Centre", "dc1", "dc2", ""}}},
		{"cabinet", "id int, locationid int, name varchar(255), cololocation varchar(255), height int, u_counts_from smallint", [][]any{{1, 1, "R1", "Cage 5", 42, 2}, {2, nil, "R2", "", 0, nil}}},
		{"vendor", "id int, name varchar(255), shortname varchar(255), bundle_name varchar(255)", [][]any{{1, "Acme", "acme", "Port-channel "}}},
		{"switch", "id int, name varchar(255), hostname varchar(255), infrastructure int, cabinetid int, vendorid int, active tinyint, snmppasswd varchar(255), ipv4addr varchar(255), loopback_ip varchar(39), snmp_system_uptime bigint, osDate datetime, lastPolled datetime, asn int unsigned",
			[][]any{{1, "sw1", "sw1.ix.example", 1, 1, 1, 1, community, "192.0.2.250", "10.0.0.1", 86400, "2020-01-01 00:00:00", "2022-07-01 12:00:00", 64500}, {2, "sw2", "", nil, 9, 9, nil, "", "bogus", "10.0.0.1", nil, nil, nil, 0}}},
		{"switchport", "id int, switchid int, type int, name varchar(255), active tinyint, ifIndex int, ifName varchar(255), ifHighSpeed int, ifPhysAddress varchar(17), ifLastChange bigint, lastSnmpPoll datetime, mauType varchar(255), mauAutoNegSupported tinyint",
			[][]any{{1, 1, 1, "Ethernet1", 1, 1, "Eth1", 10000, "00-11-22-33-44-55", 1656676800, "2022-07-01 12:00:00", "10GbaseLR", 1}, {2, 1, 1, "Ethernet1-old", 1, 1, "Eth1", 1000, "", nil, "2020-01-01 00:00:00", "(empty)", nil},
				{3, 1, 3, "Ethernet3", 1, 3, "Eth3", 0, "xx", nil, nil, nil, nil}, {4, 1, 42, "Ethernet4", 1, 4, "Eth4", nil, nil, nil, nil, nil, nil}, {5, 77, 1, "Lost", 1, 1, "", nil, nil, nil, nil, nil, nil}, {6, 1, 3, "Ethernet6", 1, 6, "Eth6", nil, nil, nil, nil, nil, nil}, {7, 1, 1, "Ethernet7", 1, 7, "Eth7", nil, nil, nil, nil, nil, nil}}},
		{"vlan", "id int, infrastructureid int, name varchar(255), number int, config_name varchar(32), private tinyint, export_to_ixf tinyint, peering_matrix tinyint, peering_manager tinyint",
			[][]any{{10, 1, "Peering LAN", 10, "peering-lan", 0, 1, 1, 1}, {11, 1, "Peering LAN", 11, nil, 1, 1, 0, 0}, {12, 2, "Quarantine", 12, "", 0, 0, 0, 0}}},
		{"networkinfo", "id int, vlanid int, protocol int, network varchar(255), masklen int", [][]any{{1, 10, 4, "192.0.2.1", 24}, {2, 10, 6, "2001:db8::", 64}, {3, 10, 4, "198.51.100.0", 24}, {4, 11, 6, "192.0.2.0", 24}, {5, 99, 4, "192.0.2.0", 24}}},
		{"ipv4address", "id int, vlanid int, address varchar(16)", [][]any{{1, 10, "192.0.2.1"}, {2, 10, "192.0.2.2"}, {3, 10, "192.0.2.3"}, {4, nil, "192.0.2.4"}, {5, 10, "192.0.2.999"}, {8, 10, "192.0.2.8"}}},
		{"ipv6address", "id int, vlanid int, address varchar(40)", [][]any{{1, 10, "2001:DB8::1"}, {2, 10, "2001:db8:0:0::1"}, {3, 12, "2001:db8::3"}}},
		{"virtualinterface", "id int, custid int, name varchar(255), channelgroup int, lag_framing tinyint, trunk tinyint, mtu int, created_at timestamp", [][]any{{1, 2, "Port-channel ", 5, 1, 1, 0, nil}, {2, 3, "", nil, 0, 0, 9000, nil}, {3, 1, "", nil, 0, 0, nil, nil}, {4, 1, "", nil, 0, 0, nil, nil}, {5, 88, "", nil, 0, 0, nil, nil}, {6, 5, "", nil, 0, 0, nil, nil}}},
		{"physicalinterface", "id int, switchportid int, virtualinterfaceid int, status int, speed int, duplex varchar(16), rate_limit int, autoneg tinyint, fanout_physical_interface_id int",
			[][]any{{1, 1, 1, 1, 10000, "Full", 0, 1, nil}, {2, 7, 2, 1, 1000, "half", 500, 0, 1}, {3, 3, 3, 1, 0, "", nil, 1, nil}, {4, 6, 4, nil, nil, nil, nil, 1, 55}, {5, 4, 5, 1, 1000, "full", nil, 1, nil}, {6, 99, 6, 5, 1000, "full", nil, 1, nil}}},
		{"vlaninterface", "id int, virtualinterfaceid int, vlanid int, ipv4enabled tinyint, ipv4addressid int, ipv4bgpmd5secret varchar(255), ipv4hostname varchar(255), ipv6enabled tinyint, ipv6addressid int, ipv6bgpmd5secret varchar(255), rsclient tinyint, irrdbfilter tinyint, rsmorespecifics tinyint, as112client tinyint, maxbgpprefix int, ipv4canping tinyint",
			[][]any{
				{1, 1, 10, 1, 1, md5Key, "alpha.ix.example", 1, 1, strings.Repeat("x", 81), 1, 1, 0, 1, 200, 1},
				{2, 2, 10, 1, 2, "bad\"key", "", 1, nil, "", 1, nil, nil, nil, 0, nil},
				{3, 2, 12, 1, 4, "", nil, 1, 3, "", 0, 1, 0, 0, nil, 0},
				{4, 6, 10, 0, 42, "", nil, 0, 0, "", 0, 0, 0, 0, nil, 0},
				{5, 5, 10, 1, 3, "", nil, 0, 0, "", 0, 0, 0, 0, nil, 0},
			}},
		{"l2address", "id int, vlan_interface_id int, mac varchar(12), created_at timestamp", [][]any{{1, 1, "00AABBCCDDEE", nil}, {2, 2, "00aabbccddee", nil}, {3, 1, "short", nil}, {4, 99, "00aabbccddef", nil}, {5, 3, "00aabbccddee", nil}}},
		{"macaddress", "id int, virtualinterfaceid int, mac varchar(12), firstseen datetime, lastseen datetime", [][]any{{1, 1, "00aabbccddee", "2022-01-01 00:00:00", "2022-07-01 12:00:00"}, {2, 2, "00aabbccdd00", nil, nil}, {3, 1, "00AABBCCDDEE", nil, nil}}},
		{"oui", "id int, oui varchar(6), organisation varchar(255)", [][]any{{1, "00AABB", "Maker"}, {2, "bad", "None"}}},
		{"sflow_receiver", "id int, virtual_interface_id int, dst_ip varchar(39), dst_port int", [][]any{{1, 1, "192.0.2.200", 6343}, {2, 1, "192.0.2.200", 6343}, {3, 1, "192.0.2.200", 0}}},
		{"corebundles", "id int, description varchar(255), type int, graph_title varchar(255), enabled tinyint, ipv4_subnet varchar(18)", [][]any{{1, "Backbone", 1, "", 1, "10.1.0.1/31"}}},
		{"coreinterfaces", "id int, physical_interface_id int", [][]any{{1, 3}, {2, 4}, {3, 99}}},
		{"corelinks", "id int, core_bundle_id int, core_interface_sidea_id int, core_interface_sideb_id int, enabled tinyint, ipv4_subnet varchar(18)", [][]any{{1, 1, 1, 2, 1, "nonsense"}, {2, 1, 1, 3, 1, ""}}},
		{"console_server", "id int, name varchar(255), vendor_id int, cabinet_id int, active tinyint", [][]any{{1, "con1", 1, 1, 1}}},
		{"consoleserverconnection", "id int, console_server_id int, custid int, port varchar(255), description varchar(255), speed int, parity int, stopbits int, flowcontrol int, autobaud tinyint", [][]any{{1, 1, 2, "1", "Alpha router", 9600, 3, 1, 1, 0}, {2, 1, 2, "1", "", nil, nil, nil, nil, nil}}},
		{"custkit", "id int, custid int, cabinetid int, name varchar(255), descr text", [][]any{{1, 2, 1, "Router", "2U"}}},
		{"patch_panel", "id int, cabinet_id int, name varchar(255), colo_reference varchar(255), cable_type int, connector_type int, colo_pp_type tinyint, port_prefix varchar(20), active tinyint, chargeable int, location_notes longtext, mounted_at smallint",
			[][]any{{1, 1, "PP1", "COLO-1", 2, 3, 1, "F", 1, 0, "Behind &lt;R1&gt;", 1}}},
		{"patch_panel_port", "id int, switch_port_id int, patch_panel_id int, customer_id int, state int, notes longtext, assigned_at date, connected_at date, last_state_change date, internal_use tinyint, chargeable int, duplex_master_id int, number smallint, colo_circuit_ref varchar(255), owned_by int, loa_code varchar(25)",
			[][]any{
				{41, nil, 1, nil, 1, nil, nil, nil, nil, 0, 2, 42, 2, "", 0, nil}, // the second strand comes first
				{42, 1, 1, 2, 3, "R&amp;D", "2020-01-01", "2020-02-01", "2020-02-01", 0, 1, nil, 1, "X-1", 1, "code42"},
				{43, 7, 1, 3, 2, nil, "2021-01-01", nil, "2021-01-01", 0, 0, nil, 1, nil, 0, "code43"},
				{44, nil, 1, nil, 1, nil, nil, nil, nil, 0, 2, 900, 4, nil, 0, nil},
				{45, nil, 8, nil, 1, nil, nil, nil, nil, 0, 2, nil, 1, nil, 0, nil},
			}},
		{"patch_panel_port_history", "id int, patch_panel_port_id int, state int, notes longtext, assigned_at date, connected_at date, ceased_at date, internal_use tinyint, chargeable int, customer varchar(255), switchport varchar(255), duplex_master_id int, number smallint, private_notes longtext, owned_by int, cust_id int, created_at timestamp",
			[][]any{
				{5, 42, 4, "Old &quot;link&quot;", "2018-01-01", "2018-02-01", "2019-01-01", 0, 1, "Alpha Networks", "sw1::Ethernet1", nil, 1, "staff only", 2, 2, "2019-01-01 09:00:00"},
				{6, 41, 4, "", nil, nil, nil, 0, 0, "Alpha Networks", "", 5, 2, "", 0, 2, "2019-01-01 09:00:00"},
				{7, 43, 3, "", nil, nil, nil, 0, 0, "Long Gone Ltd", "", nil, 1, "", 0, 66, "2016-01-01 09:00:00"},
			}},
		{"patch_panel_port_file", "id int, patch_panel_port_id int, name varchar(255), type varchar(255), uploaded_at datetime, uploaded_by varchar(255), size int, is_private tinyint, storage_location varchar(255)",
			[][]any{{1, 42, "order.pdf", "application/pdf", "2020-01-01 00:00:00", "admin", 5, 1, "ab" + strings.Repeat("0", 62)}, {2, 41, "photo.jpg", "image/jpeg", "2020-01-01 00:00:00", "admin", 5, 0, "cd" + strings.Repeat("0", 62)}, {3, 42, "lost.pdf", "application/pdf", "2020-01-01 00:00:00", "admin", 5, 1, "ef" + strings.Repeat("0", 62)}}},
		{"patch_panel_port_history_file", "id int, patch_panel_port_history_id int, name varchar(255), type varchar(255), uploaded_at datetime, uploaded_by varchar(255), size int, is_private tinyint, storage_location varchar(255)",
			[][]any{{1, 6, "old.pdf", "application/pdf", "2018-01-01 00:00:00", "admin", 5, 0, "ab" + strings.Repeat("0", 62)}}},
		{"irrdb_prefix", "id int, customer_id int, prefix varchar(255), protocol int, first_seen datetime, last_seen datetime", [][]any{{1, 2, "203.0.113.0/24", 4, "2021-01-01 00:00:00", "2022-07-01 12:00:00"}, {2, 2, "2001:DB8:1::/48", 6, nil, "2022-07-01 12:00:00"}, {3, 2, "2001:db8:1::/48", 6, nil, nil}, {4, 2, "nonsense", 4, nil, nil}, {5, 99, "203.0.113.0/24", 4, nil, nil}}},
		{"irrdb_asn", "id int, customer_id int, asn int unsigned, protocol int, first_seen datetime, last_seen datetime", [][]any{{1, 2, 64501, 4, "2021-01-01 00:00:00", "2022-07-01 12:00:00"}, {2, 2, 4200000001, 4, nil, nil}}},
		{"irrdb_update_logs", "id int, cust_id int, prefix_v4 datetime, prefix_v6 datetime, asn_v4 datetime, asn_v6 datetime", [][]any{{1, 2, "2022-07-02 12:00:00", nil, nil, "2022-07-03 12:00:00"}}},
		{"routers", "id int, pair_id int, vlan_id int, handle varchar(255), protocol smallint, type smallint, name varchar(255), shortname varchar(255), router_id varchar(255), peering_ip varchar(255), asn int unsigned, software varchar(255), software_version varchar(255), api varchar(255), api_type smallint, lg_access smallint, quarantine tinyint, bgp_lc tinyint, template varchar(255), skip_md5 tinyint, rpki tinyint, last_update_started datetime, last_updated datetime, pause_updates tinyint",
			[][]any{
				{1, 2, 10, "rs1-ipv4", 4, 1, "Route server 1", "rs1", "192.0.2.8", "192.0.2.8", 64500, "6", "2.17.1", "https://rs1.ix.example/api", 1, 0, 0, 1, "api/v4/router/server/bird2-2025/standard", 0, 0, "2022-07-01 12:00:00", "2022-07-01 12:01:00", 0},
				{2, 1, 10, "RS2 IPv6", 6, 1, "Route server 2", "rs2", "192.0.2.8", "2001:db8::8", 64500, "7", "3.1.4", "https://rs2.ix.example/api", 0, nil, 0, 1, "api/v4/router/server/bird2-2025/standard", 1, 1, "2022-07-01 12:00:00", "2022-06-01 12:00:00", 1},
				{3, 2, 10, "rc1-ipv4", 4, 2, "Collector", "rc1", "192.0.2.9", "192.0.2.9", 64500, "1", "2.0.7", nil, 1, 3, 1, 0, "api/v4/router/collector/bird/standard", 0, 0, "2022-07-01 12:00:00", nil, 0},
				{4, nil, 10, "own", 4, 99, "Own", "own", "x", "x", 64500, "3", "9.0", nil, 0, 7, 0, 0, "skins/own", 0, 0, nil, nil, 0},
				{6, nil, 10, "rs3-ipv4", 4, 1, "Third", "rs3", "192.0.2.9", "192.0.2.9", 64500, "6", "v2.13.1", nil, 0, 0, 0, 1, "api/v4/router/server/bird2/standard", 0, 0, nil, nil, 0},
				{7, nil, 10, "rs4-ipv4", 4, 1, "Fourth", "rs4", "192.0.2.9", "192.0.2.9", 64500, "1", nil, nil, 0, 0, 0, 1, "api/v4/router/server/bird2/standard", 0, 0, nil, nil, 0},
				{5, nil, 10, "none", 4, 1, "None", "none", "192.0.2.9", "192.0.2.9", 0, "6", nil, nil, 0, 0, 0, 0, "", 0, 0, nil, nil, 0},
			}},
		{"route_server_filters", ruleCols, [][]any{{1, 2, 3, 10, nil, nil, 4, "NO_ADVERTISE", nil, 1, 1}}},
		{"route_server_filters_prod", ruleCols, [][]any{
			{1, 2, 3, 10, nil, nil, 4, "AS_IS", "PREPEND_ONCE", 1, 1},
			{2, 2, nil, nil, nil, nil, nil, "NO_ADVERTISE", nil, 1, 2},
			{3, 2, 99, nil, nil, nil, nil, "NO_ADVERTISE", nil, 1, 3},
			{4, 2, nil, nil, nil, "203.0.113.9/24", nil, "PREPEND_TWICE", nil, 1, 4},
			{5, 2, nil, nil, "*", nil, 6, nil, "PREPEND_THRICE", 0, 5},
			{6, 2, nil, nil, nil, nil, 6, nil, nil, 1, 6},
			{7, 2, 2, nil, nil, nil, 6, "NO_ADVERTISE", nil, 1, 7},
			{8, 2, nil, nil, nil, "2001:db8::/32", 4, "NO_ADVERTISE", nil, 1, 8},
			{9, 2, nil, nil, nil, nil, 6, "EXPLODE", nil, 1, 9},
			{10, 2, 3, nil, nil, nil, 4, nil, "PREPEND_TWICE", 1, 10},
		}},
		{"docstore_directories", "id bigint, parent_dir_id bigint, name varchar(100), description text", [][]any{{1, 2, "Minutes", "Meetings"}, {2, nil, "Board", nil}, {3, 4, "Loop A", ""}, {4, 3, "Loop B", ""}}},
		{"docstore_files", "id bigint, docstore_directory_id bigint, name varchar(100), disk varchar(100), path varchar(255), sha256 varchar(64), description text, min_privs smallint, file_last_updated datetime, created_by int",
			[][]any{{1, 1, "rules.txt", "docstore", "abc.txt", auth.Digest("rules"), "House rules", 0, "2022-07-01 12:00:00", 1}, {2, nil, "changed.txt", "docstore", "def.txt", strings.Repeat("0", 64), "", 3, "2022-07-01 12:00:00", 99}, {3, nil, "escape.txt", "docstore", "../../../../etc/passwd", nil, "", 3, "2022-07-01 12:00:00", 1}, {4, 1, "Rules.txt", "docstore", "abc.txt", nil, nil, 0, "2022-07-01 12:00:00", 1}}},
		{"docstore_customer_directories", "id bigint, cust_id int, parent_dir_id bigint, name varchar(100), description text", [][]any{{1, 2, nil, "Contracts", ""}, {2, 3, 1, "Not mine", ""}}},
		{"docstore_customer_files", "id bigint, cust_id int, docstore_customer_directory_id bigint, name varchar(100), disk varchar(100), path varchar(255), sha256 varchar(64), description text, min_privs smallint, file_last_updated datetime, created_by int",
			[][]any{{1, 2, 1, "contract.txt", "docstore_customers", "2/ghi.txt", nil, "", 2, "2022-07-01 12:00:00", 1}, {2, 3, 1, "other.txt", "docstore_customers", "3/jkl.txt", nil, "", 0, "2022-07-01 12:00:00", 1}}},
		{"docstore_logs", "id bigint, docstore_file_id bigint, downloaded_by int, created_at timestamp", [][]any{{1, 1, 2, "2022-07-01 12:00:00"}, {2, 3, 2, "2022-07-01 12:00:00"}}},
		{"log", "id bigint, user_id int, model varchar(100), model_id bigint, action varchar(7), message text, models longtext, created_at timestamp",
			[][]any{
				{1, 1, "VlanInterface", 1, "UPDATED", "VLAN interface 1 changed", `{"new":{"ipv4bgpmd5secret":"new-` + md5Key + `","ipv4canping":1,"updated_at":"x"},"old":{"ipv4bgpmd5secret":"` + md5Key + `","ipv4canping":0},"changed":{"ipv4bgpmd5secret":"new-` + md5Key + `","ipv4canping":1,"updated_at":"x"}}`, "2022-07-01 12:00:00"},
				{2, 88, "User", 2, "CREATED", "User 2 created", `{"new":{"id":2,"custid":2,"password":"` + hash + `","email":"bob@alpha.example","extra":"{\"api_token\":\"` + plainKey + `\"}"},"old":[],"changed":[]}`, "2022-07-01 12:00:00"},
				{3, 1, "Customer", 66, "DELETED", "", `{"new":[],"old":{"id":66,"name":"Long Gone Ltd"},"changed":[]}`, nil},
				{4, 1, "Customer", 2, "PURGED", "", `{}`, nil},
			}},
		{"sessions", "id varchar(255), payload text", [][]any{{"x", "y"}}},
		{"peering_manager", "id int, custid int, peerid int, email_last_sent datetime, emails_sent int, peered tinyint, rejected tinyint, notes text, created_at timestamp, updated_at timestamp", [][]any{
			{1, 2, 3, "2022-07-01 12:00:00", 2, 0, 1, "Asked twice", "2022-01-01 00:00:00", "2022-07-01 11:00:00"}, {2, 3, 2, nil, nil, nil, nil, nil, nil, nil}, {3, 2, 3, nil, 1, 1, 0, "Up now", nil, "2022-08-01 11:00:00"},
			{4, 2, 99, nil, 0, 0, 0, "Lost", nil, nil}, {5, 2, 2, nil, 0, 0, 0, "", nil, nil}}},
		{"bgp_sessions", "id int, srcipaddressid int, protocol int, dstipaddressid int, packetcount int, last_seen datetime, source varchar(40), created_at timestamp", [][]any{
			{1, 1, 4, 2, 7, "2026-01-10 12:00:00", "192.0.2.250", "2025-06-01 00:00:00"}, {2, 2, 4, 1, 7, "2026-01-10 12:00:00", "192.0.2.250", "2025-06-01 00:00:00"}, {3, 1, 6, 2, 1, "2025-01-10 12:00:00", "", nil},
			{4, 1, 4, 77, 1, "2026-01-10 12:00:00", "", nil}, {5, 1, 4, 3, 1, "2026-01-10 12:00:00", "", nil}}},
		{"nameless_extra", "id int, note text", [][]any{{1, "x"}, {2, "y"}}},
		{"traffic_daily", "id int, cust_id int", nil},
		{"p2p_daily_stats", "id bigint unsigned, day date, cust_id int, peer_id int, ipv4_total_in bigint unsigned, ipv4_total_out bigint unsigned, ipv6_total_in bigint unsigned, ipv6_total_out bigint unsigned, ipv4_max_in bigint unsigned, ipv4_max_out bigint unsigned, ipv6_max_in bigint unsigned, ipv6_max_out bigint unsigned, created_at timestamp", [][]any{
			// Members 2 and 3 on two days: 100 Mbit/s of IPv4 one way for a whole day.
			{1, "2026-01-12", 2, 3, 864_000_000_000, 8_640_000_000_000, 0, nil, 20_000_000, 100_000_000, 0, nil, "2026-01-13 00:10:00"}, {2, "2026-01-12", 3, 2, 8_640_000_000_000, 864_000_000_000, nil, 0, 100_000_000, 20_000_000, nil, 0, "2026-01-13 00:10:00"},
			{3, "2026-01-13", 2, 3, nil, nil, 8_000, 80_000, nil, nil, 80, 800, "2026-01-14 00:10:00"}, // the other side was never written
			{4, "2026-01-13", 2, 77, 8_000, 8_000, 0, 0, 80, 80, 0, 0, "2026-01-14 00:10:00"}, {5, "2026-01-13", 2, 2, 8_000, 8_000, 0, 0, 80, 80, 0, 0, "2026-01-14 00:10:00"}}},
	}}
}

const ruleCols = "id bigint, customer_id int, peer_id int, vlan_id int, received_prefix varchar(43), advertised_prefix varchar(43), protocol smallint, action_advertise varchar(255), action_receive varchar(255), enabled tinyint, order_by int"

// oldInstallation writes the files the fixture refers to.
func oldInstallation(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{
		"storage/app/files/ppp/a/b/ab" + strings.Repeat("0", 62): "order", "storage/files/ppp/c/d/cd" + strings.Repeat("0", 62): "photo",
		"storage/docstore/abc.txt": "rules", "storage/docstore/def.txt": "changed", "storage/docstore_customers/2/ghi.txt": "contract", "storage/docstore_customers/3/jkl.txt": "other",
		".env": "APP_KEY=base64:do-not-read-me\nDB_PASSWORD=\"do-not-read-me\"\nAPP_TIMEZONE=\"Europe/Dublin\"\nIDENTITY_SITENAME='Example IX' # shown on top\nIXP_IRRDB_MIN_V6_SUBNET_SIZE=47\nIXP_DEFAULT_MAXPREFIXES_V4=lots\n" +
			"IXP_RPKI_RTR1_HOST=rtr1.ix.example\nIXP_RPKI_RTR1_PORT=8282\nIXP_RPKI_RTR2_HOST=rtr2.ix.example\nIXP_RPKI_RTR2_PORT=\nIXP_NO_TRANSIT_ASNS_EXCLUDE=174, 701\nPEERING_MATRIX_MIN_AUTH=2\nPEERING_MATRIX_LOOKBACK_DAYS=soon\nIXP_FE_FRONTEND_DISABLED_LOOKING_GLASS=false\nIXP_FE_LAYER2_ADDRESSES_CUST_CAN_EDIT=true\nGRAPHER_ACCESS_IXP=0\nGRAPHER_ACCESS_SWITCH=3\nGRAPHER_ACCESS_VLAN=blah\nGRAPHER_ACCESS_CUSTOMER=own_graphs_only\nGRAPHER_ACCESS_P2P=2\nGRAPHER_BACKEND_SFLOW_ENABLED=true\n",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}
