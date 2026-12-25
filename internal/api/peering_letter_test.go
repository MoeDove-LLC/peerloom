package api

import (
	"slices"
	"strings"
	"testing"
)

// A request that somebody of the exchange writes for a member says so, also
// when the operator uses the account of one of its people.
func TestPeeringRequestByTheExchange(t *testing.T) {
	h := peeringWorldLab(t)
	const at = "/members/2/peering/partners/3/request"
	h.exec(`UPDATE users SET name = 'Olga Operator' WHERE id = 1; UPDATE sessions SET actor_id = 1 WHERE user_id = 2`)
	for user, language := range map[string]string{"mgr": "en", "op": "zh"} {
		var d struct {
			From PeeringSender
			Text string
		}
		h.must(user, "GET", at+"?lang="+language, nil, &d)
		var seen peeringOutgoing
		h.must(user, "POST", at+"/preview", peeringBody{"language": language, "subject": "Peering?", "text": d.Text}, &seen)
		footer := map[string]string{"en": "\n\n-- \nSent by the exchange for Example through the member portal of Test IX.\nReplies go to peering@example.net.", "zh": "\n\n-- \n本邮件由交换中心代表 Example 通过 Test IX 的会员系统发送。\n回复将发送至 peering@example.net。"}[language]
		if !strings.HasSuffix(seen.Text, "\nExample"+footer) || strings.Contains(seen.Text, "Maria") || strings.Contains(seen.Text, "Olga") || d.From.Name != "" || seen.ReplyTo != "peering@example.net" {
			t.Errorf("%s: %+v\n%s", user, d.From, seen.Text)
		}
	}
}

// Nobody can set up a session with a port that is not connected yet.
func TestPeeringRequestLeavesOutIdlePorts(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`UPDATE members SET peering_email = 'p@twin.example' WHERE id = 4; UPDATE port_vlans SET rs_client = 0; UPDATE port_links SET state = 'awaitingxconnect' WHERE port_id = 1`)
	var d struct{ Text string }
	h.must("mgr", "GET", "/members/2/peering/partners/3/request", nil, &d)
	if strings.Contains(d.Text, "192.0.2.1  yours 192.0.2.3\n    IPv") || !strings.Contains(d.Text, "LAN One\n    IPv4  ours 192.0.2.2  yours 192.0.2.3\n    IPv6") || strings.Contains(d.Text, "not connected") {
		t.Errorf("one of two ports is connected:\n%s", d.Text)
	}
	p := h.partner(2, 3)
	if i := slices.IndexFunc(p.Addresses, func(a PeeringAddresses) bool { return a.VLANID == 1 && a.Family == 4 }); i < 0 || len(p.Addresses[i].Ours) != 2 || strings.Join(p.Addresses[i].Idle, " ") != "192.0.2.1" {
		t.Errorf("addresses: %+v", p.Addresses)
	}
	// While a side has no other port there, the request still names it.
	h.must("mgr", "GET", "/members/2/peering/partners/4/request?lang=zh", nil, &d)
	if !strings.Contains(d.Text, "IPv4  我方 192.0.2.2  贵方 192.0.2.4（尚未连通）\n") {
		t.Errorf("the partner is not connected:\n%s", d.Text)
	}
}

// Without a mail server the page says so before anybody writes a request.
func TestPeeringSaysThatMailIsOff(t *testing.T) {
	h := peeringWorldLab(t)
	h.Mail = nil
	refusal := func(partner string) string {
		var p, d struct{ Refusal, NextAt string }
		h.must("mgr", "GET", "/members/2/peering/partners/"+partner, nil, &p)
		h.must("mgr", "GET", "/members/2/peering/partners/"+partner+"/request", nil, &d)
		if p != d {
			t.Errorf("%s: %+v and %+v", partner, p, d)
		}
		return p.Refusal
	}
	if got := refusal("3"); got != "mail_off" {
		t.Errorf("refusal %q", got)
	}
	if got := refusal("4"); got != "no_address" { // the text could not go anywhere either
		t.Errorf("refusal without an address %q", got)
	}
	h.exec(`INSERT INTO peering_history (member_id, partner_id, kind, at, username, requests, outcome, recipient, subject, body) VALUES (2,3,'request',?,'mgr',1,'sent','p@x.example','S','T')`, platformStamp(platformNow()))
	if got := refusal("3"); got != "mail_off" { // waiting would not help
		t.Errorf("refusal after a request %q", got)
	}
	h.Mail = h.mail
	if got := refusal("3"); got != "too_soon" {
		t.Errorf("refusal with mail %q", got)
	}
}
