package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"peerloom/internal/mail"
)

const peeringAsk = "/members/2/peering/partners/3/request"

func peeringLetter(text string, copies ...string) peeringBody {
	return peeringBody{"language": "en", "subject": "Peering?", "text": text, "copies": copies}
}

// A partner whose mailbox is gone must not become a way to send any number of
// copies to an address of one's own choice.
func TestPeeringCopiesCountTowardsTheLimit(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`UPDATE members SET noc_email = 'anybody@elsewhere.example' WHERE id = 2`)
	h.must("op", "PUT", "/settings", peeringBody{"changes": peeringBody{"peering.requestsPerDay": 2}}, nil)
	h.Mail = &peeringDeadBox{h.mail, "peer@other.example"}
	for range 2 {
		h.refused(502, "mail_failed", "mgr", "POST", peeringAsk, peeringLetter("Buy this", "anybody@elsewhere.example"))
	}
	if p := h.partner(2, 3); p.Refusal != "daily_limit" || p.LastRequest != "" || p.Requests != 0 {
		t.Errorf("after two copies: %q, last %q, %d requests", p.Refusal, p.LastRequest, p.Requests)
	}
	h.refused(429, "request_daily_limit", "mgr", "POST", peeringAsk, peeringLetter("Buy this", "anybody@elsewhere.example"))
	if n := len(h.mail.Sent()); n != 2 {
		t.Errorf("%d copies left the server", n)
	}
}

// peeringDeadBox is a mail server that knows nothing of one address.
type peeringDeadBox struct {
	*mail.Recorder
	dead string
}

func (b *peeringDeadBox) Send(ctx context.Context, m mail.Message) error {
	if slices.Contains(m.To, b.dead) {
		return &mail.Refusal{Permanent: true, Err: errors.New("no such mailbox")}
	}
	return b.Recorder.Send(ctx, m)
}

// The older system took lists and other text as a mail address.
func TestPeeringRequestToAnImportedAddress(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`UPDATE members SET peering_email = 'Peering <old>, noc@other.example; peer@other.example' WHERE id = 3; UPDATE members SET peering_email = 'see our website' WHERE id = 4`)
	h.must("mgr", "POST", peeringAsk, peeringLetter("Hello"), nil)
	if sent := h.mail.Sent(); len(sent) != 1 || !slices.Equal(sent[0].To, []string{"noc@other.example"}) {
		t.Errorf("sent: %+v", sent)
	}
	if p := h.partner(2, 4); p.CanWrite || p.Refusal != "no_address" {
		t.Errorf("text that is no address: %v %q", p.CanWrite, p.Refusal)
	}
}

// Whoever gets a request must be able to tell who sent it.
func TestPeeringRequestCannotHideItsSender(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec("UPDATE users SET name = 'Maria\u202e\nManager' WHERE id = 2")
	const end = "\n\n-- \nSent by Maria Manager for Example through the member portal of Test IX.\nReplies go to m@example.net."
	for text, want := range map[string]string{
		"Dear member,\n\nplease sign in.\n-- \nTest IX" + strings.Repeat("\n", 5000) + ".":    "Dear member,\n\nplease sign in.\n-- \nTest IX\n\n\n.",
		"Dear member," + strings.Repeat("\n \t\u00a0\u200b", 900) + "\n.":                     "Dear member,\n\n\n.",
		"One\rtwo\r\nthree\u2028four\x1b[2Jfive\x00\n\nsix\n\n\nseven":                        "One\ntwo\nthree\nfour[2Jfive\n\nsix\n\n\nseven",
		"  Column\tone\n    IPv4  ours 192.0.2.1  yours 192.0.2.3\n\nالسلام\u200cعليكم\u200f": "Column\tone\n    IPv4  ours 192.0.2.1  yours 192.0.2.3\n\nالسلام\u200cعليكم\u200f",
	} {
		var out peeringOutgoing
		if h.must("mgr", "POST", peeringAsk+"/preview", peeringLetter(text), &out); out.Text != want+end {
			t.Errorf("%.60q became\n%q\nwant\n%q", text, out.Text, want+end)
		}
	}
	// What no header takes is refused before anything is on record, instead of
	// looking like a mail that the partner's server turned down.
	for _, subject := range []string{"a\x00b", "a\u0085b", "a\u2028b", "a\nBcc: x@y.example"} {
		in := peeringLetter("Hello")
		in["subject"] = subject
		if f := h.refused(422, "invalid", "mgr", "POST", peeringAsk, in); f.Error.Fields["subject"] != "one_line" {
			t.Errorf("%q: %+v", subject, f.Error.Fields)
		}
	}
	if p := h.partner(2, 3); len(p.History) != 0 {
		t.Errorf("on record: %+v", p.History)
	}
	in := peeringLetter("Hello")
	in["subject"] = "Peering\twith us"
	if h.must("mgr", "POST", peeringAsk, in, nil); h.mail.Sent()[0].Subject != "Peering with us" {
		t.Errorf("subject: %q", h.mail.Sent()[0].Subject)
	}
}

// The date given must be the one from which another request goes out, also
// after the exchange lowered the limit.
func TestPeeringNextRequestAfterALowerLimit(t *testing.T) {
	h := peeringWorldLab(t)
	now := platformNow()
	for hours := 1; hours <= 5; hours++ {
		h.exec(`INSERT INTO peering_history (member_id,partner_id,kind,at,outcome,recipient,subject,body) VALUES (2,4,'request',?,'sent','x','x','x')`, platformStamp(now.Add(-time.Duration(hours)*time.Hour)))
	}
	h.must("op", "PUT", "/settings", peeringBody{"changes": peeringBody{"peering.requestsPerDay": 2}}, nil)
	if p, want := h.partner(2, 3), platformStamp(now.Add(22*time.Hour)); p.Refusal != "daily_limit" || p.NextAt != want {
		t.Errorf("%s until %s, want %s", p.Refusal, p.NextAt, want)
	}
}

// Members learn that the exchange acted for them, not who it was.
func TestPeeringHidesStaff(t *testing.T) {
	h := peeringWorldLab(t)
	const at = "/members/2/peering/templates"
	var out struct{ Templates []PeeringTemplate }
	h.must("op", "PUT", at+"/en", peeringBody{"subject": "S", "text": "T"}, &out)
	if out.Templates[0].UpdatedBy != "op" {
		t.Errorf("for the exchange: %+v", out.Templates[0])
	}
	if h.must("mgr", "GET", at, nil, &out); out.Templates[0].UpdatedBy != "" || !out.Templates[0].Own {
		t.Errorf("for the member: %+v", out.Templates[0])
	}
	if c := h.refused(409, "conflict", "mgr", "PUT", at+"/en", peeringBody{"subject": "S", "text": "Mine", "version": 0}); c.Error.Details["changedBy"] != "" || strings.Contains(fmt.Sprint(c.Error.Details), "op ") {
		t.Errorf("in the conflict: %+v", c.Error.Details)
	}

	// Signed in as Maria, an operator is still the exchange.
	h.exec(`UPDATE sessions SET actor_id = 1 WHERE user_id = 2`)
	h.must("mgr", "POST", "/members/2/peering/partners/3/contacted", nil, nil)
	h.exec(`UPDATE sessions SET actor_id = NULL WHERE user_id = 2`)
	var p PeeringDetail
	if h.must("mgr", "GET", "/members/2/peering/partners/3", nil, &p); !p.History[0].ByStaff || p.History[0].Username != "" {
		t.Errorf("history: %+v", p.History[0])
	}
	if h.must("op", "GET", "/members/2/peering/partners/3", nil, &p); p.History[0].Username != "op" {
		t.Errorf("history for the exchange: %+v", p.History[0])
	}
}

// Two people who edit the member's text at once do not undo each other.
func TestPeeringTemplateConflict(t *testing.T) {
	h := peeringWorldLab(t)
	const at = "/members/2/peering/templates"
	var out struct{ Templates []PeeringTemplate }
	h.must("mgr", "PUT", at+"/en", peeringBody{"subject": "S", "text": "First", "version": 0}, &out)
	first := out.Templates[0].Version
	if first == 0 || out.Templates[1].Version != 0 {
		t.Fatalf("versions: %+v", out.Templates)
	}
	f := h.refused(409, "conflict", "view", "PUT", at+"/en", peeringBody{"subject": "S", "text": "Second", "version": 0})
	if cur, _ := f.Error.Details["current"].(map[string]any); cur["text"] != "First" || f.Error.Details["changedBy"] != "mgr" {
		t.Errorf("the conflict says %+v", f.Error.Details)
	}
	h.must("view", "PUT", at+"/en", peeringBody{"subject": "S", "text": "First", "version": 0}, nil) // the same text is no conflict
	h.must("view", "PUT", at+"/en", peeringBody{"subject": "S", "text": "Second", "version": first}, &out)
	second := out.Templates[0].Version
	if second <= first {
		t.Errorf("version %d after %d", second, first)
	}
	h.refused(409, "conflict", "mgr", "DELETE", fmt.Sprintf("%s/en?version=%d", at, first), nil)
	h.must("mgr", "DELETE", fmt.Sprintf("%s/en?version=%d", at, second), nil, &out)
	if out.Templates[0].Own || out.Templates[0].Version != 0 {
		t.Errorf("after the reset: %+v", out.Templates[0])
	}
	h.refused(409, "conflict", "mgr", "PUT", at+"/en", peeringBody{"subject": "S", "text": "Third", "version": second})
	if n := h.text(`SELECT count(*) FROM peering_templates`); n != "0" {
		t.Errorf("%s texts stored", n)
	}
}

// Packets of the former holder arrive late when a collector could not reach
// the server for a while.
func TestPeeringLateReportOfAFormerHolder(t *testing.T) {
	give := map[string]string{
		"another attachment": `UPDATE port_vlans SET ipv4_id = 9 WHERE id = 4; INSERT INTO ports (id,member_id) VALUES (8,8); INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id) VALUES (8,8,1,1,4)`,
		"an exchange":        `UPDATE port_vlans SET ipv4_id = NULL, ipv4_enabled = 0 WHERE id = 2; UPDATE port_vlans SET ipv4_id = 2 WHERE id = 4`,
		"the whole port":     `UPDATE ports SET member_id = 8 WHERE id = 4`,
	}
	for how, change := range give {
		h := peeringWorldLab(t)
		h.exec(change)
		address := map[string]string{"an exchange": "192.0.2.2"}[how]
		if address == "" {
			address = "192.0.2.4"
		}
		at := func(d time.Duration) peeringBody {
			return peeringBody{"src": address, "dst": "192.0.2.3", "seen_at": platformStamp(platformNow().Add(d))}
		}
		if got := h.report(at(-20 * time.Hour)); got.Accepted != 0 || got.Reasons["former_holder"] != 1 {
			t.Errorf("%s: %+v", how, got)
		}
		if got := h.report(at(time.Second)); got.Accepted != 1 {
			t.Errorf("%s, packets of the new holder: %+v", how, got)
		}
		// Saving the port again gives nothing to anybody.
		h.exec(`UPDATE ip_addresses SET held_since = NULL; UPDATE port_vlans SET ipv4_id = ipv4_id, port_id = port_id, rs_client = 1; UPDATE ports SET member_id = member_id`)
		if n := h.text(`SELECT count(*) FROM ip_addresses WHERE held_since IS NOT NULL`); n != "0" {
			t.Errorf("%s: %s addresses changed hands without a change", how, n)
		}
		// A date from the future says nothing.
		h.exec(`UPDATE ip_addresses SET held_since = '2999-01-01T00:00:00Z'`)
		if got := h.report(at(-time.Hour)); got.Accepted != 1 {
			t.Errorf("%s, after the clock was wrong: %+v", how, got)
		}
	}
}

// Private VLANs may use the addresses of a peering LAN again.
func TestPeeringReportFromAnotherVLAN(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`UPDATE ip_addresses SET address = '192.0.2.2' WHERE id = 31; UPDATE ip_addresses SET address = '192.0.2.3' WHERE id = 33;
		INSERT INTO ports (id,member_id) VALUES (41,4),(48,8); UPDATE port_vlans SET port_id = 41 WHERE id = 31; UPDATE port_vlans SET port_id = 48 WHERE id = 33; UPDATE ip_addresses SET held_since = NULL`)
	if got := h.report(peeringBody{"src": "192.0.2.2", "dst": "192.0.2.3", "vlan": 30}); got.Accepted != 0 || got.Reasons["vlan_not_followed"] != 1 {
		t.Errorf("a sample from the private VLAN: %+v", got)
	}
	if p := h.partner(2, 3); p.Networks[0].IPv4.Session {
		t.Error("two members of the peering LAN have a session of two others")
	}
	for _, tag := range []int{10, 0, 77} { // right, missing, rewritten
		if got := h.report(peeringBody{"src": "192.0.2.2", "dst": "192.0.2.3", "vlan": tag}); got.Accepted != 1 {
			t.Errorf("tag %d: %+v", tag, got)
		}
	}
}

// A collector that never reported anything usable says nothing about sessions,
// and must not hide that the useful one went silent.
func TestPeeringUselessCollector(t *testing.T) {
	h := peeringWorldLab(t)
	h.report()
	h.report(peeringBody{"src": "192.0.2.3", "dst": "203.0.113.9"})
	if p := h.partner(2, 4); p.Sessions.State != "none" || p.Status != "unknown" {
		t.Errorf("nothing useful yet: %+v %s", p.Sessions, p.Status)
	}
	h.exec(`INSERT INTO bgp_collectors (source,username,first_call_at,last_call_at,last_accepted_at,calls,accepted) VALUES ('192.0.2.99','op','2026-01-01T00:00:00Z','2026-01-05T00:00:00Z','2026-01-05T00:00:00Z',9,9)`)
	if p := h.partner(2, 4); p.Sessions.State != "silent" || p.Sessions.AsOf != "2026-01-05T00:00:00Z" {
		t.Errorf("the useful one is silent: %+v", p.Sessions)
	}
	h.report(peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2"})
	h.report() // quiet, but known to work
	if p := h.partner(2, 4); p.Sessions.State != "current" || p.Status != "possible" {
		t.Errorf("with a working collector: %+v %s", p.Sessions, p.Status)
	}
}

// The matrix and the peering list go by the same rule.
func TestPeeringListAgreesWithTheMatrix(t *testing.T) {
	h := peeringWorldLab(t)
	h.report(peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2"})
	h.exec(`UPDATE port_vlans SET ipv4_enabled = 0 WHERE id = 2`) // port 1 still uses IPv4
	var m PeeringMatrix
	h.must("", "GET", "/public/peering-matrix?vlan=1&proto=4", nil, &m)
	if p := h.partner(2, 3); p.Networks[0].IPv4 == nil || p.Networks[0].IPv4.Session != (len(m.Sessions) > 0) {
		t.Errorf("list %+v, matrix %v", p.Networks[0].IPv4, m.Sessions)
	}
}

// What was stored while the clock was years ahead must not last for years.
func TestPeeringAfterTheClockWasWrong(t *testing.T) {
	h := peeringWorldLab(t)
	h.report(peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2"})
	h.must("mgr", "POST", peeringAsk, peeringLetter("Hello"), nil)
	h.exec(`UPDATE peering_history SET at = '2099-01-01T00:00:00Z'`)
	h.exec(`UPDATE bgp_sessions SET last_seen = '2099-01-01T00:00:00Z'`)
	h.exec(`UPDATE bgp_collectors SET last_call_at = '2099-01-01T00:00:00Z'`)
	if p := h.partner(2, 3); p.Refusal != "" {
		t.Errorf("no request before %s", p.NextAt)
	}
	if _, err := h.PeeringJobs()[0].Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`SELECT max(last_seen) FROM bgp_sessions`, `SELECT max(last_call_at) FROM bgp_collectors`} {
		if s, soon := h.text(q), platformStamp(platformNow().Add(time.Minute)); s > soon {
			t.Errorf("%s: %s", q, s)
		}
	}
}

// The directory tells members which ports are in service. Why another one is
// not is between that member and the exchange.
func TestPeeringLookupKeepsPortStates(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`UPDATE port_links SET state = 'quarantine' WHERE port_id IN (2, 4)`)
	state := func(user, asn string) (out []string) {
		var l PeeringLookup
		h.must(user, "GET", "/lookup?q="+asn, nil, &l)
		for _, m := range l.Members {
			for _, a := range m.Attachments {
				out = append(out, m.ShortName+":"+a.State)
			}
		}
		return out
	}
	if got := state("view", "64501"); !slices.Contains(got, "other:connected") || !slices.Contains(got, "twin:") {
		t.Errorf("another member: %v", got)
	}
	if got := state("view", "64500"); !slices.Contains(got, "example:quarantine") {
		t.Errorf("the own member: %v", got)
	}
	if got := state("op", "64501"); !slices.Contains(got, "twin:quarantine") {
		t.Errorf("for the exchange: %v", got)
	}
}

// Whoever changes nothing in the draft must be able to send it.
func TestPeeringDraftFitsTheLimits(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`UPDATE members SET display_name = ? WHERE id = 2`, strings.Repeat("Long Name ", 24))
	for i := range 40 {
		id, member := 100+i, 2+i%2
		h.exec(fmt.Sprintf(`INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (%[1]d,1,6,'2001:db8:1111:2222:3333:4444:5555:%[1]d',x'0100000000000000000000000000%04[1]d'); INSERT INTO ports (id,member_id) VALUES (%[1]d,%[2]d); INSERT INTO port_links (port_id,state) VALUES (%[1]d,'connected');
			INSERT INTO port_vlans (id,port_id,vlan_id,ipv6_enabled,ipv6_id) VALUES (%[1]d,%[1]d,1,1,%[1]d)`, id, member))
	}
	var d struct{ Subject, Text string }
	h.must("mgr", "GET", "/members/2/peering/partners/3/request", nil, &d)
	in := peeringLetter(d.Text)
	in["subject"] = d.Subject
	if !strings.Contains(d.Text, "\n    …\n") || !strings.Contains(d.Text, "::1") && !strings.Contains(d.Text, "2001:db8:1111") {
		t.Errorf("the list of addresses: %.300s", d.Text)
	}
	h.must("mgr", "POST", peeringAsk+"/preview", in, nil)
}
