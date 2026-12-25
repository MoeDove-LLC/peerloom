package legacy

import (
	"strconv"
	"time"
)

// partnerNote gathers what a member wrote down about another one. The older
// table allowed several rows for the same two members.
type partnerNote struct {
	member, partner int64
	mark, notes     string
	at              string
	asked           string
	requests        int64
}

func (im *importer) partnerNotes() error {
	found, order := map[[2]int64]*partnerNote{}, []*partnerNote{}
	err := im.each("peering_manager", "peering_partners", func(r *row) error {
		member, partner := r.int("custid"), r.int("peerid")
		notes, asked, requests := r.text("notes"), r.at("email_last_sent"), max(r.int("emails_sent"), 0)
		peered, rejected, at := r.bool("peered"), r.bool("rejected"), r.created("updated_at", "created_at")
		switch {
		case !im.known("cust", member) || !im.known("cust", partner):
			return r.skip("names a missing member")
		case member == partner:
			return r.skip("is about the member itself")
		}
		key := [2]int64{member, partner}
		n := found[key]
		again := n != nil
		if !again {
			n = &partnerNote{member: member, partner: partner, mark: "auto"}
			found[key], order = n, append(order, n)
		}
		if peered {
			n.mark = "peered"
		} else if rejected && n.mark == "auto" {
			n.mark = "declined"
		}
		if notes != "" && n.notes != "" && notes != n.notes {
			notes = n.notes + "\n\n" + notes
		}
		n.notes, n.at, n.requests = first(notes, n.notes), max(n.at, at), n.requests+requests
		if s, ok := asked.(string); ok {
			n.asked = max(n.asked, s)
		} else if requests > 0 {
			n.asked = max(n.asked, at)
		}
		if again {
			return r.skip("joined with an earlier entry about the same member")
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, n := range order {
		if err := im.put("peering_partners", cols{"member_id": n.member, "partner_id": n.partner, "mark": n.mark, "notes": n.notes, "updated_at": n.at}); err != nil {
			return err
		}
		if n.asked == "" {
			continue
		}
		if err := im.put("peering_history", cols{"member_id": n.member, "partner_id": n.partner, "kind": "imported", "at": n.asked, "requests": max(n.requests, 1)}); err != nil {
			return err
		}
	}
	return nil
}

// The server forgets sessions after this time, so older ones are not worth
// moving. The older system never removed any.
const sessionAge = 60 * 24 * time.Hour

// bgpSessions brings the peering matrix over as it was, so it is not empty until
// samples have been collected again.
func (im *importer) bgpSessions() error {
	type session struct {
		vlan, low, high int64
		first, last     string
		samples         int64
		agent           string
	}
	found, order := map[[2]int64]*session{}, []*session{}
	oldest := stamp(im.now.Add(-sessionAge))
	err := im.each("bgp_sessions", "bgp_sessions", func(r *row) error {
		family := int(r.int("protocol"))
		x, y := im.address[family][r.int("srcipaddressid")], im.address[family][r.int("dstipaddressid")]
		agent, samples := r.text("source"), max(r.int("packetcount"), 1)
		last, _ := r.at("last_seen").(string)
		begun := r.created("created_at", "last_seen")
		switch {
		case last == "":
			return r.skip("has no time")
		case last < oldest:
			return r.skip("was last seen more than 60 days ago")
		case x == nil || y == nil || x.id == 0 || y.id == 0 || x == y || x.vlan != y.vlan:
			return r.skip("names addresses that are missing or on different VLANs")
		case x.usedBy == 0 || y.usedBy == 0:
			return r.skip("names an address that nobody uses any more")
		}
		key := [2]int64{min(x.id, y.id), max(x.id, y.id)}
		if s := found[key]; s != nil { // the older system stored both directions
			s.first, s.last, s.samples = min(s.first, begun), max(s.last, last), max(s.samples, samples)
			return r.skip("is the same session seen from the other side")
		}
		s := &session{x.vlan, key[0], key[1], min(begun, last), last, samples, agent}
		found[key], order = s, append(order, s)
		return nil
	})
	if err != nil {
		return err
	}
	for _, s := range order {
		if err := im.put("bgp_sessions", cols{"vlan_id": s.vlan, "low_id": s.low, "high_id": s.high, "first_seen": min(s.first, s.last), "last_seen": s.last, "samples": s.samples, "agent": s.agent}); err != nil {
			return err
		}
	}
	return nil
}

func (im *importer) peeringSettings() error {
	set := map[string]any{}
	if s := im.env["PEERING_MATRIX_MIN_AUTH"]; s != "" {
		if who, ok := map[string]string{"0": "public", "1": "viewer", "2": "manager", "3": "operator"}[s]; ok {
			set["matrixAccess"] = who
		} else {
			// Showing it to everybody would be the wrong way to guess.
			set["matrixAccess"] = "operator"
			im.todo("The older setting PEERING_MATRIX_MIN_AUTH was not 0 to 3, so only operators see the peering matrix. Choose who may see it under Settings, Peering.")
		}
	}
	if !off(im.env["IXP_FE_FRONTEND_DISABLED_PEERING_MATRIX"]) {
		set["matrixAccess"] = "operator"
		im.todo("The peering matrix was switched off in the older installation, so only operators see it now. Choose who may see it under Settings, Peering.")
	}
	if !off(im.env["IXP_FE_FRONTEND_DISABLED_PEERING_MANAGER"]) {
		set["manager"] = false
		im.todo("The peering manager was switched off in the older installation, so members do not have one now either. Open it to them under Settings, Peering.")
	}
	if s := im.env["PEERING_MATRIX_LOOKBACK_DAYS"]; s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= 365 {
			set["lookbackDays"] = n
		} else {
			im.todo("The older setting PEERING_MATRIX_LOOKBACK_DAYS was not a usable number and was ignored; 28 applies.")
		}
	}
	if len(set) == 0 {
		return nil
	}
	return im.setting("peering", set)
}
