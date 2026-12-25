package api

import (
	"context"
	"database/sql"
)

// ResoldMember is what the people of a reseller see of a member that connects
// through it: who it is, whether it is in service, and how much is connected.
// Its contacts are in the directory; everything else stays with the exchange.
type ResoldMember struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	ShortName    string `json:"shortName"`
	Listed       bool   `json:"listed"` // whether the directory has a page about it
	ASN          *int64 `json:"asn"`
	State        string `json:"state"`
	Status       string `json:"status"`
	JoinedOn     string `json:"joinedOn"`
	LeftOn       string `json:"leftOn"`
	Ports        int    `json:"ports"` // in service
	CapacityMbps int64  `json:"capacityMbps"`
}

// membersResold lists who connects through a member, or returns nil for a
// member that is no reseller. Whoever has left is left out.
func membersResold(ctx context.Context, q membersQuerier, reseller int64) ([]ResoldMember, error) {
	var sells bool
	if err := q.QueryRowContext(ctx, `SELECT is_reseller FROM members WHERE id = ?`, reseller).Scan(&sells); err != nil || !sells {
		return nil, err
	}
	rs, err := q.QueryContext(ctx, `SELECT m.id, m.name, m.short_name, `+membersListed+`, m.asn, `+membersState("m")+`, m.status, coalesce(m.joined_on,''), coalesce(m.left_on,''),
			(SELECT count(*) FROM ports p WHERE p.member_id = m.id AND EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = 'connected')), `+membersCapacity+`
		FROM members m WHERE m.reseller_id = ? AND `+membersState("m")+` <> 'left' ORDER BY m.name COLLATE NOCASE, m.id`, reseller)
	return collect(rs, err, func(rs *sql.Rows, m *ResoldMember) error {
		return rs.Scan(&m.ID, &m.Name, &m.ShortName, &m.Listed, &m.ASN, &m.State, &m.Status, &m.JoinedOn, &m.LeftOn, &m.Ports, &m.CapacityMbps)
	})
}
