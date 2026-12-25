package api

import (
	"database/sql"
	"net/http"
	"slices"

	"peerloom/internal/httpx"
)

// The figures of the exchange, for planning and for reports. Each number leads
// to a list, so the filters in membersWhere and portsList have to count the
// same: members who have not left, without the exchange itself, and what is in
// service. A test compares the two.

type figuresSpeed struct {
	SpeedMbps int64 `json:"speedMbps"` // 0 when nobody entered one
	Ports     int   `json:"ports"`
}

// figuresPlace is a facility or an infrastructure.
type figuresPlace struct {
	ID           int64          `json:"id"` // 0 for ports without a switch port
	Name         string         `json:"name"`
	Members      int            `json:"members"`
	Ports        int            `json:"ports"` // every link of a LAG counts
	CapacityMbps int64          `json:"capacityMbps"`
	Speeds       []figuresSpeed `json:"speeds"`
}

type figuresVLAN struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	Infrastructure string `json:"infrastructure"`
	Members        int    `json:"members"`
	RouteServers   int    `json:"routeServers"` // of the members, how many use them
	IPv6           int    `json:"ipv6"`
}

type figuresKind struct {
	Kind    string `json:"kind"`
	Members int    `json:"members"`
}

var figuresMember = `m.kind <> 'internal' AND ` + membersState("m") + ` <> 'left'`

// figuresLinks are the links in service of members.
var figuresLinks = ` FROM port_links l JOIN ports p ON p.id = l.port_id JOIN members m ON m.id = p.member_id LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id LEFT JOIN switches s ON s.id = sp.switch_id
	LEFT JOIN racks k ON k.id = s.rack_id LEFT JOIN facilities f ON f.id = k.facility_id LEFT JOIN infrastructures i ON i.id = s.infrastructure_id WHERE l.state = 'connected' AND ` + figuresMember

func (a *API) platformFigures(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rs, err := tx.QueryContext(ctx, `SELECT m.kind, count(*) FROM members m WHERE `+figuresMember+` GROUP BY m.kind`)
	kinds, err := collect(rs, err, func(rs *sql.Rows, k *figuresKind) error { return rs.Scan(&k.Kind, &k.Members) })
	if err != nil {
		return err
	}
	slices.SortFunc(kinds, func(x, y figuresKind) int {
		return slices.Index(membersKinds, x.Kind) - slices.Index(membersKinds, y.Kind)
	})
	// Grouped by nothing at all, the same query gives the last line.
	places := func(id, name string) ([]figuresPlace, error) {
		rs, err := tx.QueryContext(ctx, `SELECT `+id+`, `+name+`, count(DISTINCT m.id), count(*), coalesce(sum(coalesce(l.rate_limit_mbps, l.speed_mbps, sp.speed_mbps, 0)), 0)`+figuresLinks+` GROUP BY 1 ORDER BY 1 = 0, 2 COLLATE NOCASE, 1`)
		out, err := collect(rs, err, func(rs *sql.Rows, x *figuresPlace) error {
			x.Speeds = []figuresSpeed{}
			return rs.Scan(&x.ID, &x.Name, &x.Members, &x.Ports, &x.CapacityMbps)
		})
		if err != nil {
			return nil, err
		}
		rs, err = tx.QueryContext(ctx, `SELECT `+id+`, coalesce(l.speed_mbps, sp.speed_mbps, 0), count(*)`+figuresLinks+` GROUP BY 1, 2 ORDER BY 1, 2`)
		_, err = collect(rs, err, func(rs *sql.Rows, x *figuresSpeed) error {
			var place int64
			if err := rs.Scan(&place, &x.SpeedMbps, &x.Ports); err != nil {
				return err
			}
			at := slices.IndexFunc(out, func(p figuresPlace) bool { return p.ID == place })
			out[at].Speeds = append(out[at].Speeds, *x)
			return nil
		})
		return out, err
	}
	facilities, err := places(`coalesce(f.id, 0)`, `coalesce(f.name, '')`)
	if err != nil {
		return err
	}
	infrastructures, err := places(`coalesce(i.id, 0)`, `coalesce(i.name, '')`)
	if err != nil {
		return err
	}
	total, err := places(`0`, `''`)
	if err != nil {
		return err
	}
	if len(total) == 0 {
		total = []figuresPlace{{Speeds: []figuresSpeed{}}}
	}
	rs, err = tx.QueryContext(ctx, `SELECT v.id, v.name, i.name, count(DISTINCT m.id), count(DISTINCT iif(pv.rs_client = 1, m.id, NULL)), count(DISTINCT iif(pv.ipv6_enabled = 1, m.id, NULL))
		FROM port_vlans pv JOIN vlans v ON v.id = pv.vlan_id JOIN infrastructures i ON i.id = v.infrastructure_id JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id
		WHERE v.private = 0 AND EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = 'connected') AND `+figuresMember+` GROUP BY v.id ORDER BY i.is_primary DESC, i.name COLLATE NOCASE, v.name COLLATE network_natural, v.id`)
	vlans, err := collect(rs, err, func(rs *sql.Rows, v *figuresVLAN) error {
		return rs.Scan(&v.ID, &v.Name, &v.Infrastructure, &v.Members, &v.RouteServers, &v.IPv6)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"kinds": kinds, "facilities": facilities, "infrastructures": infrastructures, "total": total[0], "vlans": vlans})
}
