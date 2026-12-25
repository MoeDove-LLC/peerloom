package legacy

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"peerloom/internal/auth"
)

// appPasswords brings over what other systems check by themselves, with the hash
// they know. Only operators keep them: in the older system people who had lost
// that role could go on using theirs without seeing them.
func (im *importer) appPasswords() error {
	if v, ok := im.env[pagesOff+"APP_PASSWORD"]; ok && !off(v) {
		if err := im.setting("security", map[string]bool{"appPasswords": false}); err != nil {
			return err
		}
		im.todo("Application passwords were switched off in the older system, so they are here. Switch them on under Settings, Sign-in rules, before a TACACS or RADIUS server asks Peerloom.")
	}
	day := im.now.AddDate(0, 0, -28)
	if err := im.each("app_passwords", "app_passwords", func(r *row) error {
		user := r.int("user_id")
		if !im.known("user", user) {
			return r.skip("names a missing user")
		}
		if !slices.ContainsFunc(slices.Collect(maps.Values(im.byUser[user])), func(l linkFact) bool { return l.role == "operator" }) {
			return r.skip("its owner is no operator, and only operators have them")
		}
		hash, salt := r.text("password"), r.text("salt")
		kind := auth.AppKind(hash, salt)
		if kind == "" {
			return r.skip("is stored in an unknown format")
		}
		expires, ok := r.at("expires").(string)
		if !ok {
			return r.skip("has no expiry date")
		}
		if expires < stamp(day) {
			return r.skip("ran out more than four weeks ago")
		}
		return im.put("app_passwords", cols{"id": r.int("id"), "user_id": user, "description": cut(first(r.text("description"), "Imported password "+r.key), 255), "kind": kind, "hash": hash, "salt": salt,
			"expires_at": expires, "created_at": r.created("created_at"), "last_used_at": r.at("last_seen_at"), "last_used_from": r.opt("last_seen_from")})
	}); err != nil {
		return err
	}
	if t := im.rep.table("app_passwords"); t != nil && t.Written > 0 {
		im.todo("Application passwords came over (%d). Programs that read them from the older database have to ask Peerloom instead. Before a TACACS server takes its users from here, each operator marks one bcrypt password for network devices under My account, Application passwords.", t.Written)
	}
	return im.each("app_passwords_last_logins", "app_password_uses", func(r *row) error {
		password := r.int("app_password_id")
		r.raw("created_at") // says the same as last_seen_at, by the clock of the database
		if !im.known("app_passwords", password) {
			return r.skip("belongs to a password that was not imported")
		}
		at, ok := r.at("last_seen_at").(string)
		if !ok {
			return r.skip("has no time")
		}
		if at < stamp(im.now.AddDate(0, 0, -90)) {
			return r.skip("is older than 90 days")
		}
		return im.put("app_password_uses", cols{"id": r.int("id"), "app_password_id": password, "at": at, "source": r.text("last_seen_from")})
	})
}

// answered collects from the preferences of users what they said about a list.
func (im *importer) answered(list string, user int64, wanted bool) {
	list = strings.ToLower(strings.TrimSpace(list))
	if im.answers == nil {
		im.answers = map[string]map[int64]bool{}
	}
	if im.answers[list] == nil {
		im.answers[list] = map[int64]bool{}
	}
	im.answers[list][user] = im.answers[list][user] || wanted
}

// notListName is what cannot stand in the name of a list, see accessHandle in
// package api.
var notListName = regexp.MustCompile(`[^a-z0-9._+-]+`)

// mailingLists makes a list for every name that somebody answered about. What
// the older system knew beside the name stood in a file of its own.
func (im *importer) mailingLists() error {
	var made []string
	for _, name := range slices.Sorted(maps.Keys(im.answers)) {
		base := cut(first(strings.Trim(notListName.ReplaceAllString(name, "-"), "._+-"), "list"), 90)
		handle := base
		for n := 2; slices.Contains(made, handle); n++ {
			handle = fmt.Sprintf("%s-%d", base, n)
		}
		if handle != name {
			im.rep.Notes = append(im.rep.Notes, "The mailing list \""+name+"\" is called "+handle+" here.")
		}
		list, err := im.insert("mailing_lists", cols{"handle": handle, "name": handle})
		if err != nil {
			return err
		}
		made = append(made, handle)
		for user, wanted := range im.answers[name] {
			if !im.known("user", user) {
				continue
			}
			if err := im.put("mailing_list_answers", cols{"list_id": list, "user_id": user, "wanted": wanted, "changed_at": stamp(im.now)}); err != nil {
				return err
			}
		}
	}
	if len(made) > 0 {
		im.todo("Mailing lists: %s. Who joined and who did not came over. Name, description, address, archive and whether associate members may join stood in config/mailinglists.php, which is not read: enter them under Administration, Mailing lists, and delete lists that are no longer in use. The script for Mailman has to be fetched there again. Run it with -n first: it names the people it would add and remove.", strings.Join(made, ", "))
	}
	return nil
}
