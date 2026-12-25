package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// People of a reseller see who connects through it, and nobody else's members.
func TestMembersResold(t *testing.T) {
	h := peeringWorldLab(t) // member 2 has the manager and the viewer; 3 and 4 have a port
	home := func(user string) (out struct{ Resold []ResoldMember }, raw string) {
		t.Helper()
		var body json.RawMessage
		if c := h.call(user, "GET", "/home/member", nil, &body); c != 200 {
			t.Fatalf("home as %q: %d %s", user, c, body)
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out, string(body)
	}
	if out, _ := home("mgr"); out.Resold != nil {
		t.Errorf("a member that sells nothing has a list: %+v", out.Resold)
	}
	h.exec(`UPDATE members SET is_reseller = 1 WHERE id = 2`)
	if out, _ := home("view"); out.Resold == nil || len(out.Resold) != 0 {
		t.Errorf("a reseller without members: %+v", out.Resold)
	}
	h.exec(`UPDATE members SET reseller_id = 2, joined_on = '2024-02-03', billing = '{"notes":"secret"}' WHERE id IN (3,4,6,7);
		UPDATE port_links SET speed_mbps = 10000 WHERE port_id = 3`)
	for _, user := range []string{"mgr", "view"} {
		out, raw := home(user)
		var got []string
		for _, m := range out.Resold {
			got = append(got, m.Name)
		}
		if strings.Join(got, ", ") != "Late Payer, Other Net, Twin Net" { // Former has left
			t.Errorf("as %q: %v", user, got)
			continue
		}
		late, other, twin := out.Resold[0], out.Resold[1], out.Resold[2]
		if late.Listed || late.Status != "suspended" || !other.Listed || other.Ports != 2 || other.CapacityMbps != 10000 || *other.ASN != 64501 || twin.Ports != 0 {
			t.Errorf("as %q: %+v", user, out.Resold)
		}
		for _, hidden := range []string{"secret", "l@late.example", "noc@other.example", "AS-OTHER"} {
			if strings.Contains(raw, hidden) {
				t.Errorf("as %q the answer holds %q", user, hidden)
			}
		}
	}
	// A foreign member's record stays closed to a reseller all the same.
	for path, want := range map[string]int{"/members/3": 403, "/members/3/bgp-sessions": 403, "/ports/3": 404, "/members/3/route-server-rules": 403} {
		if c := h.call("mgr", "GET", path, nil, nil); c != want {
			t.Errorf("%s: %d want %d", path, c, want)
		}
	}
}
