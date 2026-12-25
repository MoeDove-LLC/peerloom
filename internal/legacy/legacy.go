// Package legacy moves an existing MySQL or MariaDB installation into an empty
// Peerloom database. It reads one consistent snapshot, writes one transaction,
// and either everything arrives or nothing does.
package legacy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // servers without zone files must read local times correctly too

	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/traffic"
)

type Options struct {
	DSN   string // user:password@tcp(host:3306)/database
	CA    string // PEM file for a TLS connection to the source
	Files string // root of the older installation, for documents and settings
	Zone  string // zone it wrote its times in; empty reads it from Files
	Dry   bool

	DB   *sql.DB // empty, with every migration applied
	Box  *crypt.Box
	Into string // where Peerloom keeps uploaded files
	Now  time.Time

	Traffic *traffic.Store // measurements; without it no traffic is imported
}

type importer struct {
	ctx   context.Context
	tx    *sql.Tx
	src   source
	box   *crypt.Box
	now   time.Time
	zone  *time.Location
	old   *oldFiles
	store *store
	env   map[string]string
	rep   *Report
	flows *traffic.FlowImport

	zoneName string // empty when nobody said which zone it is

	undated []string // tables whose dates of creation have no place here

	ids      map[string]map[int64]bool // imported ids by source table
	names    map[string]bool           // for unique
	stmts    map[string]*sql.Stmt
	stand    map[string]int64 // stand-in records for missing parents
	blockers []string
	facts
}

// Run copies everything. The report is returned with the error whenever the
// source could be read, because it explains the failure.
func Run(ctx context.Context, o Options) (*Report, error) {
	src, err := openMySQL(ctx, o.DSN, o.CA)
	if err != nil {
		return nil, err
	}
	defer src.close()
	rep := &Report{Source: fmt.Sprintf("database %q on server version %s", src.name, src.version)}
	if len(src.loose) > 0 {
		rep.Notes = append(rep.Notes, "These tables use a storage engine without snapshots. Make sure nothing wrote to them during the import: "+strings.Join(src.loose, ", ")+".")
	}
	err = run(ctx, o, src, rep)
	return rep, err
}

func run(ctx context.Context, o Options, src source, rep *Report) (err error) {
	defer func() { rep.Failed = err != nil }()
	im := &importer{ctx: ctx, src: src, box: o.Box, now: o.Now, rep: rep, ids: map[string]map[int64]bool{}, names: map[string]bool{}, stmts: map[string]*sql.Stmt{}, stand: map[string]int64{}, facts: newFacts()}
	rep.DryRun = o.Dry
	if im.now.IsZero() {
		im.now = time.Now()
	}
	if err := checkSource(src.tables()); err != nil {
		return err
	}
	if o.Files != "" {
		if im.old, err = openOldFiles(o.Files); err != nil {
			return err
		}
		defer im.old.close()
		if im.env, err = im.old.settings(); err != nil {
			return err
		}
	}
	if im.env == nil {
		im.todo("The settings of the older system were not read. They are in the file .env of the directory that --files names. Without it, the names and contacts of the exchange, its keys for other services and what a skin (VIEW_SKIN) had changed stayed behind. Import again with a complete copy, or enter by hand what you need.")
	}
	if err := im.pickZone(o.Zone); err != nil {
		return err
	}
	im.store = &store{dir: o.Into, dry: o.Dry}
	done := false
	defer func() {
		if !done {
			im.store.undo()
		}
	}()

	if im.tx, err = o.DB.BeginTx(ctx, nil); err != nil {
		return err
	}
	defer im.tx.Rollback()
	// Rows may name rows that come later; everything is checked at the end.
	if _, err := im.tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		return err
	}
	if err := im.mustBeEmpty(); err != nil {
		return err
	}
	if o.Traffic != nil {
		if im.flows, err = o.Traffic.ImportDays(ctx); err != nil {
			return err
		}
		defer im.flows.Rollback()
	}
	for _, step := range steps {
		if err := step(im); err != nil {
			return err
		}
	}
	if len(im.blockers) > 0 {
		return fmt.Errorf("nothing was imported, because these records need a decision in the older system first:\n  - %s", strings.Join(im.blockers, "\n  - "))
	}
	if err := im.leftovers(); err != nil {
		return err
	}
	if err := im.finish(); err != nil {
		return err
	}
	if err := im.references(); err != nil {
		return err
	}
	if o.Dry {
		return nil // the deferred rollback discards it all
	}
	// Two files cannot be stored in one moment. Measurements without records
	// do no harm, and the next attempt writes the same again.
	if im.flows != nil {
		if err := im.flows.Commit(); err != nil {
			return fmt.Errorf("store the traffic between members: %w", err)
		}
	}
	if err := im.tx.Commit(); err != nil {
		return fmt.Errorf("store the import: %w", err)
	}
	done = true
	return nil
}

// steps run in this order because later ones look up what earlier ones saved.
var steps = []func(*importer) error{
	(*importer).irrSources, (*importer).members, (*importer).tags, (*importer).users, (*importer).someoneIsInCharge, (*importer).signIn, (*importer).contacts, (*importer).memberNotes,
	(*importer).places, (*importer).switches, (*importer).vlans, (*importer).addresses,
	(*importer).ports, (*importer).links, (*importer).attachments, (*importer).macs, (*importer).core, (*importer).consoles, (*importer).equipment,
	(*importer).patchPanels, (*importer).patchHistory, (*importer).patchFiles, (*importer).freePatchPorts,
	(*importer).carriedSettings, (*importer).irrData, (*importer).routers, (*importer).rules, (*importer).documents, (*importer).logos, (*importer).checkFiles, (*importer).auditTrail, (*importer).routingSettings,
	(*importer).partnerNotes, (*importer).bgpSessions, (*importer).peeringSettings, (*importer).trafficSettings, (*importer).latencySettings,
	(*importer).atlasProbes, (*importer).atlasRuns, (*importer).atlasKey, (*importer).flowDays,
	(*importer).visitorSettings, (*importer).functions, (*importer).contentSettings, (*importer).twoStepRule, (*importer).keepHistory,
	(*importer).appPasswords, (*importer).mailingLists,
	(*importer).asNames, (*importer).registrySettings,
	(*importer).ownTemplates, (*importer).notices,
	(*importer).weatherMaps,
	(*importer).keepNumbers, // counts what all others have stored
}

// needed lists the columns without which this is not a database we can read.
var needed = map[string][]string{
	"cust": {"id", "name", "shortname", "type", "status", "autsys", "datejoin", "dateleave"}, "user": {"id", "username", "password", "email"},
	"customer_to_users": {"id", "customer_id", "user_id", "privs"}, "infrastructure": {"id", "name", "shortname"}, "location": {"id", "name"}, "cabinet": {"id", "locationid"},
	"vendor": {"id", "name"}, "switch": {"id", "name", "infrastructure"}, "switchport": {"id", "switchid", "type"}, "vlan": {"id", "number", "infrastructureid"},
	"networkinfo": {"id", "vlanid", "protocol", "network", "masklen"}, "ipv4address": {"id", "vlanid", "address"}, "ipv6address": {"id", "vlanid", "address"},
	"virtualinterface": {"id", "custid"}, "physicalinterface": {"id", "switchportid", "virtualinterfaceid", "status"},
	"vlaninterface": {"id", "virtualinterfaceid", "vlanid", "ipv4addressid", "ipv6addressid", "rsclient"}, "routers": {"id", "handle", "vlan_id", "protocol", "type", "template"},
}

func checkSource(have map[string][]column) error {
	var missing []string
	for _, t := range slices.Sorted(maps.Keys(needed)) {
		cols, ok := have[t]
		if !ok {
			missing = append(missing, "table "+t)
			continue
		}
		for _, c := range needed[t] {
			if !slices.ContainsFunc(cols, func(x column) bool { return strings.EqualFold(x.name, c) }) {
				missing = append(missing, "column "+t+"."+c)
			}
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("this database cannot be imported; it lacks %s. Upgrade the older system to its latest release first, or check the database name", strings.Join(missing, ", "))
	}
	return nil
}

// seeded tables may hold defaults created with the schema. They are replaced.
var seeded = []string{"vendors", "contact_groups", "irr_sources", "tags"}

func (im *importer) mustBeEmpty() error {
	rs, err := im.tx.QueryContext(im.ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return err
	}
	var all []string
	for rs.Next() {
		var n string
		if err := rs.Scan(&n); err != nil {
			rs.Close()
			return err
		}
		all = append(all, n)
	}
	if err := rs.Close(); err != nil {
		return err
	}
	for _, t := range seeded {
		if _, err := im.tx.ExecContext(im.ctx, `DELETE FROM `+t); err != nil {
			return err
		}
	}
	for _, t := range all {
		if !slices.Contains(writes, t) {
			continue
		}
		var used bool
		if err := im.tx.QueryRowContext(im.ctx, `SELECT EXISTS (SELECT 1 FROM `+t+`)`).Scan(&used); err != nil {
			return err
		}
		if used {
			return fmt.Errorf("the Peerloom database already holds data (table %s). Import into a new data directory", t)
		}
	}
	return nil
}

// writes lists every table the importer fills.
var writes = []string{"templates", "members", "users", "memberships", "totp", "api_keys", "login_events", "audit_log", "contacts", "contact_group_members", "member_notes", "member_tags",
	"menu_links", "infrastructures", "facilities", "racks", "switches", "switch_ports", "vlans", "subnets", "ip_addresses", "ports", "port_links", "port_vlans", "port_macs", "learned_macs", "oui",
	"sflow_targets", "core_bundles", "core_links", "console_servers", "console_connections", "equipment", "patch_panels", "patch_ports", "patch_history", "patch_files", "document_folders", "documents", "document_versions", "document_downloads", "member_note_reads", "member_watches", "note_watches",
	"irr_prefixes", "irr_asns", "irr_runs", "routers", "rs_rules", "peering_partners", "peering_history", "bgp_sessions",
	"app_passwords", "app_password_uses", "mailing_lists", "mailing_list_answers", "as_names", "member_logos",
	"atlas_probes", "atlas_runs", "atlas_measurements"}

func (im *importer) pickZone(name string) error {
	from := "given on the command line"
	if name == "" {
		name, from = im.given("APP_TIMEZONE"), "taken from the older system's settings"
	}
	if name == "" {
		name, from = "UTC", "assumed; pass --timezone if the older system used another one"
		if im.env != nil {
			from = "assumed, because its settings name no zone; pass --timezone if that is wrong"
		}
	}
	z, err := time.LoadLocation(name)
	if err != nil {
		return fmt.Errorf("time zone %q is not known: %w", name, err)
	}
	if strings.EqualFold(name, "local") {
		return errors.New("name the time zone, such as Europe/Dublin; \"Local\" means another one on every computer")
	}
	im.zone = z
	if strings.HasPrefix(from, "assumed") {
		im.todo("Choose the exchange's time zone under Settings, Exchange. It decides which day it is when members join or leave and on cross-connects and letters. Until then that is the day in UTC.")
	} else {
		im.zoneName = name
	}
	im.rep.Notes = append(im.rep.Notes, "Local times were read as "+name+" ("+from+").")
	return nil
}

// each runs fn for every row and accounts for it: a row is either written or
// skipped with a reason. A source without the table has nothing to import.
func (im *importer) each(table, into string, fn func(*row) error) error {
	cols, ok := im.src.tables()[table]
	if !ok {
		return nil
	}
	t := &Table{Name: table, Into: into}
	im.rep.Tables = append(im.rep.Tables, t)
	if im.ids[table] == nil {
		im.ids[table] = map[int64]bool{}
	}
	cur := newCursor(cols)
	err := im.src.each(im.ctx, table, func(v []sql.NullString) error {
		if err := im.ctx.Err(); err != nil {
			return err
		}
		t.Read++
		r := &row{cursor: cur, im: im, t: t, v: v}
		id := r.int("id")
		if id != 0 {
			r.key = strconv.FormatInt(id, 10)
		}
		if err := fn(r); err != nil {
			return fmt.Errorf("%s %s: %w", table, r.key, err)
		}
		for i, used := range cur.used {
			if !used && !empty(v[i]) {
				cur.held[i]++
			}
		}
		if r.skipped != "" {
			t.Skipped.add(r.skipped, r.key)
			return nil
		}
		t.Written++
		im.ids[table][id] = true
		return nil
	})
	if err != nil {
		return err
	}
	if t.Written > 0 {
		for i, c := range cols {
			switch {
			case cur.used[i] || cur.held[i] == 0:
			case slices.Contains(bookkeeping, strings.ToLower(c.name)):
				if strings.HasPrefix(strings.ToLower(c.name), "created") {
					im.undated = append(im.undated, table)
				}
			default:
				t.Unused = append(t.Unused, &Note{Text: c.name, Count: cur.held[i]})
			}
		}
	}
	return nil
}

// bookkeeping columns say when and by whom a row was made and last changed. The
// report has one line for all of them.
var bookkeeping = []string{"created_at", "updated_at", "created", "updated", "lastupdated", "lastupdatedby", "live"}

// known reports whether a row with this id was imported.
func (im *importer) known(table string, id int64) bool { return id != 0 && im.ids[table][id] }

type cols map[string]any

func (im *importer) put(table string, v cols) error {
	_, err := im.insert(table, v)
	return err
}

func (im *importer) insert(table string, v cols) (int64, error) {
	names := slices.Sorted(maps.Keys(v))
	key := table + "(" + strings.Join(names, ",") + ")"
	st := im.stmts[key]
	if st == nil {
		var err error
		if st, err = im.tx.PrepareContext(im.ctx, `INSERT INTO `+key+` VALUES (?`+strings.Repeat(",?", len(names)-1)+`)`); err != nil {
			return 0, err
		}
		im.stmts[key] = st
	}
	args := make([]any, len(names))
	for i, n := range names {
		args[i] = v[n]
	}
	res, err := st.ExecContext(im.ctx, args...)
	if err != nil {
		return 0, fmt.Errorf("store in %s: %w", table, err)
	}
	return res.LastInsertId()
}

// unique makes a name distinct where the older schema allowed duplicates.
func (im *importer) unique(r *row, scope, name string) string {
	out := im.free(scope, name, "", r.key)
	if out != name {
		r.warn("name already in use; the number was added to it")
	}
	return out
}

// uniqueFile keeps the ending, which decides how a file opens.
func (im *importer) uniqueFile(r *row, scope, name string) string {
	ending := path.Ext(name)
	out := im.free(scope, strings.TrimSuffix(name, ending), ending, r.key)
	if out != name {
		r.warn("name already in use; the number was added to it")
	}
	return out
}

func (im *importer) free(scope, name, ending, key string) string {
	for n := 0; ; n++ {
		try := name + ending
		if n == 1 {
			try = name + " (" + key + ")" + ending
		} else if n > 1 {
			try = fmt.Sprintf("%s (%s-%d)%s", name, key, n, ending)
		}
		k := scope + "\x00" + strings.ToLower(try)
		if !im.names[k] {
			im.names[k] = true
			return try
		}
	}
}

// first returns the first non-empty text.
func first(options ...string) string {
	for _, s := range options {
		if s != "" {
			return s
		}
	}
	return ""
}

const unrecorded = "Not recorded"

// standIn returns a stand-in parent for records that must have one but whose
// parent was never filled in. Leaving such a record out would lose the ports
// and sessions below it.
func (im *importer) standIn(table string) (int64, error) {
	if id := im.stand[table]; id != 0 {
		return id, nil
	}
	v := cols{}
	switch table {
	case "facilities":
		v["name"], v["short_name"], v["tag"] = unrecorded, im.free(table, unrecorded, "", "2"), "unknown"
	case "infrastructures":
		v["name"], v["short_name"] = im.free(table, unrecorded, "", "2"), im.free("infrastructures.short", unrecorded, "", "2")
	case "vendors":
		v["name"] = im.free(table, unrecorded, "", "2")
	case "racks":
		f, err := im.standIn("facilities")
		if err != nil {
			return 0, err
		}
		v["facility_id"], v["name"] = f, unrecorded
	}
	id, err := im.insert(table, v)
	if err != nil {
		return 0, err
	}
	im.stand[table] = id
	im.rep.Notes = append(im.rep.Notes, fmt.Sprintf("Added a record %q (number %d) to %s for records that named none.", unrecorded, id, table))
	return id, nil
}

// parent resolves a reference that Peerloom requires.
func (im *importer) parent(r *row, column, from, table string) (int64, error) {
	if id := r.int(column); im.known(from, id) {
		return id, nil
	}
	r.warn("names no valid " + from + "; moved to \"" + unrecorded + "\"")
	return im.standIn(table)
}

// link resolves an optional reference.
func (im *importer) link(r *row, column, from string) any {
	id := r.int(column)
	if id == 0 {
		return nil
	}
	if !im.known(from, id) {
		r.warn(column + " names a missing " + from + "; left empty")
		return nil
	}
	return id
}

func (im *importer) block(format string, a ...any) {
	im.blockers = append(im.blockers, fmt.Sprintf(format, a...))
}

func (im *importer) todo(format string, a ...any) {
	im.rep.Actions = append(im.rep.Actions, fmt.Sprintf(format, a...))
}

// left explains the source tables that are not imported.
var left = map[string]string{
	"sessions": "everyone signs in again", "user_remember_tokens": "everyone signs in again", "password_resets": "expired links", "unknown_user_login_attempts": "short-lived counters",
	"migrations": "belongs to the older software", "failed_jobs": "belongs to the older software", "telescope_entries": "debugging data that may hold secrets", "telescope_entries_tags": "debugging data", "telescope_monitoring": "debugging data",
	"task_last_run": "belongs to the older software", "user_pref": "replaced by user.prefs years ago", "netinfo": "unused by the older system too", "peering_matrix": "unused by the older system too",
	"traffic_95th": "unused by the older system too", "traffic_95th_monthly": "unused by the older system too", "ixp": "unused by the older system too", "customer_to_ixp": "unused by the older system too", "rs_prefixes": "unused by the older system too",
	"bgpsessiondata": "raw samples; bgp_sessions sums them up",
	"traffic_daily":  coversMore, "traffic_daily_phys_ints": coversMore,
}

// leftovers reports every table nothing asked for, so no data disappears
// without a word.
func (im *importer) leftovers() error {
	var names []string
	for name := range im.src.tables() {
		if im.rep.table(name) == nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		t := &Table{Name: name}
		var err error
		if t.Read, err = im.src.count(im.ctx, name); err != nil {
			return err
		}
		if t.Read == 0 {
			continue
		}
		reason, ok := left[name]
		if !ok {
			reason = "Peerloom has no place for this data"
			im.todo("Table %s holds %d rows that were not imported. Keep a copy of the older database if you need them.", name, t.Read)
		}
		t.Skipped = notes{{Text: reason, Count: t.Read}}
		im.rep.Tables = append(im.rep.Tables, t)
	}
	return nil
}

// finish leaves a trace of the import itself in the audit log.
func (im *importer) finish() error {
	rows := 0
	for _, t := range im.rep.Tables {
		rows += t.Written
	}
	if len(im.undated) > 0 {
		im.rep.Notes = append(im.rep.Notes, "When a row was created and last changed has no place here for "+strings.Join(im.undated, ", ")+". The older audit log came over and says it for as far as it reaches.")
	}
	if err := db.KeepNumbers(im.ctx, im.tx); err != nil {
		return fmt.Errorf("set aside the numbers the history holds: %w", err)
	}
	return im.put("audit_log", cols{"at": stamp(im.now), "action": "import", "entity": "database", "summary": fmt.Sprintf("Imported %d rows from %s", rows, im.rep.Source)})
}

// references checks every foreign key and names the first offenders, which a
// failed commit would not.
func (im *importer) references() error {
	rs, err := im.tx.QueryContext(im.ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rs.Close()
	var bad []string
	for rs.Next() && len(bad) < 10 {
		var table, parent string
		var id, fk sql.NullInt64
		if err := rs.Scan(&table, &id, &parent, &fk); err != nil {
			return err
		}
		bad = append(bad, fmt.Sprintf("%s %d names a missing record in %s", table, id.Int64, parent))
	}
	if err := rs.Err(); err != nil {
		return err
	}
	if len(bad) > 0 {
		return errors.New("the imported data does not fit together: " + strings.Join(bad, "; "))
	}
	return nil
}
