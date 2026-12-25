package api

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// oldPages are the pages of the older system that others link to: directories
// that read its member export, its own mails, and what members have kept.
// Addresses only its operators used are not among them. Those about traffic
// between two members are in flows_links.go, because they need the records.
var oldPages = []string{"/lg", "/statistics", "/docstore", "/docstorec", "/dashboard", "/admin/dashboard", "/admin/statistics/members", "/profile", "/logout", "/username", "/2fa/configure", "/2fa/authenticate", "/api-key/list", "/user",
	"/customer/overview", "/filtered-prefixes", "/rs-filtering", "/rs-filter", "/irrdb/customer", "/switch/configuration", "/admin/app-password", "/admin/utils/ixf-compare"}

// OldPages leads from them to the present ones. The redirects are temporary:
// browsers keep a permanent one for good, and somebody may go back to the older
// system for a while.
func (a *API) OldPages(r chi.Router) {
	h := httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		to := oldPage(r.URL.Path)
		if to == "/traffic/members" {
			to += reportsOldView(r.URL.Query())
		}
		http.Redirect(w, r, to, http.StatusFound)
		return nil
	})
	for _, path := range oldPages {
		handle(r, "GET", path, h)
		handle(r, "GET", path+"/*", h)
	}
	handle(r, "GET", "/password/reset/{token}", h) // such a link has long expired
	for _, path := range []string{"/public-content/{page}", "/static/{page}", "/content/{priv:[0-3]}/{page}"} {
		handle(r, "GET", path, h)
	}
	// Members came to their own logo whatever the number said, operators to that
	// of the member with the number.
	handle(r, "GET", "/customer-logo/*", func(w http.ResponseWriter, r *http.Request) error {
		to := "/portal/company"
		if p := identity.From(r.Context()); p != nil && p.Role == identity.Operator {
			to = oldPage("/customer" + strings.TrimPrefix(r.URL.Path, "/customer-logo"))
		}
		http.Redirect(w, r, to, http.StatusFound)
		return nil
	})
}

// oldPage finds the present address. Members, switches, folders and the like
// kept their numbers when they were imported.
func oldPage(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	part := func(n int) string {
		if n < len(parts) {
			return parts[n]
		}
		return ""
	}
	number := func(n int) string {
		if id, err := strconv.ParseInt(part(n), 10, 64); err == nil && id > 0 {
			return strconv.FormatInt(id, 10)
		}
		return ""
	}
	// with adds one parameter, unless there is nothing to add.
	with := func(page, key, value string) string {
		if value == "" {
			return page
		}
		return page + "?" + url.Values{key: {value}}.Encode()
	}
	switch part(0) {
	case "lg":
		return oldGlass(parts[1:])
	case "statistics":
		switch kind := part(1); kind {
		case "infrastructure", "vlan", "switch", "location", "core-bundle":
			if number(2) == "" {
				return "/traffic"
			}
			return with("/traffic", "of", cmp.Or(map[string]string{"location": "facility", "core-bundle": "core"}[kind], kind)+"-"+number(2))
		case "member":
			if number(2) == "" {
				return "/traffic/own"
			}
			return "/traffic/members/" + number(2)
		case "member-drilldown":
			return "/traffic/own"
		case "members":
			return "/traffic/members"
		case "league-table":
			return "/traffic/ranking"
		case "utilisation":
			return "/traffic/utilisation"
		}
		return "/traffic"
	case "admin":
		if part(1) == "statistics" {
			return "/traffic/members"
		}
		if part(1) == "utils" {
			return "/comparison"
		}
		if part(1) == "app-password" {
			return "/account/app-passwords"
		}
	case "docstore":
		if part(1) == "dir" { // of releases before the present one
			return with("/documents", "folder", number(3))
		}
		return with("/documents", "folder", number(1))
	case "docstorec":
		return with("/documents", "member", number(1)) // folders and files have other numbers now
	case "profile":
		return "/account"
	case "logout":
		return "/login" // a GET request signs nobody out
	case "username", "password":
		return "/password/forgot"
	case "2fa":
		if part(1) == "configure" {
			return "/account/security"
		}
		return "/login"
	case "api-key":
		return "/account/api-keys"
	case "user":
		return "/people"
	case "customer":
		if number(2) == "" {
			return "/members"
		}
		return "/members/" + number(2)
	case "filtered-prefixes":
		return with("/route-servers/filtered", "member", number(1))
	case "rs-filtering":
		return with("/route-servers/rules", "member", number(1))
	case "rs-filter":
		return "/route-servers/rules"
	case "irrdb":
		return with("/route-servers/irr", "member", number(2))
	case "switch":
		return "/port-map"
	case "public-content", "static":
		return "/pages/" + pageSlug(part(1)) // written again here under the same address
	case "content":
		return "/pages/" + pageSlug(part(2))
	}
	return "/"
}

// oldGlass knows the routes of a table or session, and those for one prefix.
func oldGlass(parts []string) string {
	if len(parts) == 0 || parts[0] == "" {
		return "/looking-glass"
	}
	q := url.Values{}
	where := parts[1:]
	if len(where) == 5 && where[0] == "route" {
		q.Set("prefix", where[1]+"/"+where[2])
		where = where[2:]
	}
	if len(where) == 3 && slices.Contains([]string{"table", "protocol", "export"}, where[1]) {
		q.Set("scope", where[1])
		q.Set("name", where[2])
	}
	page := "/looking-glass/" + url.PathEscape(parts[0])
	if len(q) > 0 {
		page += "?" + q.Encode()
	}
	return page
}
