package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestOldPages(t *testing.T) {
	r := chi.NewRouter()
	(&API{}).OldPages(r)
	for old, want := range map[string]string{
		"/lg": "/looking-glass", "/lg/": "/looking-glass", "/lg/rs1-ipv4": "/looking-glass/rs1-ipv4", "/lg/rs1-ipv4/route-search": "/looking-glass/rs1-ipv4",
		"/lg/rs1-ipv4/routes/protocol/pb_0004_as112":           "/looking-glass/rs1-ipv4?name=pb_0004_as112&scope=protocol",
		"/lg/rs1-ipv6/route/2001:db8::/32/table/master6":       "/looking-glass/rs1-ipv6?name=master6&prefix=2001%3Adb8%3A%3A%2F32&scope=table",
		"/lg/rs1-ipv4/route/192.0.2.0/24/export/pb_0004_as112": "/looking-glass/rs1-ipv4?name=pb_0004_as112&prefix=192.0.2.0%2F24&scope=export",
		"/lg/..%2f%2fexample.org":                              "/", // never another site
		"/statistics/ixp":                                      "/traffic", "/statistics/ixp/pkts": "/traffic", "/statistics": "/traffic", "/statistics/infrastructure": "/traffic", "/statistics/infrastructure/2/bits": "/traffic?of=infrastructure-2",
		"/statistics/location/1": "/traffic?of=facility-1", "/statistics/vlan/2/ipv4/bits": "/traffic?of=vlan-2", "/statistics/switch/3": "/traffic?of=switch-3", "/statistics/switch/x": "/traffic", "/statistics/trunk/a": "/traffic",
		"/statistics/member": "/traffic/own", "/statistics/member/5": "/traffic/members/5", "/statistics/members": "/traffic/members", "/admin/statistics/members?infra=2&category=pkts&period=week": "/traffic/members?category=packets&infrastructure=2&period=week", "/statistics/members?infra=All&vlan=3&category=x": "/traffic/members", "/statistics/members?vlan=3&protocol=ipv4&category=bits&period=day": "/traffic/members?protocol=ipv4&vlan=3", "/statistics/members?vlan=3&protocol=ipv6&category=errs": "/traffic/members?category=errors&vlan=3", "/statistics/members?infra=1&protocol=ipv6": "/traffic/members?infrastructure=1", "/statistics/league-table": "/traffic/ranking", "/statistics/core-bundle/1": "/traffic?of=core-1",
		"/docstore": "/documents", "/docstore/4": "/documents?folder=4", "/docstore/dir/list": "/documents", "/docstore/dir/list/1": "/documents?folder=1", "/docstorec/5": "/documents?member=5", "/docstorec/5/file/download/9": "/documents?member=5",
		"/dashboard": "/", "/dashboard/peers": "/", "/admin/dashboard": "/", "/profile": "/account", "/logout": "/login", "/username": "/password/forgot", "/password/reset/abc": "/password/forgot", "/2fa/configure": "/account/security",
		"/2fa/authenticate": "/login", "/customer/overview/5/ports": "/members/5", "/customer/overview": "/members", "/rs-filtering/5": "/route-servers/rules?member=5", "/irrdb/customer/5/prefix/4": "/route-servers/irr?member=5",
		"/filtered-prefixes/5": "/route-servers/filtered?member=5", "/switch/configuration": "/port-map", "/admin/utils/ixf-compare": "/comparison", "/api-key/list": "/account/api-keys", "/admin/app-password/list": "/account/app-passwords", "/admin/app-password/history/3": "/account/app-passwords", "/user/list": "/people", "/user/view/3": "/people", "/rs-filter/edit/7": "/route-servers/rules",
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", old, nil))
		if got := w.Header().Get("Location"); w.Code != http.StatusFound || got != want {
			t.Errorf("%s: %d to %q, want %q", old, w.Code, got, want)
		}
	}
}
