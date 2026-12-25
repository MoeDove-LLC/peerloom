package legacy

import (
	"net/mail"
	"strconv"
	"strings"

	"peerloom/internal/irr"
)

// registryKeys are the older settings about the RIPE database and whois.
var registryKeys = []string{"IXP_API_RIR_EMAIL_TO", "IXP_API_RIR_EMAIL_FROM", "IXP_API_RIR_PASSWORD", "IXP_RIPE_API_KEY", "IXP_API_WHOIS_PREFIX_HOST", "IXP_API_WHOIS_PREFIX_PORT"}

// asNames takes the list of AS numbers over, so that lookups know them at once.
func (im *importer) asNames() error {
	return im.each("asns", "as_names", func(r *row) error {
		n, name := r.asn("asn"), r.text("name")
		if n == nil || name == "" {
			return r.skip("has no valid AS number or no name")
		}
		country := strings.ToUpper(r.text("country_code"))
		if len(country) != 2 {
			country = ""
		}
		return im.put("as_names", cols{"asn": n, "name": name, "class": r.text("class"), "country": country})
	})
}

// registrySettings carries over how the older system reached a registry and
// whois. Its objects were files, and those who used them know them best.
func (im *importer) registrySettings() error {
	set := map[string]any{}
	if key := im.given("IXP_RIPE_API_KEY"); key != "" {
		set["ripe"], set["ripeKeyEnc"] = true, im.box.Seal("settings:registry:ripeKey", key)
	}
	for old, name := range map[string]string{"IXP_API_RIR_EMAIL_TO": "mailTo", "IXP_API_RIR_EMAIL_FROM": "replyTo"} {
		v := im.given(old)
		if a, err := mail.ParseAddress(v); v != "" && (err != nil || a.Address != v) {
			im.todo("The older setting %s held no mail address that can be used. Enter one under Settings, Registry objects.", old)
		} else if v != "" {
			set[name] = v
		}
	}
	// The older system sent "xxxxx" where nobody had set a password.
	if v := im.given("IXP_API_RIR_PASSWORD"); v != "" && strings.Trim(v, "x") != "" {
		if set["mailTo"] == nil {
			im.todo("The older setting IXP_API_RIR_PASSWORD did not come over: a password belongs to one address, and IXP_API_RIR_EMAIL_TO names none. If a registry takes your objects by mail, enter both under Settings, Registry objects.")
		} else {
			set["passwordEnc"] = im.box.Seal("settings:registry:password", v)
		}
	}
	if len(set) > 0 {
		if err := im.setting("registry", set); err != nil {
			return err
		}
		im.todo("The older system wrote objects for the RIPE database or another registry from files of its own, which were not read. Its access to the registry came over. Add each object once under Administration, Registry objects, compare it with what the registry has, and then remove the older command rir:generate-object from cron.")
	}

	lookup := map[string]any{}
	if host := im.given("IXP_API_WHOIS_PREFIX_HOST"); host != "" {
		if clean, ok := irr.CleanHost(host); ok {
			lookup["whois"], lookup["whoisHost"] = true, clean
			if n, err := strconv.Atoi(im.env["IXP_API_WHOIS_PREFIX_PORT"]); err == nil && n > 0 && n < 65536 {
				lookup["whoisPort"] = n
			}
		} else {
			im.todo("The older setting IXP_API_WHOIS_PREFIX_HOST held no server name that can be used. Enter one under Settings, Lookups.")
		}
	}
	if len(lookup) > 0 {
		if err := im.setting("lookup", lookup); err != nil {
			return err
		}
	}
	if t := im.rep.table("asns"); t != nil && t.Written > 0 {
		more := ""
		if len(lookup) == 0 {
			more = " The same goes for whois questions about prefixes."
		}
		im.todo("The names of AS numbers came over. The older system fetched them again every week. Here that is off until you switch it on under Settings, Lookups.%s", more)
	}
	return nil
}
