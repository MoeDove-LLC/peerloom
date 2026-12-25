package snmp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
)

// stored is a switch port as the database knows it.
type stored struct {
	ID     int64
	Index  int64 // 0 when it was added by hand and never seen
	Name   string
	IfName string
}

func (s stored) label() string {
	if s.IfName != "" {
		return s.IfName
	}
	return s.Name
}

// Change is one stored port whose number no longer stands for its name.
type Change struct {
	PortID  int64  `json:"portId"`
	Name    string `json:"name"`
	Kind    string `json:"kind"` // moved, displaced or ambiguous
	From    int64  `json:"from"`
	To      int64  `json:"to"`             // where the name is now; 0 unless moved
	NowName string `json:"nowName"`        // what the old number stands for now
	NowDesc string `json:"nowDescription"` // empty when the old number is gone
}

const (
	moved     = "moved"     // the name answers under another number
	displaced = "displaced" // the name is gone and its number went to a port that moved
	ambiguous = "ambiguous" // several interfaces share the name
)

// Shift is a renumbering that waits for a decision. Members are attached to
// stored ports, so following the numbers blindly would move them to another
// physical socket.
type Shift struct {
	Token      string   `json:"token"` // identifies exactly this proposal
	DetectedAt string   `json:"detectedAt"`
	Changes    []Change `json:"changes"`
}

func (s *Shift) seal() {
	b, _ := json.Marshal(s.Changes)
	sum := sha256.Sum256(b)
	s.Token = hex.EncodeToString(sum[:8])
}

type match struct {
	Update  map[int64]Port // by stored port, including ports adopted by name
	Create  []Port
	Missing []int64
	Shift   *Shift
}

// compare pairs stored ports with what the device reports. Numbers identify a
// port only while the name behind the number stays the same.
func compare(have []stored, device []Port) match {
	m := match{Update: map[int64]Port{}}
	byIndex, byIfName, byDesc := map[int64]Port{}, map[string][]int64{}, map[string][]int64{}
	for _, p := range device {
		byIndex[p.Index] = p
		byIfName[p.IfName] = append(byIfName[p.IfName], p.Index)
		byDesc[p.Name] = append(byDesc[p.Name], p.Index)
	}
	places := func(s stored) []int64 {
		if s.IfName != "" && len(byIfName[""]) < len(device) {
			return byIfName[s.IfName]
		}
		return byDesc[s.Name]
	}
	used, taken := map[int64]bool{}, map[int64]bool{} // numbers held by stored ports; numbers that are settled
	var unsettled, manual []stored
	for _, s := range have {
		if s.Index != 0 {
			used[s.Index] = true
		}
		switch {
		case s.Index == 0:
			manual = append(manual, s)
		case slices.Contains(places(s), s.Index):
			m.Update[s.ID], taken[s.Index] = byIndex[s.Index], true
		default:
			unsettled = append(unsettled, s)
		}
	}
	var shift Shift
	var renamed []stored
	disputed := map[int64]bool{}
	for _, s := range unsettled {
		at, now := places(s), byIndex[s.Index]
		c := Change{PortID: s.ID, Name: s.label(), From: s.Index, NowName: now.IfName, NowDesc: now.Name}
		switch {
		case len(at) == 1 && !taken[at[0]]:
			c.Kind, c.To = moved, at[0]
			taken[c.To], disputed[c.From], disputed[c.To] = true, true, true
			shift.Changes = append(shift.Changes, c)
		case len(at) > 1:
			c.Kind, disputed[c.From] = ambiguous, true
			shift.Changes = append(shift.Changes, c)
		case now.Index != 0:
			renamed = append(renamed, s)
		default:
			m.Missing = append(m.Missing, s.ID)
		}
	}
	for _, s := range renamed {
		now := byIndex[s.Index]
		if disputed[s.Index] {
			shift.Changes = append(shift.Changes, Change{PortID: s.ID, Name: s.label(), Kind: displaced, From: s.Index, NowName: now.IfName, NowDesc: now.Name})
		} else {
			m.Update[s.ID] = now // the same socket under a new name
		}
	}
	for _, s := range manual {
		at := byDesc[s.Name]
		if len(at) == 0 {
			at = byIfName[s.Name]
		}
		if len(at) == 1 && !used[at[0]] && !disputed[at[0]] {
			m.Update[s.ID], used[at[0]] = byIndex[at[0]], true
		} else {
			m.Missing = append(m.Missing, s.ID)
		}
	}
	for _, p := range device {
		if !used[p.Index] && !disputed[p.Index] {
			m.Create = append(m.Create, p)
		}
	}
	if len(shift.Changes) > 0 {
		shift.seal()
		m.Shift = &shift
	}
	return m
}
