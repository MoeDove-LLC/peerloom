package legacy

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"peerloom/internal/routerconf"
	"peerloom/internal/texts"
)

// ownSkin names the directory with which an exchange replaced files of the older
// system. Its files are PHP and cannot run here.
const ownSkin = "VIEW_SKIN"

var templateKeys = []string{ownSkin}

// skinPlaces says what does the work of a replaced file here. The first pattern
// that fits a file, without the ending, counts.
var skinPlaces = []struct {
	path *regexp.Regexp
	now  string
}{
	{regexp.MustCompile(`^api/v4/nagios/customers/`), "a template of your own for Nagios: members, under Administration, Own templates"},
	{regexp.MustCompile(`^api/v4/nagios/switches/`), "a template of your own for Nagios: switches, under Administration, Own templates"},
	{regexp.MustCompile(`^api/v4/nagios/birdseye-daemons/`), "a template of your own for Nagios: BIRD daemons, under Administration, Own templates"},
	{regexp.MustCompile(`^api/v4/nagios/birdseye-bgp-sessions/`), "a template of your own for Nagios: BGP sessions, under Administration, Own templates"},
	{regexp.MustCompile(`^api/v4/dns/`), "a template of your own for reverse DNS, under Administration, Own templates. Give it the same name, and name servers go on as before"},
	{regexp.MustCompile(`^api/v4/user/formatted/`), "a template of your own for the lists of users, under Administration, Own templates"},
	{regexp.MustCompile(`^services/grapher/smokeping/`), "a template of your own for Smokeping, under Administration, Own templates"},
	{regexp.MustCompile(`^services/grapher/mrtg/`), "lines of your own at the head or the foot of the MRTG configuration, under Administration, Own templates, Router configuration"},
	{regexp.MustCompile(`^services/grapher/email/`), "the reports by mail, under Traffic, Reports. Their words are under Administration, Own templates, Mails"},
	{regexp.MustCompile(`^api/v4/router/`), "the configuration of routers, which Peerloom writes itself. What you had added goes into lines of your own under Administration, Own templates, Router configuration"},
	{regexp.MustCompile(`^api/v4/rir/`), "the objects for the RIPE database, under Administration, Registry objects"},
	{regexp.MustCompile(`^customer/emails/welcome-email$`), "the welcome mail, under Administration, Own templates, Mails"},
	{regexp.MustCompile(`^(user|auth|api-key|app-password)/emails/`), "the mails about accounts, under Administration, Own templates, Mails"},
	{regexp.MustCompile(`^(customer|layer2-address)/emails/`), "the mails to exchange staff, under Administration, Own templates, Mails"},
	{regexp.MustCompile(`^patch-panel-port/(emails/|loa)`), "the mails and letters about cross-connects, under Patch panels, Letters and mail"},
	{regexp.MustCompile(`^peering-manager/`), "the text of requests to peer, which members write themselves in the peering manager"},
	{regexp.MustCompile(`^(dashboard/dashboard-info|rs-filter/introduction|layer2-address/customer-edit-msg|layouts/(header-documentation|staff-links|footer-content))$`), "the texts and links under Administration, Notices and links"},
	{regexp.MustCompile(`^layouts/footer-custom$`), "nothing: pages here run no scripts of others"},
	{regexp.MustCompile(`^layouts/ixp-logo-header$`), "the logo of the exchange, under Settings, Exchange"},
	{regexp.MustCompile(`^content/members/`), "the list of members for websites, which is built in"},
	{regexp.MustCompile(`^content/`), "the pages under Administration, Own pages. Write them again under the same address, and older links lead there"},
}

const skinClosed = "could not be read. Look at it yourself, and see templates.md in the guide for what does its work"

const nothingHere = "nothing: the pages themselves cannot be changed here"

// skinHooks are the files of the older system in which exchanges added lines to
// the configuration of BIRD, and the places that they had there.
var skinHooks = []struct {
	path  *regexp.Regexp
	place routerconf.Place
	kind  string // empty: named in the path
}{
	{regexp.MustCompile(`^api/v4/router/server/(bird2|bird2-2025)/f_import_as([0-9]{1,10})$`), routerconf.ImportFirst, "server"},
	{regexp.MustCompile(`^api/v4/router/server/(bird2|bird2-2025)/f_export_as([0-9]{1,10})$`), routerconf.Export, "server"},
	{regexp.MustCompile(`^api/v4/router/collector/(bird2|bird2-2025)/import-pre-extra$`), routerconf.ImportFirst, "collector"},
	{regexp.MustCompile(`^api/v4/router/as112/(bird|bird2)/custom-neighbors$`), routerconf.Head, "as112"},
	{regexp.MustCompile(`^api/v4/router/(server|collector|as112)/(?:bird|bird2|bird2-2025)/footer$`), routerconf.Foot, ""},
}

var (
	skinEnding = regexp.MustCompile(`\.(foil|blade)\.php$`)
	skinTag    = regexp.MustCompile(`(?s)<\?.*?(\?>|\z)`)
	skinQuiet  = regexp.MustCompile(`(?s)^<\?(php)?|\?>$|/\*.*?\*/|//[^\n]*|#[^\n]*|\s`)
	// The values that such files name most, by what they are called in a template.
	skinValue = regexp.MustCompile(`^<\?=\s*\$t->([a-z_>-]+?)\s*;?\s*\?>$`)
	skinWords = map[string]string{"handle": ".Router.Handle", "router->handle": ".Router.Handle", "router->asn": ".Router.ASN", "router->peering_ip": ".Router.Address", "router->router_id": ".Router.RouterID", "vlan->number": ".VLAN.Tag", "int->address": ".Session.Address", "int->autsys": ".Session.ASN"}
	birdNote  = regexp.MustCompile(`(?m)#.*$`)
)

// plainLines takes the PHP out of a file of lines for BIRD. ok is false when a
// program decides what the lines are.
func plainLines(s string) (text string, ok bool) {
	ok = true
	text = skinTag.ReplaceAllStringFunc(s, func(tag string) string {
		if m := skinValue.FindStringSubmatch(tag); m != nil && skinWords[m[1]] != "" {
			return "{{" + skinWords[m[1]] + "}}"
		}
		ok = ok && skinQuiet.ReplaceAllString(tag, "") == ""
		return ""
	})
	return strings.TrimSpace(text) + "\n", ok
}

// ownTemplates names every file of the exchange's own skin with what does its
// work here, and takes over the lines for BIRD. They stay switched off: nobody
// knows whether they still fit until somebody has read them.
func (im *importer) ownTemplates() error {
	skin := im.given(ownSkin)
	if skin == "" || skin == "placeholder" { // an empty one that came with it
		return nil
	}
	dir := path.Join("resources/skins", path.Clean("/"+skin))
	if st, err := im.old.root.Stat(dir); err != nil || !st.IsDir() {
		im.todo("The older system used files of its own from the skin %q, but %s was not found below %s. Copy that directory as well and import again, and the report names each file with what does its work here.", skin, dir, im.old.name)
		return nil
	}
	found := map[string][]string{} // files by what does their work now
	var pages []string
	var taken, unread []string // taken over, and those among them that never had an effect
	seen := map[string]bool{}
	err := fs.WalkDir(im.old.root.FS(), dir, func(name string, e fs.DirEntry, err error) error {
		file := strings.TrimPrefix(name, dir+"/")
		if err != nil { // no reason to stop an import
			found[skinClosed] = append(found[skinClosed], file)
			return nil
		}
		if !e.Type().IsRegular() && e.Type() != fs.ModeSymlink {
			return nil
		}
		if strings.HasPrefix(path.Base(file), ".") {
			return nil
		}
		at := skinEnding.ReplaceAllString(file, "")
		for _, h := range skinHooks {
			m := h.path.FindStringSubmatch(at)
			if m == nil {
				continue
			}
			lines, why, err := im.skinLines(name)
			switch {
			case err != nil:
				why = skinClosed
				fallthrough
			case why != "":
				found[why] = append(found[why], file)
				return nil
			}
			kind, asn := h.kind, any(nil)
			if kind == "" {
				kind = m[1]
			}
			if len(m) > 2 {
				n, err := strconv.ParseUint(m[2], 10, 32)
				if err != nil || n == 0 {
					break
				}
				asn = int64(n)
			}
			taken = append(taken, file)
			if h.kind != "as112" && h.kind != "" && strings.Contains(at, "/bird2-2025/") {
				unread = append(unread, file)
			}
			// The two directories for BIRD 2 often hold the same.
			key := fmt.Sprint(h.place, kind, asn, lines)
			if seen[key] {
				return nil
			}
			seen[key] = true
			return im.put("templates", cols{"kind": "lines", "target": string(h.place), "name": strings.TrimPrefix(at, "api/v4/router/"), "body": lines, "enabled": 0, "router_kind": kind, "asn": asn, "updated_at": im.now.UTC().Format(time.RFC3339)})
		}
		if m := skinContent.FindStringSubmatch(at); m != nil {
			ok, err := im.skinPage(skin, at, m[2])
			if err != nil {
				return err
			}
			if ok {
				pages = append(pages, file)
				return nil
			}
		}
		what := nothingHere
		for _, p := range skinPlaces {
			if p.path.MatchString(at) {
				what = p.now
				break
			}
		}
		found[what] = append(found[what], file)
		return nil
	})
	if err != nil {
		return fmt.Errorf("skin %s: %w", skin, err)
	}
	im.rep.Skin = append(im.rep.Skin, "From "+dir+".")
	if len(taken) > 0 {
		im.rep.Skin = append(im.rep.Skin, strings.Join(taken, ", ")+": taken over as lines of your own, switched off")
		im.todo("Lines for the configuration of routers came over from the skin %q and are switched off: %d. Look at them under Administration, Own templates, Router configuration. When you switch them on, they are tried with your routers first.", skin, len(seen))
	}
	if len(unread) > 0 {
		im.rep.Skin = append(im.rep.Skin, strings.Join(unread, ", ")+": the older system never read these files, because it looked for them in the directory bird2 only")
	}
	if len(pages) > 0 {
		im.rep.Skin = append(im.rep.Skin, strings.Join(pages, ", ")+": taken over as pages that only operators see")
		im.todo("Pages from the skin %q came over: %d. Only operators see them. Look at them under Administration, Own pages, and choose who may read them and whether they are in the menu. The number in the older address said it: 0 was everybody, 1 members, 2 their managers, 3 operators.", skin, len(pages))
	}
	for _, what := range slices.Sorted(maps.Keys(found)) {
		im.rep.Skin = append(im.rep.Skin, strings.Join(found[what], ", ")+": "+what)
	}
	return nil
}

// skinLines reads lines for BIRD. why says why they cannot be taken over.
func (im *importer) skinLines(name string) (lines, why string, err error) {
	const again = ". Write them again under Administration, Own templates, Router configuration"
	f, err := im.old.root.Open(name)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, texts.MaxBody+1))
	if err != nil {
		return "", "", err
	}
	lines, ok := plainLines(strings.ReplaceAll(string(b), "\r\n", "\n"))
	var wrong *texts.Error
	switch err := routerconf.CheckLines(lines); {
	case !ok:
		return "", "these lines are made by a program" + again, nil
	case len(b) > texts.MaxBody || !utf8.Valid(b):
		return "", "these lines cannot be used" + again, nil
	case strings.TrimSpace(birdNote.ReplaceAllString(lines, "")) == "":
		return "", "nothing: there are only comments in it", nil
	case errors.As(err, &wrong) && wrong.Code == "password":
		return "", "these lines hold a password. Put them into a file on the router and name it with include in lines of your own, under Administration, Own templates, Router configuration", nil
	case err != nil:
		return "", "these lines are no complete statements of BIRD" + again, nil
	}
	return lines, "", nil
}
