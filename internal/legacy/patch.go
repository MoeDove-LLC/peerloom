package legacy

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

var (
	chargeables = map[int64]string{0: "no", 1: "yes", 2: "no", 3: "half", 4: "other"}
	owners      = map[int64]string{0: "", 1: "member", 2: "ixp", 3: "provider", 4: "facility", 5: "other"}
	patchStates = map[int64]string{1: "available", 2: "awaiting_xconnect", 3: "connected", 4: "awaiting_cease", 5: "ceased", 6: "broken", 7: "reserved", 8: "prewired", 999: "other"}
)

func (im *importer) patchPanels() error {
	if err := im.each("patch_panel", "patch_panels", func(r *row) error {
		rack, err := im.parent(r, "cabinet_id", "cabinet", "racks")
		if err != nil {
			return err
		}
		name := first(r.text("name"), "Patch panel "+r.key)
		return im.put("patch_panels", cols{"id": r.int("id"), "rack_id": rack, "name": name, "colo_reference": first(r.text("colo_reference"), name),
			"cable":          r.code("cable_type", map[int64]string{1: "utp", 2: "smf", 3: "mmf", 999: "other"}, "other", "other"),
			"connector":      r.code("connector_type", map[int64]string{1: "rj45", 2: "sc", 3: "lc", 4: "mu", 999: "other"}, "other", "other"),
			"colo_numbering": r.code("colo_pp_type", map[int64]string{0: "simplex", 1: "duplex"}, "duplex", "duplex"), "port_prefix": r.text("port_prefix"), "installed_on": r.day("installation_date"),
			"active": r.isNull("active") || r.bool("active"), "default_chargeable": r.code("chargeable", chargeables, "no", "other"), "u_position": r.positive("u_position"),
			"mounted": orNil(r.code("mounted_at", map[int64]string{0: "", 1: "front", 2: "rear"}, "", "")), "notes": r.unescaped("location_notes")})
	}); err != nil {
		return err
	}
	return im.patchPorts()
}

func (im *importer) patchPorts() error {
	type position struct{ panel, number int64 }
	holder, highest := map[position]int64{}, map[int64]int64{}
	if err := im.preview("patch_panel_port", func(r *row) {
		k := position{r.int("patch_panel_id"), r.int("number")}
		if _, ok := holder[k]; !ok && k.number > 0 {
			holder[k] = r.int("id")
		}
		highest[k.panel] = max(highest[k.panel], k.number)
	}); err != nil {
		return err
	}
	type lead struct {
		panel   int64
		state   string
		changed any
		taken   bool
	}
	leads := map[int64]*lead{}
	type second struct {
		of int64
		v  cols
	}
	var seconds []second
	if err := im.each("patch_panel_port", "patch_ports", func(r *row) error {
		id, panel, number := r.int("id"), r.int("patch_panel_id"), r.int("number")
		if !im.known("patch_panel", panel) {
			return r.skip("belongs to no patch panel")
		}
		if holder[position{panel, number}] != id {
			highest[panel]++
			number = highest[panel]
			r.warn("shared its number with another port of the panel; moved to the end")
		}
		// The older system printed the day of each download on a letter and noted
		// none, so a letter may be from yesterday. Counting from the import lets
		// no genuine one look expired.
		state, issued := r.code("state", patchStates, "other", "other"), any(nil)
		if r.text("loa_code") != "" {
			if issued = im.now.In(im.zone).Format(time.DateOnly); state == "awaiting_xconnect" {
				r.warn("the older system noted no date for the letter of authority; it counts from today")
			}
		}
		v := cols{"id": id, "panel_id": panel, "number": number, "state": state, "switch_port_id": im.link(r, "switch_port_id", "switchport"), "member_id": im.link(r, "customer_id", "cust"),
			"description": r.opt("description"), "notes": r.unescaped("notes"), "private_notes": r.unescaped("private_notes"), "internal_use": r.bool("internal_use"), "chargeable": r.code("chargeable", chargeables, "no", "other"),
			"owned_by": orNil(r.code("owned_by", owners, "", "other")), "colo_circuit_ref": r.opt("colo_circuit_ref"), "colo_billing_ref": r.opt("colo_billing_ref"), "ticket_ref": r.opt("ticket_ref"), "loa_code": r.opt("loa_code"),
			"loa_issued_on": issued, "assigned_on": r.day("assigned_at"), "connected_on": r.day("connected_at"), "cease_requested_on": r.day("cease_requested_at"), "ceased_on": r.day("ceased_at"), "state_changed_on": r.day("last_state_change")}
		if of := r.int("duplex_master_id"); of != 0 {
			seconds = append(seconds, second{of, v})
			return nil
		}
		leads[id] = &lead{panel: panel, state: v["state"].(string), changed: v["state_changed_on"]}
		return im.put("patch_ports", v)
	}); err != nil {
		return err
	}
	t := im.rep.table("patch_panel_port")
	for _, s := range seconds {
		key := fmt.Sprint(s.v["id"])
		l := leads[s.of]
		if l == nil || l.taken || l.panel != s.v["panel_id"].(int64) {
			t.Warn.add("was paired with a port that is missing, on another panel or already paired; now a port of its own", key)
			if err := im.put("patch_ports", s.v); err != nil {
				return err
			}
			continue
		}
		l.taken = true
		if s.v["member_id"] != nil || s.v["switch_port_id"] != nil {
			t.Warn.add("second strand named a member or switch port; only the first strand keeps those", key)
		}
		if s.v["state"] != l.state {
			t.Warn.add("second strand had another state than the first; it follows the first now", key)
		}
		s.v["pair_of_id"], s.v["state"], s.v["state_changed_on"], s.v["member_id"], s.v["switch_port_id"] = s.of, l.state, l.changed, nil, nil
		if err := im.put("patch_ports", s.v); err != nil {
			return err
		}
	}
	return nil
}

// connection is what the history pages show of a finished cross-connect. The
// older system kept no copy of the panel, so that part is as it is today.
type connection struct {
	Reference        string  `json:"reference"`
	Panel            string  `json:"panel"`
	PanelColo        string  `json:"panelColo"`
	Name             string  `json:"name"`
	Number           int64   `json:"number"`
	Facility         string  `json:"facility"`
	Rack             string  `json:"rack"`
	RackColo         string  `json:"rackColo"`
	Cable            string  `json:"cable"`
	Connector        string  `json:"connector"`
	State            string  `json:"state"`
	Description      string  `json:"description"`
	Notes            string  `json:"notes"`
	PrivateNotes     string  `json:"privateNotes"`
	InternalUse      bool    `json:"internalUse"`
	Chargeable       string  `json:"chargeable"`
	OwnedBy          *string `json:"ownedBy"`
	ColoCircuitRef   string  `json:"coloCircuitRef"`
	ColoBillingRef   string  `json:"coloBillingRef"`
	TicketRef        string  `json:"ticketRef"`
	AssignedOn       *string `json:"assignedOn"`
	ConnectedOn      *string `json:"connectedOn"`
	CeaseRequestedOn *string `json:"ceaseRequestedOn"`
	CeasedOn         string  `json:"ceasedOn"`
}

func given(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func maybe(v any) *string {
	if s := str(v); s != "" {
		return &s
	}
	return nil
}

func (im *importer) patchHistory() error {
	// Strands of one connection were archived as rows of their own.
	other := map[int64]int64{} // lead → number of its second strand
	if err := im.preview("patch_panel_port_history", func(r *row) {
		if of := r.int("duplex_master_id"); of != 0 && of != r.int("id") {
			other[of] = r.int("number")
		}
	}); err != nil {
		return err
	}
	if err := im.each("patch_panel_port_history", "patch_history", func(r *row) error {
		id, port, number := r.int("id"), r.int("patch_panel_port_id"), r.int("number")
		if !im.known("patch_panel_port", port) {
			return r.skip("belongs to no patch panel port")
		}
		// The older system kept numbers of deleted members. A new member could
		// get such a number and would then see this history, so only the name stays.
		var member any
		if n := r.int("cust_id"); im.known("cust", n) {
			member = n
		} else if n != 0 {
			r.warn("names a member that no longer exists; its name was kept")
		}
		c := connection{Reference: fmt.Sprintf("PPP-%05d", port), Number: number, State: r.code("state", patchStates, "other", "other"), Description: r.text("description"), Notes: str(r.unescaped("notes")),
			PrivateNotes: str(r.unescaped("private_notes")), InternalUse: r.bool("internal_use"), Chargeable: r.code("chargeable", chargeables, "no", "other"), OwnedBy: maybe(orNil(r.code("owned_by", owners, "", "other"))),
			ColoCircuitRef: r.text("colo_circuit_ref"), ColoBillingRef: r.text("colo_billing_ref"), TicketRef: r.text("ticket_ref"), AssignedOn: maybe(r.day("assigned_at")), ConnectedOn: maybe(r.day("connected_at")),
			CeaseRequestedOn: maybe(r.day("cease_requested_at")), CeasedOn: str(r.day("ceased_at"))}
		if err := im.tx.QueryRowContext(im.ctx, `SELECT pp.name, pp.colo_reference, pp.port_prefix || ?, f.name, k.name, coalesce(k.colo_reference, ''), pp.cable, pp.connector
			FROM patch_ports p JOIN patch_panels pp ON pp.id = p.panel_id JOIN racks k ON k.id = pp.rack_id JOIN facilities f ON f.id = k.facility_id WHERE p.id = ?`, fmt.Sprint(number), port).
			Scan(&c.Panel, &c.PanelColo, &c.Name, &c.Facility, &c.Rack, &c.RackColo, &c.Cable, &c.Connector); err != nil {
			return err
		}
		if n := other[id]; n != 0 {
			c.Name += fmt.Sprint("/", n)
		}
		snapshot, err := json.Marshal(c)
		if err != nil {
			return err
		}
		archived := r.recorded("created_at", "ceased_at")
		if last := max(str(r.day("cease_requested_at")), str(r.day("connected_at")), str(r.day("assigned_at"))); archived == "" && last != "" {
			archived = im.dayStart(last)
			r.warn("does not say when it ended; the last date it holds was used")
		} else if archived == "" {
			archived = r.created()
		}
		v := cols{"id": id, "patch_port_id": port, "member_id": member, "member_name": r.opt("customer"), "switch_port": r.opt("switchport"), "archived_at": archived, "snapshot": string(snapshot)}
		lead := r.int("duplex_master_id")
		if lead != 0 && lead != id {
			im.strandOf[id] = lead
		}
		if c.CeasedOn == "" {
			v["cause"] = "moved" // a moved connection was archived without a cease date
		}
		return im.put("patch_history", v)
	}); err != nil {
		return err
	}
	for id, lead := range im.strandOf {
		if !im.known("patch_panel_port_history", lead) || !im.known("patch_panel_port_history", id) {
			delete(im.strandOf, id)
			continue
		}
		if _, err := im.tx.ExecContext(im.ctx, `UPDATE patch_history SET lead_id = ? WHERE id = ?`, lead, id); err != nil {
			return err
		}
	}
	return nil
}

func (im *importer) patchFiles() error {
	leadOf := map[int64]int64{}
	rs, err := im.tx.QueryContext(im.ctx, `SELECT id, pair_of_id FROM patch_ports WHERE pair_of_id IS NOT NULL`)
	if err != nil {
		return err
	}
	for rs.Next() {
		var id, of int64
		if err := rs.Scan(&id, &of); err != nil {
			rs.Close()
			return err
		}
		leadOf[id] = of
	}
	if err := rs.Close(); err != nil {
		return err
	}
	var offset int64
	for _, x := range []struct{ table, parent, column, into string }{
		{"patch_panel_port_file", "patch_panel_port", "patch_panel_port_id", "patch_port_id"},
		{"patch_panel_port_history_file", "patch_panel_port_history", "patch_panel_port_history_id", "history_id"},
	} {
		var last int64
		if err := im.each(x.table, "patch_files", func(r *row) error {
			id, owner := r.int("id"), r.int(x.column)
			last = max(last, id)
			if !im.known(x.parent, owner) {
				return r.skip("belongs to no known " + x.parent)
			}
			// Files belong to a connection, which is kept on its first strand.
			if x.into == "patch_port_id" {
				owner = cmp.Or(leadOf[owner], owner)
			} else {
				owner = cmp.Or(im.strandOf[owner], owner)
			}
			at := r.text("storage_location")
			if len(at) < 3 {
				return r.skip(gone)
			}
			below := "files/ppp/" + at[:1] + "/" + at[1:2] + "/" + at
			f, copied, err := im.copyFile(r, patchPlace, "", "app/"+below, below)
			if err != nil || !copied {
				return err
			}
			if want := r.int("size"); want != 0 && want != f.size {
				r.warn("file has another size than recorded; imported as found")
			}
			return im.put("patch_files", cols{"id": id + offset, x.into: owner, "name": first(r.text("name"), "file"), "media_type": first(r.text("type"), "application/octet-stream"), "size": f.size, "sha256": f.sum, "storage_key": f.key,
				"private": r.bool("is_private"), "uploaded_by": r.opt("uploaded_by"), "uploaded_at": r.created("uploaded_at", "created_at")})
		}); err != nil {
			return err
		}
		offset += last
	}
	return nil
}

// dayStart is the moment a day began at the exchange.
func (im *importer) dayStart(day string) string {
	t, err := time.ParseInLocation(time.DateOnly, day, im.zone)
	if err != nil {
		t = im.now
	}
	return stamp(t)
}

// freePatchPorts moves what an earlier connection left on ports that are not in
// use to the history. The older system kept files, notes, references and even
// the member there, and whoever got the port next would get all of it.
func (im *importer) freePatchPorts() error {
	t := im.rep.table("patch_panel_port")
	if t == nil {
		return nil
	}
	type port struct {
		connection
		id            int64
		member        *int64
		name, at      string
		second, on    *int64 // the other strand and its number
		ceased        string
		changed       string
		files, loa    bool
		link          *int64
		reason        string
		defaultCharge string
	}
	rs, err := im.tx.QueryContext(im.ctx, `SELECT p.id, p.number, p.state, coalesce(p.state_reason,''), p.member_id, coalesce(m.display_name,''), s.id, s.number, p.switch_port_id, coalesce(w.name || ' :: ' || sp.name,''), pa.name, pa.colo_reference, pa.port_prefix, f.name, k.name, coalesce(k.colo_reference,''), pa.cable, pa.connector,
		coalesce(p.description,''), coalesce(p.notes,''), coalesce(p.private_notes,''), p.internal_use, p.chargeable, p.owned_by, coalesce(p.colo_circuit_ref,''), coalesce(p.colo_billing_ref,''), coalesce(p.ticket_ref,''), p.assigned_on, p.connected_on, p.cease_requested_on, coalesce(p.ceased_on,''), coalesce(p.state_changed_on,''),
		p.loa_code IS NOT NULL, EXISTS (SELECT 1 FROM patch_files WHERE patch_port_id = p.id), pa.default_chargeable
		FROM patch_leftovers x JOIN patch_ports p ON p.id = x.patch_port_id JOIN patch_panels pa ON pa.id = p.panel_id JOIN racks k ON k.id = pa.rack_id JOIN facilities f ON f.id = k.facility_id
		LEFT JOIN patch_ports s ON s.pair_of_id = p.id LEFT JOIN members m ON m.id = p.member_id LEFT JOIN switch_ports sp ON sp.id = p.switch_port_id LEFT JOIN switches w ON w.id = sp.switch_id ORDER BY p.id`)
	if err != nil {
		return err
	}
	var all []port
	for rs.Next() {
		var p port
		if err := rs.Scan(&p.id, &p.Number, &p.State, &p.reason, &p.member, &p.name, &p.second, &p.on, &p.link, &p.at, &p.Panel, &p.PanelColo, &p.Name, &p.Facility, &p.Rack, &p.RackColo, &p.Cable, &p.Connector,
			&p.Description, &p.Notes, &p.PrivateNotes, &p.InternalUse, &p.Chargeable, &p.OwnedBy, &p.ColoCircuitRef, &p.ColoBillingRef, &p.TicketRef, &p.AssignedOn, &p.ConnectedOn, &p.CeaseRequestedOn, &p.ceased, &p.changed,
			&p.loa, &p.files, &p.defaultCharge); err != nil {
			rs.Close()
			return err
		}
		all = append(all, p)
	}
	if err := rs.Close(); err != nil {
		return err
	}
	for _, p := range all {
		key := fmt.Sprint(p.id)
		last := max(p.ceased, given(p.AssignedOn), given(p.ConnectedOn), given(p.CeaseRequestedOn))
		connected := last != "" || p.loa || p.files || p.ColoCircuitRef+p.ColoBillingRef+p.TicketRef != "" || p.link != nil && p.State != "prewired"
		if p.State == "other" {
			// Such a port may well be in use for something of its own.
			if p.member != nil {
				t.Warn.add("is marked as other and still names a member; that goes to the history when the port is given out", key)
			}
			continue
		}
		set := `state = ?2, state_reason = nullif(?3,''), private_notes = nullif(?4,''), member_id = NULL, internal_use = 0, notes = NULL`
		if p.State == "reserved" && !connected {
			// Reserved for somebody, not left by somebody.
			reason := cmp.Or(p.reason, p.name)
			switch {
			case p.member != nil:
				t.Warn.add("was reserved for a member; the reservation names the member as its reason now", key)
			case p.InternalUse:
				reason = cmp.Or(reason, "internal use")
				t.Warn.add("was reserved for internal use; the reservation names that as its reason now", key)
			default:
				t.Warn.add("was reserved with a note; the note is an internal one now", key)
			}
			if err := im.freePatchPort(set, p.id, p.State, reason, strings.Trim(p.PrivateNotes+"\n\n"+p.Notes, "\n")); err != nil {
				return err
			}
			continue
		}
		if p.State != "ceased" && !connected && p.member == nil && !p.InternalUse {
			t.Warn.add("was not in use and held only a note; the note is an internal one now", key)
			if err := im.freePatchPort(set, p.id, p.State, p.reason, strings.Trim(p.PrivateNotes+"\n\n"+p.Notes, "\n")); err != nil {
				return err
			}
			continue
		}
		state, reason := p.State, p.reason
		if state == "ceased" {
			state, reason = "available", ""
		} else if state == "reserved" {
			reason = cmp.Or(reason, p.name)
		}
		if p.State == "ceased" && !connected && p.member == nil && !p.InternalUse && p.Notes == "" {
			t.Warn.add("was marked as removed and is free now", key)
			if err := im.freePatchPort(set, p.id, state, reason, p.PrivateNotes); err != nil {
				return err
			}
			continue
		}
		t.Warn.add("was not in use but still held an earlier connection; moved to the port's history", key)
		if p.CeasedOn = last; p.ceased == "" {
			p.CeasedOn = max(last, p.changed)
		}
		archived := im.dayStart(p.CeasedOn)
		p.CeasedOn = cmp.Or(p.CeasedOn, im.now.In(im.zone).Format(time.DateOnly))
		strands := []struct{ port, number int64 }{{p.id, p.Number}}
		p.Name += fmt.Sprint(p.Number)
		if p.second != nil {
			strands = append(strands, struct{ port, number int64 }{*p.second, *p.on})
			p.Name += fmt.Sprint("/", *p.on)
		}
		var lead any
		for _, s := range strands {
			p.Reference, p.Number = fmt.Sprintf("PPP-%05d", s.port), s.number
			snapshot, err := json.Marshal(p.connection)
			if err != nil {
				return err
			}
			var id int64
			if err := im.tx.QueryRowContext(im.ctx, `INSERT INTO patch_history (patch_port_id, member_id, member_name, switch_port, archived_at, snapshot, lead_id, cause) VALUES (?,?,nullif(?,''),nullif(?,''),?,?,?,'ceased') RETURNING id`,
				s.port, p.member, p.name, p.at, archived, string(snapshot), lead).Scan(&id); err != nil {
				return err
			}
			if lead != nil {
				continue
			}
			lead = id
			if _, err := im.tx.ExecContext(im.ctx, `UPDATE patch_files SET history_id = ?, patch_port_id = NULL WHERE patch_port_id = ?`, id, p.id); err != nil {
				return err
			}
		}
		var link any
		if state == "prewired" && p.link != nil {
			link = *p.link
		}
		if err := im.freePatchPort(set+`, switch_port_id = ?5, chargeable = ?6, description = NULL, owned_by = NULL, colo_circuit_ref = NULL, colo_billing_ref = NULL, ticket_ref = NULL, loa_code = NULL, loa_issued_on = NULL,
			assigned_on = NULL, connected_on = NULL, cease_requested_on = NULL, ceased_on = NULL`, p.id, state, reason, "", link, p.defaultCharge); err != nil {
			return err
		}
	}
	return nil
}

// freePatchPort leaves the second strand of a pair alone: its state follows by
// a trigger, and remarks of its own show up once the pair is separated.
func (im *importer) freePatchPort(set string, args ...any) error {
	_, err := im.tx.ExecContext(im.ctx, `UPDATE patch_ports SET `+set+` WHERE id = ?1`, args...)
	return err
}

type folderFact struct{ id, member, parent int64 }

// documents fills the library. General documents keep their numbers, because
// people link to them; those of members move behind them.
func (im *importer) documents() error {
	folders := map[string]map[int64]folderFact{"docstore_directories": {}, "docstore_customer_directories": {}}
	var folderOffset, fileOffset, version int64
	for _, x := range []struct{ folders, files, folder, disk string }{
		{"docstore_directories", "docstore_files", "docstore_directory_id", "docstore/"},
		{"docstore_customer_directories", "docstore_customer_files", "docstore_customer_directory_id", "docstore_customers/"},
	} {
		known := folders[x.folders]
		ofMember := x.folders == "docstore_customer_directories"
		if err := im.preview(x.folders, func(r *row) {
			known[r.int("id")] = folderFact{r.int("id") + folderOffset, r.int("cust_id"), r.int("parent_dir_id")}
		}); err != nil {
			return err
		}
		if err := im.each(x.folders, "document_folders", func(r *row) error {
			f := known[r.int("id")]
			f.member, f.parent = r.int("cust_id"), r.int("parent_dir_id")
			var member, parent any
			if ofMember {
				if !im.known("cust", f.member) {
					delete(known, r.int("id"))
					return r.skip("belongs to no member")
				}
				member = f.member
			}
			if f.parent != 0 {
				if up, found := known[f.parent]; found && up.member == f.member && !inside(known, f.parent, r.int("id")) {
					parent = up.id
				} else {
					f.parent = 0
					known[r.int("id")] = f
					r.warn("folder above it is missing or not usable; moved to the top")
				}
			}
			return im.put("document_folders", cols{"id": f.id, "member_id": member, "parent_id": parent, "name": im.unique(r, fmt.Sprint("folder", member, parent), first(r.text("name"), "Folder "+r.key)), "description": r.text("description")})
		}); err != nil {
			return err
		}
		var last int64
		if err := im.each(x.files, "documents", func(r *row) error {
			id, author := r.int("id"), r.int("created_by")
			last = max(last, id)
			owner := r.int("cust_id")
			var member, folder, by any
			if ofMember {
				if !im.known("cust", owner) {
					return r.skip("belongs to no member")
				}
				member = owner
			}
			if n := r.int(x.folder); n != 0 {
				if f, found := known[n]; found && f.member == owner {
					folder = f.id
				} else {
					r.warn("folder is missing or belongs to another member; moved to the top")
				}
			}
			if im.known("user", author) {
				by = author
			}
			role := r.code("min_privs", map[int64]string{0: "public", 1: "viewer", 2: "manager", 3: "operator"}, "operator", "operator")
			if ofMember && role == "public" {
				role = "viewer"
				r.warn("was readable by everyone; documents of a member need a sign-in now")
			}
			if disk := r.text("disk"); disk != "" && disk+"/" != x.disk {
				im.missing++
				return r.skip("is kept in a storage of its own, which the importer cannot read")
			}
			f, copied, err := im.copyFile(r, documentPlace, r.text("sha256"), x.disk+r.text("path"))
			if err != nil || !copied {
				return err
			}
			at := r.created("file_last_updated", "updated_at", "created_at")
			if err := im.put("documents", cols{"id": id + fileOffset, "member_id": member, "folder_id": folder, "name": im.uniqueFile(r, fmt.Sprint("document", member, folder), first(r.text("name"), "Document "+r.key)),
				"description": r.text("description"), "min_role": role, "updated_at": at}); err != nil {
				return err
			}
			version++
			return im.put("document_versions", cols{"id": version, "document_id": id + fileOffset, "number": 1, "size": f.size, "sha256": f.sum, "storage_key": f.key, "uploaded_by": by, "uploaded_at": at})
		}); err != nil {
			return err
		}
		for id := range known {
			folderOffset = max(folderOffset, id)
		}
		fileOffset = last
	}
	return im.each("docstore_logs", "document_downloads", func(r *row) error {
		document, user := r.int("docstore_file_id"), r.int("downloaded_by")
		if !im.known("docstore_files", document) || !im.known("user", user) {
			return r.skip("names a missing document or user")
		}
		return im.put("document_downloads", cols{"id": r.int("id"), "document_id": document, "version": 1, "user_id": user, "at": r.created("created_at")})
	})
}

// inside reports whether a folder lies below another one, or in a loop.
func inside(all map[int64]folderFact, id, of int64) bool {
	var seen []int64
	for id != 0 {
		if id == of || slices.Contains(seen, id) {
			return true
		}
		seen = append(seen, id)
		id = all[id].parent
	}
	return false
}
