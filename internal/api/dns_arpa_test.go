package api

import (
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
)

// Zone files and scripts read these answers, so names, types and order count.
func TestDNSArpa(t *testing.T) {
	h := platformHarness(t)
	r := chi.NewRouter()
	r.Route("/admin/api/v4", func(r chi.Router) {
		r.Use(h.ID.Load, h.ID.LoadKey, identity.Require(identity.Operator))
		h.MountMachine(r)
	})
	h.h = r
	const base = "/admin/api/v4/dns/arpa/"
	if body := h.get("op", base+"1/4").Body.String(); strings.TrimSpace(body) != "[]" {
		t.Errorf("no host names yet: %s", body)
	}
	// Address 9 sorts before 10 as a number and after it as a text. Its
	// protocol is switched off, which the answer says but does not hide.
	h.address(20, 1, "198.51.100.9")
	h.address(21, 1, "2001:db8:1::9")
	h.exec(`UPDATE port_vlans SET ipv4_hostname = 'as13335.ixp.example', ipv6_hostname = 'as13335-v6.ixp.example.' WHERE id = 1;
		INSERT INTO ports (id,member_id) VALUES (3,3),(4,3);
		INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv4_hostname,ipv6_enabled,ipv6_id,ipv6_hostname) VALUES (3,3,1,0,20,'as3856.ixp.example',1,21,'bad name; IN NS evil')`)

	w := h.get("op", base+"1/4")
	want := `[{"enabled":false,"address":"198.51.100.9","hostname":"as3856.ixp.example","aton":"3325256713","arpa":"9.100.51.198.in-addr.arpa."},` +
		`{"enabled":true,"address":"198.51.100.10","hostname":"as13335.ixp.example","aton":"3325256714","arpa":"10.100.51.198.in-addr.arpa."}]`
	if got := strings.TrimSpace(w.Body.String()); w.Code != 200 || got != want || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Errorf("IPv4: %d %s\n got %s\nwant %s", w.Code, w.Header().Get("Content-Type"), got, want)
	}
	if got := h.get("op", base+"1/6").Body.String(); !strings.Contains(got, `{"enabled":true,"address":"2001:db8:1::10","hostname":"as13335-v6.ixp.example","aton":"20010db8000100000000000000000010","arpa":"0.1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.1.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa."}`) {
		t.Errorf("IPv6: %s", got)
	}

	w = h.get("op", base+"1/4/bind")
	if got := w.Body.String(); w.Code != 200 || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !strings.HasPrefix(got, ";;") || !strings.Contains(got, "Peering LAN") ||
		!strings.Contains(got, "\n9.100.51.198.in-addr.arpa.    IN      PTR     as3856.ixp.example.\n10.100.51.198.in-addr.arpa.    IN      PTR     as13335.ixp.example.\n") || !strings.HasSuffix(got, ";; END\n") {
		t.Errorf("zone file: %d\n%s", w.Code, got)
	}
	// One bad name must neither break the zone nor add a record to it.
	for line := range strings.Lines(h.get("op", base+"1/6/bind").Body.String()) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, ";") && !strings.HasSuffix(line, ".ip6.arpa.    IN      PTR     as13335-v6.ixp.example.") {
			t.Errorf("unexpected line in the IPv6 zone: %q", line)
		}
	}
	if got := h.get("op", base+"1/6/bind").Body.String(); !strings.Contains(got, ";; 2001:db8:1::9 is left out") {
		t.Errorf("nothing says that a name was left out:\n%s", got)
	}

	// BIND also refuses a zone in the reverse tree when a name in it could not
	// be the name of a host.
	for name, fits := range map[string]bool{"a.example": true, "a-1.example": true, "3com.example": true, "a_1.example": false, "-a.example": false, "a-.example": false, "a..example": false, strings.Repeat("a", 63) + ".example": true, strings.Repeat("a", 64) + ".example": false, "*.example": false, "a.example\nb": false} {
		h.exec(`UPDATE port_vlans SET ipv4_hostname = ? WHERE id = 1`, name)
		if got := strings.Contains(h.get("op", base+"1/4/bind").Body.String(), "PTR     "+name+".\n"); got != fits {
			t.Errorf("%q in the zone: %v, want %v", name, got, fits)
		}
	}

	for _, path := range []string{"9/4", "x/4", "1/5", "1/ipv4", "1/4/bind-full", "1/4/other", "0/4"} {
		if c := h.get("op", base+path).Code; c != 404 {
			t.Errorf("%s: %d, want 404", path, c)
		}
	}
	for user, code := range map[string]int{"": 401, "view": 403, "mgr": 403} {
		if c := h.get(user, base+"1/4").Code; c != code {
			t.Errorf("as %q: %d, want %d", user, c, code)
		}
	}
}
