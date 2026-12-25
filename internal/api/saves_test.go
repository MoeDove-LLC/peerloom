package api

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// versioned maps the address of a full-record save to the table that counts
// its versions, or to the keys of its settings.
var versioned = map[string]string{
	"templates":  "templates",
	"facilities": "facilities", "infrastructures": "infrastructures", "racks": "racks", "vendors": "vendors", "switches": "switches", "switch-ports": "switch_ports",
	"console-servers": "console_servers", "console-connections": "console_connections", "equipment": "equipment", "vlans": "vlans", "ports": "ports", "core-bundles": "core_bundles",
	"patch/panels": "patch_panels", "routers": "routers", "irr-sources": "irr_sources", "contacts": "contacts", "contact-groups": "contact_groups", "member-tags": "tags",
	"registry-objects": "registry_objects", "comparison-sources": "comparison_sources",
	"member-notes": "member_notes", "documents": "documents", "document-folders": "document_folders", "users": "users", "members": "members",
	"mailing-lists": "mailing_lists", "own-pages": "pages",
	"notices": "notices", "menu-links": "menu_links",
	"external-maps": "external_maps",
}
var versionedSettings = map[string][]string{"/ports/settings": {"ports"}, "/routing/settings": {"routing", "irr"}, "/patch/settings": {"patch", "patch.logo"}, "/mail-settings": {"mail"}, "/maps/network": {"map"},
	"/reports/full": {"report_full"}, "/reports/errors": {"report_errors"}, "/reports/changes": {"report_changes"}, "/ptr/settings": {"ptr"}}
var recordPath = regexp.MustCompile(`^/([a-z/-]+)/(\d+)(/(links|vlans|sflow-targets)/\d+|/tags)?$`)

// opened adds the version that a form opened just now would send, so that only
// the tests about conflicts have to care. A version of null stays away.
func (h *harness) opened(method, path string, body any) any {
	h.t.Helper()
	raw, err := json.Marshal(body)
	var fields map[string]json.RawMessage
	if method != "PUT" || err != nil || json.Unmarshal(raw, &fields) != nil || fields == nil {
		return body
	}
	path = strings.TrimPrefix(path, "/api")
	if path == "/settings" {
		if _, given := fields["versions"]; given {
			return body
		}
		var changes map[string]json.RawMessage
		_ = json.Unmarshal(fields["changes"], &changes)
		versions := map[string]int64{}
		for key := range changes {
			section, _, _ := strings.Cut(key, ".")
			if versions[section], err = settingVersion(context.Background(), h.DB, section); err != nil {
				h.t.Fatal(err)
			}
		}
		fields["versions"], _ = json.Marshal(versions)
		return fields
	}
	name, now := "version", int64(0)
	if keys := versionedSettings[path]; keys != nil {
		if now, err = settingVersion(context.Background(), h.DB, keys...); err != nil {
			h.t.Fatal(err)
		}
	} else if m := recordPath.FindStringSubmatch(path); m != nil && versioned[m[1]] != "" {
		if m[1] == "documents" {
			name = "revision"
		}
		_ = h.DB.QueryRow(`SELECT version FROM `+versioned[m[1]]+` WHERE id = ?`, m[2]).Scan(&now) // a record that is gone has none
	} else {
		return body
	}
	if v, given := fields[name]; given && string(v) != "0" {
		return body
	}
	fields[name], _ = json.Marshal(now)
	return fields
}

// stale is the answer to a save whose form was opened on an older version.
type stale struct {
	Error struct {
		Code    string
		Fields  map[string]string
		Details Conflict
	}
}

func portsWith(m obj, more obj) obj {
	out := maps.Clone(m)
	maps.Copy(out, more)
	return out
}

// TestSavesNeedVersion saves every full record the way two people with an open
// form do: the second one is told what the first one changed.
func TestSavesNeedVersion(t *testing.T) {
	h := portsLab(t)
	if _, err := h.DB.Exec(`INSERT INTO console_servers (id,name,vendor_id,rack_id) VALUES (1,'cs1',1,1); INSERT INTO console_connections (id,console_server_id,member_id,port,description) VALUES (1,1,2,'1','router');
		INSERT INTO equipment (id,member_id,rack_id,name) VALUES (1,2,1,'box'); INSERT INTO patch_panels (id,rack_id,name,colo_reference,cable,connector) VALUES (1,1,'P1','PP-1','smf','lc');
		INSERT INTO irr_sources (id,host,sources) VALUES (90,'whois.example.net','RIPE'); INSERT INTO contacts (id,member_id,name) VALUES (1,2,'Ann'); INSERT INTO contact_groups (id,name,kind) VALUES (90,'Night shift','role');
		INSERT INTO tags (id,slug,label) VALUES (1,'gold','Gold'); INSERT INTO member_notes (id,member_id,title,body,created_at,updated_at) VALUES (1,2,'Call','at noon','2026-01-01','2026-01-01');
		INSERT INTO mailing_lists (id,handle,name) VALUES (1,'news','News'); INSERT INTO templates (id,kind,target,name,body,updated_at) VALUES (1,'lines','bird-foot','Mine','# one','2026-01-01');
		INSERT INTO document_folders (id,name) VALUES (1,'Minutes'); INSERT INTO documents (id,name,min_role,updated_at) VALUES (1,'rules.txt','public','2026-01-01');
		INSERT INTO document_versions (document_id,number,size,sha256,storage_key,uploaded_at) VALUES (1,1,5,'x','k','2026-01-01');
		INSERT INTO registry_objects (id,kind,name,channel,source,members) VALUES (1,'as-set','AS-X','ripe','RIPE','rs'); INSERT INTO comparison_sources (id,name,url,ixp_id) VALUES (1,'Other IX','https://other.example/list',0);
		INSERT INTO pages (id,slug,title_en,body_en,min_role,updated_at) VALUES (1,'fees','Fees','Free','public','2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.DB.Exec(`INSERT INTO external_maps (id,name,url,height,min_role) VALUES (1,'LAN','https://maps.example.net/',600,'public')`); err != nil {
		t.Fatal(err)
	}
	in := portsForm(2, 101)
	in["vlans"] = []obj{portsService("192.0.2.10", "", "001122334455")}
	h.must(201, "op", "POST", "/ports", in, nil)
	h.must(200, "op", "POST", "/ports/1/sflow-targets", obj{"ip": "203.0.113.9", "udpPort": 6343}, nil)
	h.must(201, "op", "POST", "/core-bundles", obj{"kind": "l2-lag", "description": "sw1 - sw2", "speedMbps": 10000, "links": []obj{{"portA": 112, "portB": 212, "enabled": true}}}, nil)
	core := h.text(`SELECT id FROM core_links`)
	h.must(200, "op", "POST", "/menu-links", obj{"labelEn": "Wiki", "url": "/wiki", "minRole": "viewer"}, nil)
	h.must(200, "op", "GET", "/switches/1", nil, nil)

	limits := obj{"memberMacs": "off", "minMacs": 1, "maxMacs": 2, "lagFirst": 1, "lagLast": 99, "learnedMacDays": 30}
	var routing struct{ Settings obj }
	h.must(200, "op", "GET", "/routing/settings", nil, &routing.Settings)
	delete(routing.Settings, "version")
	service := portsService("192.0.2.10", "")
	delete(service, "macs")
	forms := map[string]struct{ form, change obj }{
		"/facilities/1":            {obj{"name": "North", "shortName": "n", "tag": "n"}, obj{"city": "Oslo", "country": "NO"}},
		"/infrastructures/1":       {obj{"name": "Main", "shortName": "main", "country": "NO", "primary": true}, obj{"name": "Main site"}},
		"/racks/1":                 {obj{"facilityId": 1, "name": "R1", "countsFrom": "top"}, obj{"notes": "key at the desk"}},
		"/vendors/1":               {obj{"name": "Arista", "shortName": "arista", "lagPrefix": "Port-channel"}, obj{"lagPrefix": "Po"}},
		"/console-servers/1":       {obj{"name": "cs1", "vendorId": 1, "rackId": 1}, obj{"model": "X"}},
		"/console-connections/1":   {obj{"serverId": 1, "memberId": 2, "port": "1", "description": "router"}, obj{"port": "2"}},
		"/equipment/1":             {obj{"memberId": 2, "rackId": 1, "name": "box"}, obj{"name": "big box"}},
		"/switches/3":              {obj{"name": "sw3", "hostname": "sw3.example.net", "snmpPort": 161, "infrastructureId": 2, "rackId": 2, "vendorId": 2, "confirm": true}, obj{"notes": "loud"}},
		"/switch-ports/305":        {obj{"name": "Et5", "role": "unset", "active": true}, obj{"role": "peering"}},
		"/vlans/2":                 {obj{"infrastructureId": 1, "name": "Test LAN", "tag": 11, "configName": "test", "ipv4": "192.0.2.0/25"}, obj{"tag": 12}},
		"/routers/3":               {obj{"handle": "rc1-v4", "name": "RC1", "shortName": "rc1", "vlanId": 1, "family": 4, "kind": "collector", "asn": 65500, "routerId": "192.0.2.126", "peeringIp": "192.0.2.126", "software": "bird2", "softwareVersion": "2.17.1", "lookingGlassAccess": "public", "largeCommunities": true}, obj{"name": "Collector"}},
		"/irr-sources/90":          {obj{"host": "whois.example.net", "sources": "RIPE"}, obj{"sources": "RIPE,RADB"}},
		"/patch/panels/1":          {obj{"name": "P1", "coloReference": "PP-1", "rackId": 1, "cable": "smf", "connector": "lc", "coloNumbering": "simplex", "defaultChargeable": "no"}, obj{"notes": "behind the door"}},
		"/ports/1":                 {obj{"description": ""}, obj{"mtu": 9000}},
		"/ports/1/links/1":         {obj{"switchPortId": 101, "speedMbps": 10000}, obj{"speedMbps": 1000}},
		"/ports/1/vlans/1":         {service, obj{"busyHost": true}},
		"/ports/1/sflow-targets/1": {obj{"ip": "203.0.113.9", "udpPort": 6343}, obj{"udpPort": 6344}},
		"/core-bundles/1":          {obj{"description": "sw1 - sw2", "speedMbps": 10000, "links": []obj{{"id": json.Number(core), "enabled": true}}}, obj{"speedMbps": 40000}},
		"/contacts/1":              {obj{"name": "Ann"}, obj{"phone": "+4712345678"}},
		"/contact-groups/90":       {obj{"name": "Night shift", "kind": "role", "active": true}, obj{"maxPerMember": 2}},
		"/member-tags/1":           {obj{"slug": "gold", "label": "Gold"}, obj{"label": "Golden"}},
		"/members/2/tags":          {obj{"tagIds": []int{}}, obj{"tagIds": []int{1}}},
		"/member-notes/1":          {obj{"title": "Call", "body": "at noon", "internal": true}, obj{"body": "at one"}},
		"/documents/1":             {obj{"name": "rules.txt", "minRole": "public"}, obj{"minRole": "viewer"}},
		"/document-folders/1":      {obj{"name": "Minutes"}, obj{"name": "Board"}},
		"/mailing-lists/1":         {obj{"handle": "news", "name": "News"}, obj{"address": "news@example.net"}},
		"/own-pages/1":             {obj{"slug": "fees", "titleEn": "Fees", "bodyEn": "Free", "minRole": "public", "inMenu": true}, obj{"bodyZh": "免费"}},
		"/users/3":                 {obj{"username": "view", "name": "Vi", "email": "v@example.net"}, obj{"phone": "+4712345678"}},
		"/templates/1":             {obj{"kind": "lines", "target": "bird-foot", "name": "Mine", "body": "# one\n", "enabled": true}, obj{"body": "# two\n"}},
		"/ports/settings":          {limits, obj{"maxMacs": 5}},
		"/notices/1":               {obj{"textEn": "Hello", "shown": true}, obj{"textZh": "你好"}},
		"/menu-links/1":            {obj{"labelEn": "Wiki", "url": "https://wiki.example.net", "minRole": "viewer"}, obj{"labelZh": "维基"}},
		"/routing/settings":        {routing.Settings, obj{"refreshHours": 7}},
		"/patch/settings":          {obj{"exchange": "IX", "address": "Street 1", "supportEmail": "noc@example.net", "language": "en", "validDays": 30}, obj{"validDays": 60}},
		"/registry-objects/1":      {obj{"type": "as-set", "name": "AS-X", "channel": "ripe", "members": "rs", "style": "simple"}, obj{"before": "descr: Members"}},
		"/comparison-sources/1":    {obj{"name": "Other IX", "url": "https://other.example/list", "ixpId": 0}, obj{"ixpId": 2}},
		"/mail-settings":           {obj{"host": "127.0.0.1", "port": 25, "security": "none", "fromName": "IX", "fromAddress": "ix@example.net"}, obj{"port": 26}},

		"/external-maps/1": {obj{"name": "LAN", "url": "https://maps.example.net/", "frameHeight": 600, "minRole": "public"}, obj{"frameHeight": 700}},
		"/maps/network":    {obj{"places": []obj{{"id": 1, "x": 10, "y": 20}}}, obj{"places": []obj{{"id": 1, "x": 30, "y": 20}}}},
		"/reports/full":    {obj{"recipients": []string{"noc@example.net"}, "weekday": "monday", "hour": 8, "percent": 80}, obj{"percent": 90}},
		"/reports/changes": {obj{"weekday": "daily", "hour": 8, "spread": 1.5}, obj{"enabled": true, "hour": 9}},
		"/ptr/settings":    {obj{"ttl": 1}, obj{"ttl": 300}},
	}
	for path, x := range forms {
		t.Run(path, func(t *testing.T) {
			defer func(outer *testing.T) { h.t = outer }(h.t)
			h.t = t
			name := "version"
			if path == "/documents/1" {
				name = "revision"
			}
			now := func() int64 {
				var v struct{ Version, Revision int64 }
				raw, _ := json.Marshal(h.opened("PUT", path, obj{}))
				_ = json.Unmarshal(raw, &v)
				return max(v.Version, v.Revision)
			}
			// First as it is, so that defaults the form fills in do not count later.
			h.must(200, "op", "PUT", path, x.form, nil)
			opened := now()
			if opened < 1 {
				t.Fatalf("no version: %d", opened)
			}
			var bad stale
			h.must(422, "op", "PUT", path, portsWith(x.form, obj{name: nil}), &bad)
			if len(bad.Error.Fields) != 1 || bad.Error.Fields[name] != "required" {
				t.Errorf("without a version: %+v", bad.Error)
			}
			first := portsWith(x.form, x.change)
			h.must(200, "op", "PUT", path, portsWith(first, obj{name: opened}), nil)
			if now() == opened {
				t.Error("the change did not count")
			}
			bad = stale{}
			h.must(409, "op", "PUT", path, portsWith(x.form, obj{name: opened}), &bad)
			current, _ := bad.Error.Details.Current.(map[string]any)
			if bad.Error.Code != "conflict" || bad.Error.Details.ChangedBy != "op" || bad.Error.Details.ChangedAt == "" || current == nil {
				t.Fatalf("conflict: %+v", bad.Error)
			}
			if got, _ := current[name].(float64); int64(got) != now() {
				t.Errorf("current is version %v of %d", current[name], now())
			}
			// The form shows what changed by the names of its own fields.
			if m := regexp.MustCompile(`^/ports/1/(links|vlans|sflow-targets)/`).FindStringSubmatch(path); m != nil {
				key := map[string]string{"sflow-targets": "sflowTargets"}[m[1]]
				current = current[cmp.Or(key, m[1])].([]any)[0].(map[string]any)
			}
			raw, _ := json.Marshal(first)
			sent := map[string]any{}
			_ = json.Unmarshal(raw, &sent)
			delete(sent, "confirm") // answers a question
			delete(sent, "tagIds")  // shown as tags
			for key, want := range sent {
				got, there := current[key]
				_, deep := want.(map[string]any)
				_, list := want.([]any)
				if !there || !deep && !list && got != want {
					t.Errorf("current has %s %v, saved was %v", key, got, want)
				}
			}
			// Saving what is there already changes nothing for others with an open form.
			opened = now()
			h.must(200, "op", "PUT", path, first, nil)
			if now() != opened {
				t.Error("saving without a change counted as one")
			}
		})
	}
	// A new full-record save has to join them, or say here why it needs none.
	none := map[string]string{
		"/settings": "has versions for each section, see below", "/oui": "a file", "/session/member": "a choice of the session", "/memberships/{id}": "one field",
		"/members/{id}/route-server-rules/{rule}": "the rules have a revision of their own", "/members/{id}/route-server-rules/order": "the rules have a revision of their own",
		"/account": "see TestSavesAccount", "/account/keys/{id}": "its owner alone", "/account/app-passwords/{id}": "its owner alone", "/account/mailing-lists": "its owner alone", "/account/password": "its owner alone", "/account/second-factor": "its owner alone", "/account/username": "its owner alone",
		"/account/notices": "its owner alone", "/members/{id}/watch": "a choice of the reader", "/member-notes/{id}/watch": "a choice of the reader",
		"/members/{id}/peering/partners/{partner}/mark": "one field", "/members/{id}/peering/partners/{partner}/notes": "compares the text it started from and answers notes_changed",
		"/members/{id}/peering/templates/{language}": "a version of its own, see TestPeeringTemplateConflict",
		"/reports/{report}":                          "above, with the names of two of the reports",
		"/v4/ping":                                   "changes nothing", "/v4/test": "changes nothing", "/v4/test-auth": "changes nothing",
	}
	all := chi.NewRouter()
	h.Mount(all)
	numbers := regexp.MustCompile(`/\d+`)
	known := []string{}
	for path := range forms {
		known = append(known, numbers.ReplaceAllString(path, "/#"))
	}
	params := regexp.MustCompile(`/\{\w+\}`)
	if err := chi.Walk(all, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == "PUT" && none[route] == "" && !slices.Contains(known, params.ReplaceAllString(route, "/#")) {
			t.Errorf("PUT %s is not tested for conflicts", route)
		}
		return nil
	}); err != nil {
		t.Error(err)
	}
}

// Records imported from the older system lack values that new ones must have.
// Changing something else must not need them; the gap itself still counts as
// soon as somebody touches it.
func TestSavesWithOldGaps(t *testing.T) {
	h := portsLab(t)
	if _, err := h.DB.Exec(`UPDATE infrastructures SET country = NULL, is_primary = id = 1; UPDATE port_links SET speed_mbps = NULL;
		INSERT INTO console_servers (id,name,vendor_id,rack_id) VALUES (1,'cs1',1,1);
		INSERT INTO console_connections (id,console_server_id,member_id,port,description,serial_settings) VALUES (1,1,2,'1','','{"autobaud":false,"speed":1234}');
		INSERT INTO ports (id,member_id) VALUES (50,2),(51,1),(52,1); INSERT INTO port_links (id,port_id,state) VALUES (50,50,'connected'),(51,51,'connected'),(52,52,'connected');
		INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_hostname) VALUES (50,50,1,0,'old name');
		INSERT INTO core_bundles (id,kind,description,graph_title) VALUES (50,'ecmp','','x'); INSERT INTO core_links (id,bundle_id,link_a_id,link_b_id) VALUES (50,50,51,52)`); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		path         string
		form, broken obj // broken touches the field with the gap
		fields       map[string]string
	}{
		{"/facilities/1", obj{"name": "North", "shortName": "n", "tag": "n", "nocPhone": "+47 1"}, obj{"country": "Norway"}, map[string]string{"country": "country"}},
		{"/infrastructures/1", obj{"name": "Main", "shortName": "main", "primary": true, "notes": "x"}, obj{"country": "Norway"}, map[string]string{"country": "country"}},
		{"/racks/1", obj{"facilityId": 1, "name": "R1", "notes": "x"}, obj{"countsFrom": "left"}, map[string]string{"countsFrom": "choice"}},
		{"/vendors/2", obj{"name": "Plain", "lagPrefix": "ae"}, obj{"name": ""}, map[string]string{"name": "required"}},
		{"/console-connections/1", obj{"serverId": 1, "memberId": 2, "port": "2", "description": "", "line": obj{"speed": 1234}}, obj{"line": obj{"speed": 12345}}, map[string]string{"speed": "choice"}},
		{"/ports/50/links/50", obj{"switchPortId": 0, "speedMbps": 0, "notes": "x"}, obj{"speedMbps": -1}, map[string]string{"speedMbps": "range"}},
		{"/ports/50/vlans/50", obj{"ipv4": obj{"hostname": "old name"}, "ipv6": obj{}, "notes": "x"}, obj{"ipv6": obj{"enabled": true}}, map[string]string{"ipv6.address": "required"}},
		{"/core-bundles/50", obj{"description": "", "graphTitle": "x", "cost": 5, "links": []obj{{"id": 50}}}, obj{"links": []obj{{"id": 50, "subnet": "10.0.0.0/8"}}}, map[string]string{"links.0.subnet": "point_to_point"}},
	} {
		h.must(200, "op", "PUT", x.path, x.form, nil)
		h.refused("PUT", x.path, portsWith(x.form, x.broken), x.fields)
	}
	// A new record has to be complete.
	h.refused("POST", "/infrastructures", obj{"name": "New", "shortName": "new"}, map[string]string{"country": "required"})
	h.refused("POST", "/vendors", obj{"name": "New"}, map[string]string{"shortName": "required"})
	h.refused("POST", "/facilities", obj{"name": "New", "shortName": "new", "tag": "new"}, map[string]string{"city": "required", "country": "required"})
}

// Two saves that arrive together cannot both win.
func TestSavesTogether(t *testing.T) {
	h := portsLab(t)
	h.must(200, "op", "PUT", "/racks/1", obj{"facilityId": 1, "name": "R1", "countsFrom": "top"}, nil)
	for range 5 {
		codes := make(chan int, 2)
		body := h.opened("PUT", "/racks/1", obj{"facilityId": 1, "name": "R1", "countsFrom": "top"}).(map[string]json.RawMessage)
		for _, notes := range []string{h.text(`SELECT 'a' || version FROM racks WHERE id = 1`), h.text(`SELECT 'b' || version FROM racks WHERE id = 1`)} {
			mine := maps.Clone(body)
			mine["notes"], _ = json.Marshal(notes)
			go func() { codes <- h.raw("op", "PUT", "/racks/1", mine).Code }()
		}
		if a, b := <-codes, <-codes; a+b != 200+409 {
			t.Errorf("two saves at once: %d and %d", a, b)
		}
	}
}

// What shows in a port's dialogs also changes from elsewhere.
func TestSavesPortFromElsewhere(t *testing.T) {
	h := portsLab(t)
	in := portsForm(5, 101)
	in["links"].([]obj)[0]["fanoutSwitchPortId"] = 102
	in["vlans"] = []obj{portsService("192.0.2.10", "", "001122334455")}
	h.must(201, "op", "POST", "/ports", in, nil)
	h.must(201, "op", "POST", "/core-bundles", obj{"kind": "ecmp", "description": "a - b", "speedMbps": 10000, "links": []obj{{"portA": 112, "portB": 212, "subnet": "10.0.0.0/31"}}}, nil)
	version := func(port int) string { return h.text(`SELECT version FROM ports WHERE id = ?`, port) }
	for name, x := range map[string]struct {
		ports []int
		do    func()
	}{
		"MAC address":  {[]int{1}, func() { h.must(200, "op", "POST", "/ports/1/vlans/1/macs", obj{"mac": "0011223344bb"}, nil) }},
		"state":        {[]int{1, 2}, func() { h.must(200, "op", "POST", "/ports/1/state", obj{"state": "disabled"}, nil) }},
		"mirrored":     {[]int{1, 2}, func() { h.must(200, "op", "PUT", "/ports/1/links/1", obj{"switchPortId": 101, "speedMbps": 2500}, nil) }},
		"another VLAN": {[]int{1}, func() { h.must(200, "op", "POST", "/ports/1/vlans", obj{"vlanId": 2}, nil) }},
		"sFlow": {[]int{1}, func() {
			h.must(200, "op", "POST", "/ports/1/sflow-targets", obj{"ip": "203.0.113.9", "udpPort": 6343}, nil)
		}},
		"core link": {[]int{3, 4}, func() {
			h.must(200, "op", "PUT", "/core-bundles/1", obj{"description": "a - b", "speedMbps": 40000, "links": []obj{{"id": 1, "subnet": "10.0.0.0/31"}}}, nil)
		}},
	} {
		before := map[int]string{}
		for _, id := range x.ports {
			before[id] = version(id)
		}
		x.do()
		for _, id := range x.ports {
			if version(id) == before[id] {
				t.Errorf("%s: port %d still has version %s", name, id, before[id])
			}
		}
	}
	// Reading the switches is no change.
	before := version(1)
	if _, err := h.DB.Exec(`UPDATE switch_ports SET oper_state = 2, last_polled_at = '2026-01-01T00:00:00Z'; INSERT INTO learned_macs VALUES (1,1,'0011223344cc','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if version(1) != before {
		t.Error("a poll counts as a change of the port")
	}
}

// A form that was open while the account was blocked must not let it in again.
func TestSavesUserBlock(t *testing.T) {
	h := newPeople(t)
	h.want(200, "", "op", "PUT", "/users/3", object{"username": "view", "name": "Vi", "email": "v@example.net"}, nil)
	var opened, u User
	h.want(200, "", "op", "GET", "/users/3", nil, &opened)
	for user, code := range map[string]string{"": "signed_out", "view": "forbidden", "mgr": "forbidden"} {
		h.want(map[string]int{"signed_out": 401, "forbidden": 403}[code], code, user, "POST", "/users/3/block", nil, nil)
	}
	h.want(200, "", "op", "POST", "/users/3/block", nil, &u)
	h.want(401, "signed_out", "view", "GET", "/account", nil, nil)
	form := object{"username": "view", "name": "Vi", "email": "v@example.net", "phone": "1", "version": opened.Version}
	h.want(409, "conflict", "op", "PUT", "/users/3", form, nil)
	form["disabled"] = false
	h.want(400, "bad_json", "op", "PUT", "/users/3", form, nil)
	if h.scalar(`SELECT disabled FROM users WHERE id = 3`) != "1" {
		t.Error("a stale form unblocked the account")
	}
	h.want(200, "", "op", "POST", "/users/3/block", nil, nil) // again: nothing happens
	if n := h.scalar(`SELECT count(*) FROM audit_log WHERE entity = 'user' AND entity_id = 3 AND action = 'block'`); n != "1" {
		t.Errorf("%s entries for one block", n)
	}
	h.want(200, "", "op", "POST", "/users/3/unblock", nil, &u)
	if u.Disabled || h.scalar(`SELECT action FROM audit_log ORDER BY id DESC LIMIT 1`) != "unblock" {
		t.Errorf("unblock: %+v", u)
	}
	// The last operator who can sign in cannot be blocked, whoever asks.
	h.want(409, "own_account", "op", "POST", "/users/1/block", nil, nil)
	h.want(404, "not_found", "op", "POST", "/users/99/block", nil, nil)
}

// Operators edit the name, phone and language of a person who may have the page
// about their own account open.
func TestSavesAccount(t *testing.T) {
	h := newPeople(t)
	h.want(200, "", "op", "PUT", "/users/3", object{"username": "view", "name": "Vi", "email": "v@example.net"}, nil)
	var opened, now Account
	h.want(200, "", "view", "GET", "/account", nil, &opened)
	form := func(more object) object {
		out := object{"name": opened.Name, "language": "en", "defaultMemberId": nil, "version": opened.Version}
		maps.Copy(out, more)
		return out
	}
	h.want(422, "invalid version=required", "view", "PUT", "/account", form(object{"version": nil}), nil)
	h.want(200, "", "op", "PUT", "/users/3", object{"username": "view", "name": "Vi", "email": "v@example.net", "phone": "+4712345678"}, nil)
	var bad stale
	if c := h.call("view", "PUT", "/account", form(nil), &bad); c != 409 || bad.Error.Code != "conflict" || !bad.Error.Details.ByExchange || bad.Error.Details.ChangedAt == "" {
		t.Fatalf("stale: %d %+v", c, bad.Error)
	}
	if current, _ := bad.Error.Details.Current.(map[string]any); current["phone"] != "+4712345678" || current["members"] == nil {
		t.Errorf("current: %+v", bad.Error.Details.Current)
	}
	h.want(200, "", "view", "GET", "/account", nil, &opened)
	h.want(200, "", "view", "PUT", "/account", form(object{"defaultMemberId": opened.Members[0].ID, "phone": opened.Phone}), &now)
	if now.Version <= opened.Version || now.Phone != "+4712345678" {
		t.Errorf("saved: %+v after version %d", now, opened.Version)
	}
	h.want(409, "conflict", "view", "PUT", "/account", form(nil), nil)
}

// A change that nobody logged for this record, such as one that follows from
// another record, must not be blamed on whoever changed it before.
func TestSavesBlameNobody(t *testing.T) {
	h := portsLab(t)
	if _, err := h.DB.Exec(`INSERT INTO contacts (id,member_id,name) VALUES (1,2,'Ann'); INSERT INTO contact_groups (id,name,kind) VALUES (90,'Night shift','role'); INSERT INTO contact_group_members (contact_id,group_id) VALUES (1,90);
		INSERT INTO audit_log (actor_id,action,entity,entity_id,summary,at) VALUES (1,'update','contact',1,'Ann','2020-01-01T00:00:00Z')`); err != nil { // from before the versions
		t.Fatal(err)
	}
	opened := json.Number(h.text(`SELECT version FROM contacts WHERE id = 1`))
	if _, err := h.DB.Exec(`DELETE FROM contact_groups WHERE id = 90`); err != nil {
		t.Fatal(err)
	}
	var bad stale
	h.must(409, "op", "PUT", "/contacts/1", obj{"name": "Ann", "version": opened}, &bad)
	if d := bad.Error.Details; d.ChangedBy != "" || d.ChangedAt != "" {
		t.Errorf("blames %q at %q", d.ChangedBy, d.ChangedAt)
	}
	// A new record can get the number of a deleted one, whose log stays.
	if _, err := h.DB.Exec(`INSERT INTO audit_log (actor_id,action,entity,entity_id,summary,version,at) SELECT 1,'update','contact',1,'Old',version,'2020-01-01T00:00:00Z' FROM contacts WHERE id = 1;
		INSERT INTO audit_log (actor_id,action,entity,entity_id,summary,at) VALUES (1,'delete','contact',1,'Old','2020-01-02T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	bad = stale{}
	h.must(409, "op", "PUT", "/contacts/1", obj{"name": "Ann", "version": opened}, &bad)
	if d := bad.Error.Details; d.ChangedBy != "" || d.ChangedAt != "" {
		t.Errorf("blames %q at %q for the record before", d.ChangedBy, d.ChangedAt)
	}
}

// Members resold by the one that goes lose their reseller, which their form shows.
func TestSavesResellerGone(t *testing.T) {
	h := portsLab(t)
	if _, err := h.DB.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,is_reseller,status) VALUES (80,'Gone','gone','Gone','full',1,'normal'); UPDATE members SET reseller_id = 80, left_on = '2020-01-01' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	before := h.text(`SELECT version FROM members WHERE id = 2`)
	h.must(204, "op", "DELETE", "/members/80", obj{"confirm": "gone"}, nil)
	if h.text(`SELECT coalesce(reseller_id,0) FROM members WHERE id = 2`) != "0" || h.text(`SELECT version FROM members WHERE id = 2`) == before {
		t.Error("the member lost its reseller without a new version")
	}
}

// Saving settings as they are does not make somebody the author of what another
// person changed.
func TestSavesSettingsAuthor(t *testing.T) {
	h := portsLab(t)
	for path, body := range map[string]obj{
		"/ports/settings":   {"memberMacs": "off", "minMacs": 1, "maxMacs": 2, "lagFirst": 1, "lagLast": 99, "learnedMacDays": 30},
		"/routing/settings": {"maxLen4": 24, "maxLen6": 48, "maxPrefixes4": 100, "maxPrefixes6": 100, "refreshHours": 6},
		"/patch/settings":   {"exchange": "IX", "address": "Street 1", "supportEmail": "noc@example.net", "language": "en", "validDays": 30},
		"/mail-settings":    {"host": "127.0.0.1", "port": 587, "security": "starttls", "username": "ix", "password": "secret", "fromName": "IX", "fromAddress": "ix@example.net"},
		"/ptr/settings":     {"ttl": 300},
		"/settings":         {"changes": obj{"exchange.city": "Oslo"}},
	} {
		h.must(200, "op", "PUT", path, body, nil)
		if _, err := h.DB.Exec(`UPDATE settings SET updated_by = 3, updated_at = '2026-01-01T00:00:00Z'`); err != nil {
			t.Fatal(err)
		}
		h.must(200, "op", "PUT", path, body, nil)
		if n := h.text(`SELECT count(*) FROM settings WHERE updated_by IS NOT 3 OR updated_at <> '2026-01-01T00:00:00Z'`); n != "0" {
			t.Errorf("%s: an unchanged save took over: %s", path, h.text(`SELECT group_concat(key) FROM settings WHERE updated_by IS NOT 3 OR updated_at <> '2026-01-01T00:00:00Z'`))
		}
		if _, err := h.DB.Exec(`DELETE FROM settings`); err != nil {
			t.Fatal(err)
		}
	}
}

// The settings of a page are saved section by section.
func TestSavesSettingsSections(t *testing.T) {
	h := newHarness(t)
	var all struct {
		Sections []struct {
			ID      string
			Version int64
		}
	}
	if c := h.call("op", "GET", "/settings", nil, &all); c != 200 || len(all.Sections) < 2 {
		t.Fatalf("settings: %d %+v", c, all)
	}
	versions := map[string]int64{}
	for _, s := range all.Sections {
		versions[s.ID] = s.Version
	}
	save := func(changes, versions any) (int, stale) {
		var bad stale
		return h.call("op", "PUT", "/settings", obj{"changes": changes, "versions": versions}, &bad), bad
	}
	if c, bad := save(obj{"exchange.city": "Oslo"}, obj{}); c != 422 || bad.Error.Fields["version"] != "required" {
		t.Errorf("without a version: %d %+v", c, bad)
	}
	if c, bad := save(obj{"exchange.city": "Oslo"}, versions); c != 200 {
		t.Errorf("first: %d %+v", c, bad)
	}
	if c, bad := save(obj{"exchange.city": "Bergen"}, versions); c != 409 || bad.Error.Code != "conflict" || bad.Error.Details.ChangedBy != "op" || bad.Error.Details.Current == nil {
		t.Errorf("second: %d %+v", c, bad)
	}
}
