package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"peerloom/internal/httpx"
)

// websiteMembers is the list of members that an exchange shows on its own
// website, with the fields that sites of exchanges read from the older system.
// It is an object with a key for each member, in the order of their names. It
// names logos whether or not the pages here show them.
func (a *API) websiteMembers(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	set, err := membersSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	if !set.PublicDirectory {
		return httpx.NotFound("List") // for everybody: a website sends no account
	}
	type member struct {
		Type    string `json:"type"`
		Website string `json:"corpwww"`
		Name    string `json:"name"`
		Number  int    `json:"numberofports"`
		Joined  string `json:"joined"`
		Ports   string `json:"ports"`
		Logo    any    `json:"logo"` // an address or false
		// Not for associates.
		ASN         any    `json:"autsys,omitempty"`
		Policy      string `json:"peeringpolicy,omitempty"`
		RouteServer string `json:"routeserver,omitempty"`
		IPv4        string `json:"ipv4,omitempty"`
		IPv6        string `json:"ipv6,omitempty"`
		id          int64
	}
	kinds := map[string]string{"full": "Full", "associate": "Associate", "internal": "Internal", "probono": "Pro-bono"}
	yes := map[bool]string{true: "Yes", false: "No"}
	// Ports in any state count, but not those of core links.
	rs, err := a.DB.QueryContext(ctx, `SELECT m.id, m.kind, coalesce(m.website,''), m.name, coalesce(m.joined_on,''), m.asn, m.peering_policy, coalesce((SELECT `+logoAddress+` FROM member_logos l WHERE l.member_id = m.id), ''),
			`+membersRSClient+`, EXISTS (SELECT 1 FROM ports p JOIN port_vlans pv ON pv.port_id = p.id WHERE p.member_id = m.id AND pv.ipv4_enabled = 1), EXISTS (SELECT 1 FROM ports p JOIN port_vlans pv ON pv.port_id = p.id WHERE p.member_id = m.id AND pv.ipv6_enabled = 1),
			(SELECT json_group_array(json_array(x.links, x.speed)) FROM (SELECT count(*) AS links, coalesce(l.speed_mbps, sp.speed_mbps, 0) AS speed, min(l.id) FROM ports p JOIN port_links l ON l.port_id = p.id LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id
				WHERE p.member_id = m.id AND NOT EXISTS (SELECT 1 FROM core_links c WHERE l.id IN (c.link_a_id, c.link_b_id)) GROUP BY p.id ORDER BY p.id) x)
		FROM members m WHERE `+membersListed+` ORDER BY m.name COLLATE NOCASE, m.id`)
	list, err := collect(rs, err, func(rs *sql.Rows, x *member) error {
		var kind, policy, logo, ports string
		var asn *int64
		var server, v4, v6 bool
		if err := rs.Scan(&x.id, &kind, &x.Website, &x.Name, &x.Joined, &asn, &policy, &logo, &server, &v4, &v6, &ports); err != nil {
			return err
		}
		x.Type, x.Logo = kinds[kind], false
		if logo != "" {
			x.Logo = a.BaseURL + logo
		}
		if kind != "associate" {
			x.ASN, x.Policy, x.RouteServer, x.IPv4, x.IPv6 = asn, policy, yes[server], yes[v4], yes[v6]
		}
		var groups [][2]int64
		if err := json.Unmarshal([]byte(ports), &groups); err != nil {
			return err
		}
		var said []string
		for _, g := range groups {
			x.Number += int(g[0])
			if g[1] == 0 {
				continue // nobody has said how fast it will be
			}
			text := websiteSpeed(g[1])
			if g[0] > 1 {
				text = strconv.FormatInt(g[0], 10) + "*" + text
			}
			said = append(said, text)
		}
		x.Ports = strings.Join(said, " + ")
		return nil
	})
	if err != nil {
		return err
	}
	out := bytes.NewBufferString("{")
	for i, x := range list { // a map would come in another order
		b, err := json.Marshal(x)
		if err != nil {
			return err
		}
		if i > 0 {
			out.WriteByte(',')
		}
		out.WriteString(`"` + strconv.FormatInt(x.id, 10) + `":`)
		out.Write(b)
	}
	out.WriteString("}\n")
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Cache-Control", "public, max-age=300")
	_, err = w.Write(out.Bytes())
	return err
}

// websiteSpeed writes a speed as the older system did.
func websiteSpeed(mbps int64) string {
	unit, size := "Mbps", 1.
	switch {
	case mbps >= 1_000_000:
		unit, size = "Tbps", 1_000_000
	case mbps >= 1000:
		unit, size = "Gbps", 1000
	}
	return strconv.FormatFloat(float64(mbps)/size, 'f', -1, 64) + " " + unit
}
