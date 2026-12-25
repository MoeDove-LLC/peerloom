package registry

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"math"
	"strconv"
	"strings"
	"time"
)

// Export is what the comparison needs of a member export in the format of
// IX-F, whatever its version.
type Export struct {
	Exchanges []Exchange `json:"exchanges"`
	Networks  []Peer     `json:"networks"`
}

type Exchange struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Peer is a network in an export, with the speed of its ports at each exchange
// in the file. A port that says no speed counts as 0.
type Peer struct {
	ASN     int64            `json:"asn"`
	Name    string           `json:"name"`
	Website string           `json:"website,omitempty"`
	Email   string           `json:"email,omitempty"`
	Phone   string           `json:"phone,omitempty"`
	Policy  string           `json:"policy,omitempty"`
	Speeds  map[string]int64 `json:"speeds"` // Mbit/s by the number of the exchange
}

// What a file can hold at most. The largest exchanges have about a thousand
// members, and fastest keeps the sum of made up speeds within its type.
const (
	largestExport = 20 << 20
	mostNetworks  = 20_000
	mostExchanges = 1000
	fastest       = 1_000_000_000 // Mbit/s
)

// FetchExport reads the export of an exchange. The codes of a Trouble are
// unreachable, too_large, bad_answer and no_members.
func (s *Service) FetchExport(ctx context.Context, address string) (*Export, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, err := s.get(ctx, address, "", largestExport)
	if errors.Is(err, errTooLarge) {
		return nil, &Trouble{Code: "too_large"}
	}
	if err != nil {
		return nil, &Trouble{Code: "unreachable", Detail: err.Error()}
	}
	return ParseExport(raw)
}

// ParseExport reads versions 0.4 to 1.0 and forgives what exchanges get wrong:
// numbers in quotes, missing lists, and a file about one exchange that names it
// nowhere below. Lists are taken apart one entry at a time, because a file that
// is made to do harm would fill the memory otherwise.
func ParseExport(raw []byte) (*Export, error) {
	raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
	start := clip(string(raw[:min(len(raw), 1000)]), 200)
	if !json.Valid(raw) {
		return nil, &Trouble{Code: "bad_answer", Detail: start}
	}
	var doc struct {
		Exchanges json.RawMessage `json:"ixp_list"`
		Members   json.RawMessage `json:"member_list"`
	}
	read(raw, &doc)
	out, known := &Export{Exchanges: []Exchange{}, Networks: []Peer{}}, map[int64]bool{}
	exchange := func(id int64, name string) {
		if !known[id] {
			known[id] = true
			out.Exchanges = append(out.Exchanges, Exchange{id, cmp.Or(name, strconv.FormatInt(id, 10))})
		}
	}
	for x := range entries(doc.Exchanges) {
		var e struct {
			ID    json.RawMessage `json:"ixp_id"`
			Short json.RawMessage `json:"shortname"`
			Name  json.RawMessage `json:"name"`
		}
		read(x, &e)
		if id, ok := whole(e.ID); ok && len(out.Exchanges) <= mostExchanges {
			exchange(id, cmp.Or(words(e.Short), words(e.Name)))
		}
	}
	only := len(out.Exchanges) == 1
	some, at := false, map[int64]int{}
	for x := range entries(doc.Members) {
		some = true
		var m struct {
			ASN         json.RawMessage `json:"asnum"`
			Name        json.RawMessage `json:"name"`
			Website     json.RawMessage `json:"url"`
			Email       json.RawMessage `json:"contact_email"`
			Phone       json.RawMessage `json:"contact_phone"`
			Policy      json.RawMessage `json:"peering_policy"`
			Connections json.RawMessage `json:"connection_list"`
		}
		read(x, &m)
		n, ok := whole(m.ASN)
		if !ok || n < 1 || n > 4294967295 {
			continue
		}
		i, twice := at[n]
		if !twice {
			i, at[n] = len(out.Networks), len(out.Networks)
			out.Networks = append(out.Networks, Peer{ASN: n, Name: words(m.Name), Website: words(m.Website), Email: words(m.Email), Phone: words(m.Phone), Policy: words(m.Policy), Speeds: map[string]int64{}})
		}
		speeds := out.Networks[i].Speeds
		for x := range entries(m.Connections) {
			var c struct {
				ID    json.RawMessage `json:"ixp_id"`
				State json.RawMessage `json:"state"`
				Ports json.RawMessage `json:"if_list"`
			}
			read(x, &c)
			id, ok := whole(c.ID)
			if !ok && only {
				id, ok = out.Exchanges[0].ID, true
			}
			if !ok || strings.EqualFold(words(c.State), "inactive") {
				continue
			}
			exchange(id, "")
			if len(out.Exchanges) > mostExchanges {
				break
			}
			key := strconv.FormatInt(id, 10)
			speeds[key] += 0
			for port := range entries(c.Ports) {
				var p struct {
					Speed json.RawMessage `json:"if_speed"`
				}
				read(port, &p)
				speed, _ := whole(p.Speed)
				speeds[key] += min(max(speed, 0), fastest)
			}
		}
		if len(out.Networks) > mostNetworks || len(out.Exchanges) > mostExchanges {
			return nil, &Trouble{Code: "bad_answer", Detail: fmt.Sprintf("more than %d networks or %d exchanges", mostNetworks, mostExchanges)}
		}
	}
	if !some {
		return nil, &Trouble{Code: "no_members", Detail: start}
	}
	return out, nil
}

// read fills in what fits. A value of another kind than the format says counts
// as missing.
func read(raw json.RawMessage, into any) { _ = json.Unmarshal(raw, into) }

// entries are those of a list, and none if the value is something else.
func entries(raw json.RawMessage) iter.Seq[json.RawMessage] {
	return func(yield func(json.RawMessage) bool) {
		d := json.NewDecoder(bytes.NewReader(raw))
		if first, err := d.Token(); err != nil || first != json.Delim('[') {
			return
		}
		for d.More() {
			var x json.RawMessage
			if d.Decode(&x) != nil || !yield(x) {
				return
			}
		}
	}
}

// whole is a number without a fraction, also in quotes, that an interface in a
// browser can keep exactly.
func whole(raw json.RawMessage) (int64, bool) {
	text := string(raw)
	if strings.HasPrefix(text, `"`) {
		read(raw, &text)
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || n != math.Trunc(n) || math.Abs(n) >= 1<<53 {
		return 0, false
	}
	return int64(n), true
}

// words is a text, or the texts of a list as far as they fit.
func words(raw json.RawMessage) (out string) {
	if len(raw) == 0 || raw[0] != '[' {
		read(raw, &out)
		return oneLine(out, 255)
	}
	for x := range entries(raw) {
		var t string
		if read(x, &t); strings.TrimSpace(t) == "" {
			continue
		}
		if t = oneLine(t, 255); out != "" {
			t = ", " + t
		}
		if len(out)+len(t) > 500 {
			break
		}
		out += t
	}
	return out
}
