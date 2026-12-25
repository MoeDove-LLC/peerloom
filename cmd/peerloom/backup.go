package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"modernc.org/sqlite"

	"peerloom/internal/api"
	"peerloom/internal/cli"
	"peerloom/internal/config"
	"peerloom/internal/crypt"
	"peerloom/internal/mail"
	"peerloom/internal/settings"
	"peerloom/internal/snmp"
)

// A backup is a directory laid out like the data directory, so putting it back
// means copying it. It is made under a name that says "unfinished" and gets
// its own only when everything in it has been checked.
const (
	mainFile, trafficFile, keyFile = "peerloom.db", "traffic.db", "secret.key"
	// noteFile is written last and says what the others cannot.
	noteFile = "backup.json"
)

type backupNote struct {
	MadeAt  time.Time `json:"madeAt"`
	MadeBy  string    `json:"madeBy"`
	Traffic bool      `json:"traffic"`
	Key     bool      `json:"key"`
	// Sums are the checksums of the databases. SQLite can tell a broken file
	// from a whole one, but not a changed name from the right one.
	Sums map[string]string `json:"sha256"`
	// Faults are the files that the server had lost or that were changed there
	// before the backup, by their path below files/.
	Faults map[string]string `json:"faults,omitempty"`
}

func backupCommand() *cli.Command {
	var check, withKey, noTraffic bool
	c := &cli.Command{
		Use: "backup DIR", Short: "Copy everything Peerloom has stored into a new directory", Args: cli.ExactArgs(1),
		Long: `Copy everything Peerloom has stored into a new directory, and check the copy.

The server may keep running and writing. DIR gets both databases, each as it
was at one moment, and the uploaded files that the copied records name. It must
not exist yet, while the directory above it must. The copy carries the name
DIR.unfinished-... until it has been checked, and is removed if anything fails.

An uploaded file that the server itself has lost does not prevent the backup.
It is named, and the command ends with status 1, so that a script which deletes
older backups after a good one keeps them: they may still hold the file.

The key that opens stored passwords is not copied. Whoever holds the databases
and the key can read every SNMP community, MD5 key and two-step sign-in secret,
so keep the key in another place. --with-key puts it into the backup anyway.

--check looks at an existing backup and changes nothing.`,
		Example: `  sudo peerloom-run backup /var/backups/peerloom/2026-01-31
  sudo peerloom-run backup --check /var/backups/peerloom/2026-01-31`,
		RunE: func(cmd *cli.Command, args []string) error {
			// Ctrl-C, a stopping service manager and a lost connection to this
			// shell remove the unfinished copy. nohup still does what it says.
			ends := []os.Signal{os.Interrupt, syscall.SIGTERM}
			if !signal.Ignored(syscall.SIGHUP) {
				ends = append(ends, syscall.SIGHUP)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), ends...)
			defer stop()
			dir, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			cfg, err := config.Look()
			if err != nil {
				return err
			}
			b := &backup{cfg: cfg, out: cmd.OutOrStdout()}
			if check {
				switch err := b.check(ctx, dir); {
				case errors.Is(err, fs.ErrPermission):
					return fmt.Errorf("this account may not read all of %s: %w", dir, err)
				case err != nil:
					return fmt.Errorf("%s is not a good backup: %w", dir, err)
				case b.badKey:
					return errors.New("the key does not fit this backup")
				}
				fmt.Fprintf(b.out, "%s is complete.\n", dir)
				return nil
			}
			if err := b.make(ctx, dir, withKey, !noTraffic); err != nil {
				return fmt.Errorf("no backup was made: %w", err)
			}
			if err := b.loss(); err != nil {
				fmt.Fprintf(b.out, "Backup made: %s\n", dir)
				return err
			}
			fmt.Fprintf(b.out, "Backup complete: %s\n", dir)
			return nil
		},
	}
	c.Flags().BoolVar(&check, "check", false, "check the existing backup DIR instead of making one")
	c.Flags().BoolVar(&withKey, "with-key", false, "also copy the key. Anybody who gets hold of such a backup can read all stored passwords, which is why it is left out otherwise")
	c.Flags().BoolVar(&noTraffic, "without-traffic", false, "leave out the traffic history, usually the largest part")
	c.MarkFlagsMutuallyExclusive("check", "with-key")
	c.MarkFlagsMutuallyExclusive("check", "without-traffic")
	return c
}

type backup struct {
	cfg    config.Config
	out    io.Writer
	badKey bool // the key does not open what is stored
	faults int  // uploaded files that the server had lost before
}

// loss says what the server itself has lost. The backup is as good as the
// server and is kept, but must not pass for one that replaces older ones.
func (b *backup) loss() error {
	switch {
	case b.faults > 0:
		return fmt.Errorf("the server has lost or changed uploaded files (%d, named above), so this backup lacks them too. Keep the older backups, which may still hold them", b.faults)
	case b.badKey:
		return errors.New("the key of the server does not open everything that is stored. Keep the older backups, and look for the former key")
	}
	return nil
}

func (b *backup) say(name, format string, a ...any) {
	fmt.Fprintf(b.out, "  %-12s %s\n", name, fmt.Sprintf(format, a...))
}

func (b *backup) make(ctx context.Context, dir string, withKey, traffic bool) (err error) {
	if err := hasDatabase(b.cfg); err != nil {
		return err
	}
	if withKey && b.cfg.Secret == nil {
		return fmt.Errorf("there is no key at %s, and PEERLOOM_SECRET is not set", b.cfg.KeyPath())
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("%s exists already, and a backup never replaces anything; choose a new name", dir)
	}
	// The directory above is not created: a disk that is not mounted would
	// otherwise go unnoticed.
	work, err := os.MkdirTemp(filepath.Dir(dir), filepath.Base(dir)+".unfinished-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(work))
		}
	}()
	note := backupNote{MadeBy: "Peerloom " + version(), Key: withKey}
	// The history goes first. If it were newer than the records, a restored
	// server could give the number of a port it knows nothing about to another.
	if _, err := os.Stat(b.cfg.TrafficPath()); err == nil && traffic {
		if err := copyDatabase(ctx, b.cfg.TrafficPath(), filepath.Join(work, trafficFile)); err != nil {
			if sqliteDamage(err) {
				err = fmt.Errorf("%w. The traffic history is damaged. To put it aside and begin a new one, run: touch %s.damage-found, and restart the server. Until then, --without-traffic saves everything else", err, b.cfg.TrafficPath())
			}
			return err
		}
		note.Traffic = true
	}
	for try := 1; ; try++ {
		note.MadeAt = time.Now().UTC().Truncate(time.Second)
		if err := copyDatabase(ctx, b.cfg.DBPath(), filepath.Join(work, mainFile)); err != nil {
			if sqliteDamage(err) {
				err = fmt.Errorf("%w. The records are damaged. Delete no older backup, and restore the newest one that passes --check", err)
			}
			return err
		}
		if note.Faults, err = b.copyFiles(ctx, work); err == nil {
			break
		}
		if !errors.Is(err, errDeleted) || try == 3 {
			return err
		}
		if err := errors.Join(os.Remove(filepath.Join(work, mainFile)), os.RemoveAll(filepath.Join(work, "files"))); err != nil {
			return err
		}
	}
	if withKey {
		if err := writeNew(filepath.Join(work, keyFile), strings.NewReader(hex.EncodeToString(b.cfg.Secret)+"\n")); err != nil {
			return err
		}
	}
	note.Sums = map[string]string{}
	for _, name := range []string{mainFile, trafficFile} {
		if name == trafficFile && !note.Traffic {
			continue
		}
		if _, note.Sums[name], err = digest(filepath.Join(work, name)); err != nil {
			return err
		}
	}
	text, err := json.MarshalIndent(note, "", "  ")
	if err != nil {
		return err
	}
	if err := writeNew(filepath.Join(work, noteFile), strings.NewReader(string(text)+"\n")); err != nil {
		return err
	}
	if err := b.check(ctx, work); err != nil {
		return fmt.Errorf("the copy is not good: %w", err)
	}
	// From here on the name must survive a loss of power as well.
	if err := syncDirs(work); err != nil {
		return err
	}
	if err := os.Rename(work, dir); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(dir)); err != nil {
		return errors.Join(err, os.RemoveAll(dir))
	}
	return nil
}

// openCopy opens a database without ever changing it. Fixed says that nobody
// else does either, so that SQLite leaves no files of its own beside it.
func openCopy(name string, fixed bool) (*sql.DB, error) {
	v := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(10000)"}}
	if fixed {
		v.Set("immutable", "1")
	}
	return sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: name}).EscapedPath(), RawQuery: v.Encode()}).String())
}

// copyDatabase writes the database as it is at one moment. VACUUM INTO reads it
// in a single transaction, which writers do not wait for, and leaves one file
// that needs no write-ahead log.
func copyDatabase(ctx context.Context, from, to string) error {
	d, err := openCopy(from, false)
	if err != nil {
		return err
	}
	defer d.Close()
	// SQLite fills an empty file, which keeps these rights.
	if err := writeNew(to, strings.NewReader("")); err != nil {
		return err
	}
	if _, err := d.ExecContext(ctx, `VACUUM INTO ?`, to); err != nil {
		return fmt.Errorf("copy %s: %w", from, cmp.Or(ctx.Err(), err))
	}
	return syncDir(to)
}

func sqliteDamage(err error) bool {
	const corrupt, notADatabase = 11, 26
	var e *sqlite.Error
	return errors.As(err, &e) && (e.Code()&0xff == corrupt || e.Code()&0xff == notADatabase)
}

// storedFiles lists every upload the records name: its path below files/, its
// checksum and what people know it as, by the table that names it. A test looks
// for tables that are missing here.
var storedFiles = []struct{ table, query string }{
	{"patch_files", `SELECT 'patch/' || substr(storage_key, 1, 2) || '/' || storage_key, sha256, 'the cross-connect file "' || name || '"' FROM patch_files WHERE storage_key IS NOT NULL`},
	{"document_versions", `SELECT 'documents/' || v.storage_key, v.sha256, 'version ' || v.number || ' of the document "' || d.name || '"' || coalesce(' of ' || m.display_name, '')
	FROM document_versions v JOIN documents d ON d.id = v.document_id LEFT JOIN members m ON m.id = d.member_id`},
	{"member_logos", `SELECT 'logos/' || l.storage_key, min(l.sha256), 'the logo of ' || group_concat(m.display_name, ', ') FROM member_logos l JOIN members m ON m.id = l.member_id GROUP BY l.storage_key`},
	{"page_files", `SELECT 'pages/' || f.storage_key, f.sha256, 'the picture "' || f.name || '" of the page "' || p.slug || '"' FROM page_files f JOIN pages p ON p.id = f.page_id`},
}

type storedFile struct{ name, sum, label string }

// filesOf also reads the records of an earlier version, which lack the tables
// that came later: a backup from before an update has to pass afterwards.
func filesOf(ctx context.Context, d *sql.DB) (out []storedFile, err error) {
	for _, s := range storedFiles {
		var there bool
		if err := d.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?)`, s.table).Scan(&there); err != nil {
			return nil, err
		}
		if !there {
			continue
		}
		rs, err := d.QueryContext(ctx, s.query+` ORDER BY 1`)
		if err != nil {
			return nil, err
		}
		for rs.Next() {
			var f storedFile
			if err := rs.Scan(&f.name, &f.sum, &f.label); err != nil {
				rs.Close()
				return nil, err
			}
			out = append(out, f)
		}
		if err := errors.Join(rs.Err(), rs.Close()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

const (
	lost    = "missing"
	altered = "changed" // not what was uploaded
)

var errDeleted = errors.New("files were deleted while they were being copied; try again")

// copyFiles copies what the copied records name. A file the server has lost is
// noted and does not prevent the backup, or there would be none from then on.
func (b *backup) copyFiles(ctx context.Context, work string) (map[string]string, error) {
	copied, err := openCopy(filepath.Join(work, mainFile), true)
	if err != nil {
		return nil, err
	}
	defer copied.Close()
	files, err := filesOf(ctx, copied)
	if err != nil || len(files) == 0 {
		return nil, err
	}
	from, err := os.OpenRoot(b.cfg.FilesDir()) // whatever the records say, nothing outside is read
	if err == nil {
		defer from.Close()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	faults := map[string]string{}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		to := filepath.Join(work, "files", filepath.FromSlash(f.name))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return nil, err
		}
		var in *os.File
		err := fs.ErrNotExist
		if from != nil {
			in, err = from.Open(filepath.FromSlash(f.name))
		}
		if errors.Is(err, fs.ErrNotExist) {
			faults[f.name] = lost
			continue
		}
		if err != nil {
			return nil, err
		}
		sum := sha256.New()
		err = writeNew(to, io.TeeReader(in, sum))
		in.Close()
		if err != nil {
			return nil, err
		}
		if hex.EncodeToString(sum.Sum(nil)) != f.sum {
			faults[f.name] = altered
		}
	}
	if len(faults) == 0 {
		return nil, nil
	}
	// Somebody may have deleted a document since its record was copied. Then
	// the file is not lost, but the copy of the records is too old.
	live, err := openCopy(b.cfg.DBPath(), false)
	if err != nil {
		return nil, err
	}
	defer live.Close()
	now, err := filesOf(ctx, live)
	if err != nil {
		return nil, err
	}
	for name, fault := range faults {
		if fault == lost && !slices.ContainsFunc(now, func(f storedFile) bool { return f.name == name }) {
			return nil, errDeleted
		}
	}
	return faults, nil
}

// check looks at a whole backup and prints what is in it.
func (b *backup) check(ctx context.Context, dir string) error {
	var note backupNote
	raw, err := os.ReadFile(filepath.Join(dir, noteFile))
	if err != nil {
		if _, no := os.Stat(dir); no != nil {
			return no
		}
		return fmt.Errorf("it was never finished, or is something else: %w", err)
	}
	if err := json.Unmarshal(raw, &note); err != nil {
		return fmt.Errorf("read %s: %w", noteFile, err)
	}
	fmt.Fprintf(b.out, "Records of %s, copied by %s\n", note.MadeAt.UTC().Format("2006-01-02 15:04:05 UTC"), note.MadeBy)
	d, err := b.checkDatabase(ctx, dir, mainFile, note)
	if err != nil {
		return err
	}
	defer d.Close()
	var members, users int
	var last string
	if err := d.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM members), (SELECT count(*) FROM users), coalesce((SELECT max(at) FROM audit_log), 'never')`).Scan(&members, &users, &last); err != nil {
		return err
	}
	b.say("", "members: %d, people: %d, last entry in the audit log: %s", members, users, last)
	if note.Traffic {
		t, err := b.checkDatabase(ctx, dir, trafficFile, note)
		if err != nil {
			return err
		}
		t.Close()
	} else {
		b.say(trafficFile, "not included")
	}
	if err := b.checkFiles(ctx, dir, d, note.Faults); err != nil {
		return err
	}
	return b.checkKey(ctx, dir, d, note.Key)
}

func (b *backup) checkDatabase(ctx context.Context, dir, name string, note backupNote) (*sql.DB, error) {
	full := filepath.Join(dir, name)
	size, sum, err := digest(full)
	if err != nil {
		return nil, err
	}
	if sum != note.Sums[name] {
		return nil, fmt.Errorf("%s has changed since the backup was made", name)
	}
	d, err := openCopy(full, true)
	if err != nil {
		return nil, err
	}
	var state string
	var orphans, schema int
	look := `PRAGMA integrity_check(1)`
	if name == trafficFile {
		// It also looks up every row of an index, which takes a quarter of an hour
		// for tens of millions of them. VACUUM INTO has just made them from the rows.
		look = `PRAGMA quick_check(1)`
	}
	if err = d.QueryRowContext(ctx, look).Scan(&state); err == nil && state != "ok" {
		err = errors.New("damaged: " + state)
	}
	if err == nil {
		if err = d.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM pragma_foreign_key_check), (SELECT count(*) FROM schema_migrations)`).Scan(&orphans, &schema); err == nil && orphans > 0 {
			err = fmt.Errorf("%d rows name a record that is not there", orphans)
		}
	}
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("%s: %w", name, cmp.Or(ctx.Err(), err))
	}
	b.say(name, "%s, checksum, integrity and foreign keys are right", bytesText(size))
	return d, nil
}

// checkFiles compares each file with the checksum in its record.
func (b *backup) checkFiles(ctx context.Context, dir string, d *sql.DB, known map[string]string) error {
	files, err := filesOf(ctx, d)
	if err != nil {
		return err
	}
	var total int64
	var bad []string
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		size, sum, err := digest(filepath.Join(dir, "files", filepath.FromSlash(f.name)))
		fault := ""
		switch {
		case errors.Is(err, fs.ErrNotExist):
			fault = lost
		case err != nil:
			return err
		case sum != f.sum:
			fault = altered
		}
		total += size
		if fault != "" && fault != known[f.name] {
			bad = append(bad, path.Join("files", f.name)+" is "+fault)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%d of %d files are not as recorded: %s", len(bad), len(files), strings.Join(bad[:min(len(bad), 10)], "; "))
	}
	b.faults = len(known)
	b.say("files", "%d of %d with %s, compared with their recorded checksums", len(files)-len(known), len(files), bytesText(total))
	for _, f := range files {
		if fault := known[f.name]; fault != "" {
			b.say("", "Warning: %s was %s on the server already: %s", f.label, fault, path.Join("files", f.name))
		}
	}
	return nil
}

// checkKey tries a key on what is sealed, because a backup that comes with the
// wrong one restores everything but the passwords.
func (b *backup) checkKey(ctx context.Context, dir string, d *sql.DB, inside bool) error {
	key, from := b.cfg.Secret, "PEERLOOM_SECRET"
	if os.Getenv(from) == "" {
		from = b.cfg.KeyPath()
	}
	if inside {
		from = filepath.Join(dir, keyFile)
		raw, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		if key, err = hex.DecodeString(strings.TrimSpace(string(raw))); err != nil || len(key) != 32 {
			return fmt.Errorf("%s is not a key", from)
		}
	}
	about := "included. Keep this backup where nobody else can read it"
	if !inside {
		about = "not included. Without it, the secrets in this backup cannot be read"
	}
	b.say("key", "%s", about)
	if key == nil {
		b.say("", "None is at hand to try. Name it in PEERLOOM_SECRET to see whether it fits")
		return nil
	}
	box, err := crypt.NewBox(key)
	if err != nil {
		return err
	}
	opened, all, err := tryKey(ctx, d, box)
	if err != nil {
		return err
	}
	switch b.badKey = opened < all; {
	case all == 0:
		b.say("", "No secret is stored yet that it could be tried on")
	case b.badKey:
		b.say("", "Warning: %s opens only %d of %d stored secrets", from, opened, all)
	case inside:
		b.say("", "It opens every stored secret, %d in all", all)
	default:
		b.say("", "%s fits: it opens every stored secret, %d in all. Keep a copy of it somewhere else", from, all)
	}
	return nil
}

// sealed names the passwords that somebody would have to enter again without
// the key, with the place each is sealed for. A test looks for others.
var sealed = []struct {
	query string
	place func(id int64) string
}{
	{`SELECT id, snmp_community_enc FROM switches`, snmp.CommunityPlace},
	{`SELECT user_id, secret_enc FROM totp`, func(id int64) string { return fmt.Sprintf("totp:%d", id) }},
	{`SELECT id, ipv4_md5_enc FROM port_vlans`, func(id int64) string { return fmt.Sprintf("port_vlan:%d:ipv4_md5", id) }},
	{`SELECT id, ipv6_md5_enc FROM port_vlans`, func(id int64) string { return fmt.Sprintf("port_vlan:%d:ipv6_md5", id) }},
	{`SELECT 1, json_extract(value, '$.tokenEnc') FROM settings WHERE key = 'ptr'`, func(int64) string { return api.PTRTokenPlace }},
}

func tryKey(ctx context.Context, d *sql.DB, box *crypt.Box) (opened, all int, err error) {
	for _, s := range sealed {
		rs, err := d.QueryContext(ctx, s.query)
		if err != nil {
			return 0, 0, err
		}
		for rs.Next() {
			var id int64
			var text sql.NullString
			if err := rs.Scan(&id, &text); err != nil {
				rs.Close()
				return 0, 0, err
			}
			if text.String == "" {
				continue
			}
			all++
			if _, err := box.Open(s.place(id), text.String); err == nil {
				opened++
			}
		}
		if err := errors.Join(rs.Err(), rs.Close()); err != nil {
			return 0, 0, err
		}
	}
	for _, section := range settings.Catalogue {
		for _, f := range section.Fields {
			if f.Kind != settings.Secret {
				continue
			}
			switch plain, err := settings.OpenSecret(ctx, d, box, f.Key); {
			case err != nil:
				all++
			case plain != "":
				opened, all = opened+1, all+1
			}
		}
	}
	switch c, err := mail.Load(ctx, d, box); {
	case errors.Is(err, mail.ErrPassword):
		all++
	case err == nil && c.Password != "":
		opened, all = opened+1, all+1
	case err != nil && !errors.Is(err, mail.ErrNotConfigured):
		return 0, 0, err
	}
	return opened, all, nil
}

func bytesText(n int64) string {
	if n < 1_000_000 {
		return fmt.Sprintf("%d kB", (n+999)/1000)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/1e6)
}

func digest(name string) (int64, string, error) {
	f, err := os.Open(name)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	sum := sha256.New()
	n, err := io.Copy(sum, f)
	return n, hex.EncodeToString(sum.Sum(nil)), err
}

func writeNew(name string, r io.Reader) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Sync(), f.Close())
}

// syncDir waits until the disk has a file, or the names in a directory.
func syncDir(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func syncDirs(root string) error {
	return filepath.WalkDir(root, func(name string, e fs.DirEntry, err error) error {
		if err != nil || !e.IsDir() {
			return err
		}
		return syncDir(name)
	})
}
