package legacy

import (
	"bufio"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"peerloom/internal/routerconf"
)

// oldFiles reads below the root of the older installation and nowhere else,
// whatever paths its database contains.
type oldFiles struct {
	root    *os.Root
	name    string
	storage string // "storage" or, when that directory itself was given, "."
	found   int
}

func openOldFiles(dir string) (*oldFiles, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("older installation: %w", err)
	}
	for _, storage := range []string{"storage", "."} {
		for _, known := range []string{"app", "docstore", "docstore_customers", "files"} {
			if st, err := root.Stat(path.Join(storage, known)); err == nil && st.IsDir() {
				return &oldFiles{root: root, name: dir, storage: storage}, nil
			}
		}
	}
	root.Close()
	return nil, fmt.Errorf("%s does not look like the older installation: it has no storage directory with app, files or docstore in it", dir)
}

func (o *oldFiles) close() { o.root.Close() }

// has says whether something was copied, at a path below the top directory.
func (o *oldFiles) has(name string) bool {
	_, err := o.root.Stat(name)
	return err == nil
}

// open tries each path below the storage directory and reports a missing file
// as fs.ErrNotExist. Any other trouble, such as missing rights, is an error:
// leaving documents out because of it would lose them quietly.
func (o *oldFiles) open(paths ...string) (*os.File, error) {
	for _, p := range paths {
		f, err := o.root.Open(filepath.FromSlash(path.Join(o.storage, path.Clean("/"+p))))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
			f.Close()
			return nil, cmp.Or(err, fmt.Errorf("%s is not a regular file", p))
		}
		o.found++
		return f, nil
	}
	return nil, fs.ErrNotExist
}

// store writes into Peerloom's own files and can take everything back.
type store struct {
	dir  string
	dry  bool
	made []string
}

type stored struct {
	key  string
	size int64
	sum  string
}

// place says where the part of Peerloom that owns a file looks for it.
type place func(key string) string

func patchPlace(key string) string    { return filepath.Join("patch", key[:2], key) }
func documentPlace(key string) string { return filepath.Join("documents", key) }

// add copies one file under a random name.
func (s *store) add(at place, r io.Reader) (out stored, err error) {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails
	out.key = hex.EncodeToString(b)
	sum := sha256.New()
	if s.dry {
		out.size, err = io.Copy(sum, r)
	} else {
		out.size, err = s.write(filepath.Join(s.dir, at(out.key)), io.TeeReader(r, sum))
	}
	out.sum = hex.EncodeToString(sum.Sum(nil))
	return out, err
}

func (s *store) write(name string, r io.Reader) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	s.made = append(s.made, name)
	n, err := io.Copy(f, r)
	return n, errors.Join(err, f.Sync(), f.Close())
}

func (s *store) undo() {
	for _, name := range s.made {
		_ = os.Remove(name)
	}
}

const (
	gone     = "file is missing in the older installation"
	unasked  = "run again with --files to copy the files too"
	mismatch = "file differs from the checksum recorded for it; imported as found"
)

// copyFile brings one file over, or skips the row and returns false.
func (im *importer) copyFile(r *row, at place, sum string, paths ...string) (stored, bool, error) {
	if im.old == nil {
		return stored{}, false, r.skip(unasked)
	}
	f, err := im.old.open(paths...)
	if errors.Is(err, fs.ErrNotExist) {
		im.missing++
		return stored{}, false, r.skip(gone)
	}
	if err != nil {
		return stored{}, false, err
	}
	defer f.Close()
	out, err := im.store.add(at, f)
	if err == nil && sum != "" && !strings.EqualFold(sum, out.sum) {
		r.warn(mismatch)
	}
	return out, err == nil, err
}

// checkFiles tells a few lost files from a wrong directory.
func (im *importer) checkFiles() error {
	if im.old == nil || im.missing == 0 {
		return nil
	}
	if im.old.found == 0 {
		return fmt.Errorf("none of the %d files the database names was found below %s; correct --files, or leave it out to import without files", im.missing, im.old.name)
	}
	im.todo("%d files were missing in the older installation, so their entries were left out. The skipped rows above name them.", im.missing)
	return nil
}

// wanted, exchange and those in settings.go, carried.go and registry.go are the
// only settings used. The file also holds passwords, which stay where they are;
// only the key for PeeringDB, the client secret for signing in with it, the key of
// the member export and what opens a routing registry come along, and are sealed.
var wanted = append([]string{"IXP_API_PEERING_DB_API_KEY", "IXP_API_PEERING_DB_URL", "AUTH_PEERINGDB_ENABLED", "AUTH_PEERINGDB_PRIVS", "PEERINGDB_OAUTH_CLIENT_ID", "PEERINGDB_OAUTH_CLIENT_SECRET", "PEERING_MATRIX_MIN_AUTH", "PEERING_MATRIX_LOOKBACK_DAYS", "IXP_FE_FRONTEND_DISABLED_PEERING_MATRIX", "IXP_FE_FRONTEND_DISABLED_PEERING_MANAGER", "APP_TIMEZONE", "IXP_RPKI_RTR1_HOST", "IXP_RPKI_RTR1_PORT", "IXP_RPKI_RTR2_HOST", "IXP_RPKI_RTR2_PORT", "IXP_IRRDB_MIN_V4_SUBNET_SIZE", "IXP_IRRDB_MIN_V6_SUBNET_SIZE",
	"IXP_DEFAULT_MAXPREFIXES_V4", "IXP_DEFAULT_MAXPREFIXES_V6", "IXP_NO_TRANSIT_ASNS_OVERRIDE", "IXP_NO_TRANSIT_ASNS_EXCLUDE", "IXP_FE_LAYER2_ADDRESSES_CUST_CAN_EDIT",
	"GRAPHER_ACCESS_IXP", "GRAPHER_ACCESS_INFRASTRUCTURE", "GRAPHER_ACCESS_LOCATION", "GRAPHER_ACCESS_VLAN", "GRAPHER_ACCESS_SWITCH", "GRAPHER_ACCESS_TRUNK", "GRAPHER_ACCESS_CUSTOMER",
	"GRAPHER_BACKENDS", mrtgBefore + "WORKDIR", mrtgBefore + "DBTYPE", "GRAPHER_ACCESS_P2P", sampling}, carriedKeys...)

func read(key string) bool {
	if slices.Contains(templateKeys, key) || slices.Contains(latencyKeys, key) {
		return true
	}
	if slices.Contains(functionKeys, key) || slices.Contains(contentKeys, key) {
		return true
	}
	if slices.Contains(noticeKeys, key) {
		return true
	}
	if slices.Contains(measuredIn, key) {
		return true
	}
	return exchange[key] != "" || slices.Contains(wanted, key) || slices.Contains(doors, key) || slices.Contains(registryKeys, key) || slices.ContainsFunc(hiddenFields, func(h struct{ old, key string }) bool { return h.old == key })
}

// exchange maps the identity settings to the "exchange" section.
var exchange = map[string]string{"IDENTITY_SITENAME": "siteName", "IDENTITY_LEGALNAME": "legalName", "IDENTITY_ORGNAME": "orgName", "IDENTITY_CITY": "city", "IDENTITY_COUNTRY": "country", "IDENTITY_CORPORATE_URL": "website",
	"IDENTITY_SUPPORT_EMAIL": "supportEmail", "IDENTITY_SUPPORT_PHONE": "supportPhone", "IDENTITY_SUPPORT_HOURS": "supportHours", "IDENTITY_BILLING_EMAIL": "billingEmail", "IDENTITY_BILLING_PHONE": "billingPhone", "IDENTITY_BILLING_HOURS": "billingHours"}

// settings reads .env. A key that is present but empty stays distinct from an
// absent one, because the older system treated them differently.
func (o *oldFiles) settings() (map[string]string, error) {
	f, err := o.root.Open(".env")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out, all := map[string]string{}, map[string]string{}
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		k, v, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(lines.Text()), "export "), "=")
		k = strings.TrimSpace(k)
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		special := reference // in a value without quotes
		if m := dquoted.FindStringSubmatch(v); m != nil {
			v, special = m[1], inQuotes
		} else if strings.HasPrefix(v, "'") {
			if end := strings.IndexByte(v[1:], '\''); end >= 0 {
				v = v[1 : end+1]
			}
			special = nil
		} else if v, _, _ = strings.Cut(v, " #"); strings.HasPrefix(v, "#") {
			v = ""
		}
		if v = strings.TrimSpace(v); special != nil {
			v = special.ReplaceAllStringFunc(v, func(s string) string {
				if s[0] == '\\' {
					return s[1:]
				}
				if known, ok := all[s[2:len(s)-1]]; ok {
					return known
				}
				return s
			})
		}
		if all[k] = v; read(k) {
			out[k] = v
		}
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("read .env: %w", err)
	}
	return out, nil
}

// reference is how a line of .env names an earlier one. Between double quotes a
// backslash says that the quote, backslash or dollar after it is only a character.
var (
	reference = regexp.MustCompile(`\$\{[A-Za-z0-9_.]+\}`)
	dquoted   = regexp.MustCompile(`^"((?:[^"\\]|\\.)*)"`)
	inQuotes  = regexp.MustCompile(`\\["\\$]|` + reference.String())
)

// given is an older setting to copy as text. The older system read these words as
// no value.
func (im *importer) given(key string) string {
	s := im.env[key]
	if slices.Contains([]string{"null", "(null)", "false", "(false)", "empty", "(empty)"}, strings.ToLower(s)) {
		return ""
	}
	return s
}

type server struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// routingSettings carries the exchange-wide routing choices over.
func (im *importer) routingSettings() error {
	set := routerconf.DefaultSettings()
	number := func(key string, lo, hi int, into *int) {
		s := im.env[key]
		if s == "" {
			return
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < lo || n > hi {
			im.todo("The older setting %s was not a usable number and was ignored; %d applies.", key, *into)
			return
		}
		*into = n
	}
	number("IXP_IRRDB_MIN_V4_SUBNET_SIZE", 8, 32, &set.MaxLen4)
	number("IXP_IRRDB_MIN_V6_SUBNET_SIZE", 16, 128, &set.MaxLen6)
	number("IXP_DEFAULT_MAXPREFIXES_V4", 1, 10_000_000, &set.MaxPrefixes4)
	number("IXP_DEFAULT_MAXPREFIXES_V6", 1, 10_000_000, &set.MaxPrefixes6)
	if list, ok := im.env["IXP_NO_TRANSIT_ASNS_OVERRIDE"]; ok && (list == "" || im.given("IXP_NO_TRANSIT_ASNS_OVERRIDE") != "") {
		set.TransitASNs = im.asnList("IXP_NO_TRANSIT_ASNS_OVERRIDE", list)
	} else if drop := im.asnList("IXP_NO_TRANSIT_ASNS_EXCLUDE", im.given("IXP_NO_TRANSIT_ASNS_EXCLUDE")); len(drop) > 0 {
		set.TransitASNs = slices.DeleteFunc(set.TransitASNs, func(n uint32) bool { return slices.Contains(drop, n) })
	}
	rtr := []server{}
	for _, n := range []string{"1", "2"} {
		host := im.given("IXP_RPKI_RTR" + n + "_HOST")
		if host == "" {
			continue
		}
		port := 3323
		if s := im.env["IXP_RPKI_RTR"+n+"_PORT"]; s != "" && !strings.EqualFold(s, "false") {
			number("IXP_RPKI_RTR"+n+"_PORT", 1, 65535, &port)
		}
		rtr = append(rtr, server{host, port})
	}
	if im.rpki && len(rtr) == 0 {
		im.todo("Some routers check RPKI, but no validator is known. Add one under Administration, Routing settings; until then their configuration cannot be generated.")
	}
	if im.env != nil { // otherwise the built-in defaults equal those of the older system
		// The same object the settings page edits.
		if err := im.setting("routing", struct {
			routerconf.Settings
			RTR []server `json:"rtr"`
		}{set, rtr}); err != nil {
			return err
		}
	}
	if err := im.peeringDB(); err != nil {
		return err
	}
	about := map[string]string{}
	if im.zoneName != "" {
		about["timeZone"] = im.zoneName
	}
	for key, name := range exchange {
		if v := im.given(key); v != "" {
			about[name] = v
		}
	}
	if len(about) == 0 {
		return nil
	}
	return im.setting("exchange", about)
}

// peeringDB switches lookups on where the older system was set up for them: it
// had a key or an address of its own. Sign-in is on if it was on there. Otherwise
// nothing asks PeeringDB until an operator says so.
func (im *importer) peeringDB() error {
	key, address := im.given("IXP_API_PEERING_DB_API_KEY"), strings.TrimRight(im.given("IXP_API_PEERING_DB_URL"), "/")
	if address == "https://www.peeringdb.com/api" {
		address = ""
	}
	set := map[string]any{}
	im.peeringDBSignIn(set)
	if key != "" || address != "" {
		set["enabled"] = true
		im.rep.Notes = append(im.rep.Notes, "Lookups in PeeringDB are switched on, because the older system had a key or an address of its own for them. That is under Settings, PeeringDB.")
	}
	if address != "" {
		set["url"] = address
	}
	if key != "" && address != "" && !strings.HasPrefix(strings.ToLower(address), "https://") {
		im.todo("The PeeringDB key was left out, because the address %s is not encrypted. Change the address under Settings, PeeringDB, and enter the key there if you need it.", address)
	} else if key != "" {
		set["apiKeyEnc"] = im.box.Seal("settings:peeringdb:apiKey", key)
	}
	if len(set) == 0 {
		return nil
	}
	return im.setting("peeringdb", set)
}

func (im *importer) peeringDBSignIn(set map[string]any) {
	id, secret := im.given("PEERINGDB_OAUTH_CLIENT_ID"), im.given("PEERINGDB_OAUTH_CLIENT_SECRET")
	if id != "" {
		set["clientId"] = id
	}
	if secret != "" {
		set["clientSecretEnc"] = im.box.Seal("settings:peeringdb:clientSecret", secret)
	}
	if im.env["AUTH_PEERINGDB_PRIVS"] == "2" {
		set["newPeople"] = "manager"
	}
	switch on := !off(im.env["AUTH_PEERINGDB_ENABLED"]); {
	case im.env == nil:
		im.todo("Sign-in with PeeringDB is off, because the settings of the older system were not read. If people used it there, set it up under Settings, PeeringDB.")
	case on && (id == "" || secret == ""):
		im.todo("Sign-in with PeeringDB was on in the older system, but its client ID or client secret is missing in .env. It is off until you enter them under Settings, PeeringDB, and switch it on.")
	case on:
		set["signIn"] = true
		im.rep.Notes = append(im.rep.Notes, "Sign-in with PeeringDB stays on. The registration at PeeringDB stays valid only if Peerloom gets the host name of the older system, because the redirect address begins with it. With another name, add the address that Settings, PeeringDB shows to the registration.")
	default:
		im.rep.Notes = append(im.rep.Notes, "Sign-in with PeeringDB stays off.")
	}
}

// setting adds values to a section, which other steps may have begun.
func (im *importer) setting(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = im.tx.ExecContext(im.ctx, `INSERT INTO settings (key, value) VALUES (?1, ?2) ON CONFLICT (key) DO UPDATE SET value = json_patch(value, ?2)`, key, string(b))
	return err
}

func (im *importer) asnList(key, list string) []uint32 {
	out := []uint32{}
	for _, s := range strings.FieldsFunc(list, func(c rune) bool { return c == ',' || c == ' ' }) {
		n, err := strconv.ParseUint(strings.TrimPrefix(strings.ToUpper(s), "AS"), 10, 32)
		if err != nil {
			im.todo("The older setting %s held %q, which is not an AS number; it was left out.", key, s)
			continue
		}
		out = append(out, uint32(n))
	}
	return out
}
