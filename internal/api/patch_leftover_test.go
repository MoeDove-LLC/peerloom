package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// leave puts a finished connection of member 3 on port 1 the way the older
// system leaves it there: the state says free, everything else stays.
func (h *patchHarness) leave(state, fields string) {
	h.t.Helper()
	if fields != "" {
		fields = ", " + fields
	}
	h.sql(`UPDATE patch_ports SET state = '` + state + `'` + fields + ` WHERE id = 1`)
}

const patchOldLife = `member_id = 3, notes = 'secret of Other', private_notes = 'owes money', colo_circuit_ref = 'OLD-1', colo_billing_ref = 'BILL-1', ticket_ref = 'T-1', description = 'uplink of Other', owned_by = 'member', chargeable = 'yes',
	loa_code = 'x', assigned_on = '2020-01-01', connected_on = '2020-01-05', cease_requested_on = '2021-02-01', ceased_on = '2021-03-04', state_changed_on = '2021-03-05'`

// Whoever gets a free port next inherits nothing from the member before.
func TestPatchNextMemberInheritsNothing(t *testing.T) {
	// The second is the same word, spelled in the longer way that JSON allows.
	for _, word := range []string{`"allocate"`, `"\u0061llocate"`} {
		t.Run(word, func(t *testing.T) {
			h := newPatchHarness(t)
			h.panel("A", true)
			h.act(1, patchBody{"action": "allocate", "memberId": 3})
			if w, _ := h.upload("op", 1, "contract.txt", "of Other"); w.Code != 201 {
				t.Fatal(w.Code, w.Body)
			}
			h.leave("available", patchOldLife)
			p := h.port(1)
			if p.Leftover == nil || *p.Leftover != "2021-03-04" || !slices.Contains(p.Attention, "leftover") || !slices.Equal(p.Actions, []string{"allocate", "cease"}) {
				t.Fatalf("before: %+v", p)
			}
			p = h.act(1, patchBody{"action": json.RawMessage(word), "memberId": 2})
			if *p.MemberID != 2 || p.Notes != "" || p.PrivateNotes != "" || p.ColoCircuitRef != "" || p.ColoBillingRef != "" || p.TicketRef != "" || p.Description != "" || p.OwnedBy != nil || p.Files != 0 || p.Leftover != nil || len(p.Problems) > 0 || p.Letter == nil {
				t.Errorf("the next member gets %+v", p)
			}
			past := h.past(1)
			if len(past) != 1 || past[0].Member != "Other" || *past[0].MemberID != 3 || past[0].Cause != "ceased" || len(past[0].Files) != 1 {
				t.Fatalf("history: %+v", past)
			}
			if s := past[0].Was; s.Notes != "secret of Other" || s.PrivateNotes != "owes money" || s.CeasedOn != "2021-03-04" || s.ColoBillingRef != "BILL-1" || *s.AssignedOn != "2020-01-01" {
				t.Errorf("past connection: %+v", s)
			}
			if code := h.call("mgr", "GET", "/patch/files/1", nil, nil); code != 404 && code != 403 {
				t.Errorf("the next member reads the file of the one before: %d", code)
			}
			// Both the end of the old connection and the new one are in the log.
			var log string
			h.DB.QueryRow(`SELECT group_concat(action || ':' || member_id, ' ') FROM (SELECT action, member_id FROM audit_log WHERE entity = 'patch_port' AND entity_id = 1 ORDER BY id DESC LIMIT 2)`).Scan(&log)
			if log != "allocate:2 cease:3" {
				t.Errorf("activity: %s", log)
			}
		})
	}
}

// No port is stuck, whatever the older system left on it.
func TestPatchLeftoversHaveAWayOut(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", false)
	for _, c := range []struct{ state, fields, to, reason string }{
		{"ceased", patchOldLife, "available", ""},
		{"available", patchOldLife, "available", ""},
		{"broken", patchOldLife + ", state_reason = 'bent'", "broken", "bent"},
		{"reserved", "member_id = 3, state_changed_on = '2021-03-05'", "reserved", "Other"},
		{"prewired", "member_id = 3, switch_port_id = 3", "available", ""},
		{"available", "switch_port_id = 3", "available", ""},
		{"available", "internal_use = 1, assigned_on = '2999-01-01'", "available", ""},
		{"other", "notes = 'x'", "available", ""},
		{"ceased", "", "available", ""},
	} {
		h.leave(c.state, c.fields)
		p := h.port(1)
		if !slices.Contains(p.Actions, "cease") || p.Leftover == nil {
			t.Errorf("%s with %q offers %v", c.state, c.fields, p.Actions)
			continue
		}
		var list Page[PatchPort]
		h.want(200, "op", "GET", "/patch/ports?attention=1", nil, &list)
		if c.state != "other" && list.Total != 1 {
			t.Errorf("%s with %q is not among the ports that need work", c.state, c.fields)
		}
		n := p.History
		if p = h.act(1, patchBody{"action": "cease"}); p.State != c.to || p.StateReason != c.reason || p.MemberID != nil || p.Leftover != nil || len(p.Problems) > 0 || p.History != n+1 {
			t.Errorf("%s with %q becomes %+v", c.state, c.fields, p)
		}
		if past := h.past(1); past[0].Was.State != c.state {
			t.Errorf("history says %+v", past[0].Was)
		}
		h.sql(`UPDATE patch_ports SET state = 'available', state_reason = NULL, state_changed_on = NULL WHERE id = 1`)
	}
	// The cable to the switch may stay.
	h.leave("available", "member_id = 3, switch_port_id = 3")
	if p := h.act(1, patchBody{"action": "cease", "keepCable": true, "on": "2024-01-01"}); p.State != "prewired" || p.SwitchPortID == nil || *p.SwitchPortID != 3 || p.MemberID != nil {
		t.Errorf("kept cable: %+v", p)
	}
	if past := h.past(1); past[0].Was.CeasedOn != "2024-01-01" {
		t.Errorf("a day that was given: %s", past[0].Was.CeasedOn)
	}
	// Allocating a prewired port with leftovers keeps its cable too.
	h.leave("prewired", "notes = 'old'")
	if p := h.act(1, patchBody{"action": "allocate", "memberId": 2}); p.Notes != "" || p.SwitchPortID == nil {
		t.Errorf("prewired: %+v", p)
	}
	h.sql(`DELETE FROM ports WHERE member_id = 3`)
	// Then nothing holds the former member back.
	h.want(204, "op", "DELETE", "/members/3", patchBody{"confirm": "other"}, nil)
}

func TestPatchLeftoversStayOutOfOtherSteps(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", false)
	h.leave("available", "notes = 'old'")
	h.refused(409, "", "step_not_allowed", "POST", "/patch/ports/1/actions", patchBody{"action": "prewire", "switchPortId": 3})
	h.refused(422, "partnerId", "not_free", "POST", "/patch/ports/3/pair", patchBody{"partnerId": 1})
	var choices struct{ Partners []patchSlot }
	h.want(200, "op", "GET", "/patch/ports/3/choices", nil, &choices)
	if slices.ContainsFunc(choices.Partners, func(p patchSlot) bool { return p.ID == 1 }) || len(choices.Partners) != 4 {
		t.Errorf("partners: %+v", choices.Partners)
	}
	var bulk struct{ Changed int }
	h.want(200, "op", "POST", "/patch/panels/1/bulk", patchBody{"action": "pair", "preview": true}, &bulk)
	if bulk.Changed != 2 {
		t.Errorf("pairs: %d", bulk.Changed)
	}
	h.want(200, "op", "POST", "/patch/panels/1/bulk", patchBody{"action": "state", "state": "reserved", "preview": true}, &bulk)
	if bulk.Changed != 5 {
		t.Errorf("reserving: %d", bulk.Changed)
	}
	// A connection that moves here does not mix with what was here before.
	h.act(2, patchBody{"action": "allocate", "memberId": 2, "notes": "mine"})
	var moved PatchPort
	h.want(200, "op", "POST", "/patch/ports/2/move", patchBody{"targetId": 1}, &moved)
	if moved.ID != 1 || moved.Notes != "mine" || moved.Files != 0 {
		t.Errorf("moved: %+v", moved)
	}
	if past := h.past(1); len(past) != 1 || past[0].Was.Notes != "old" {
		t.Errorf("history of the target: %+v", past)
	}
	// Remarks about the port itself are no leftovers.
	h.sql(`UPDATE patch_ports SET description = 'by the door', private_notes = 'weak', owned_by = 'facility' WHERE id = 3`)
	if p := h.port(3); p.Leftover != nil || strings.Join(p.Actions, " ") != "allocate prewire reserve break" {
		t.Errorf("a described port: %+v", p)
	}
}
