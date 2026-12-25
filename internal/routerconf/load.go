package routerconf

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/httpx"
	"peerloom/internal/settings"
)

// Settings are the exchange-wide routing choices, stored as one JSON setting.
type Settings struct {
	MaxLen4      int      `json:"maxLen4"`
	MaxLen6      int      `json:"maxLen6"`
	MaxPrefixes4 int      `json:"maxPrefixes4"`
	MaxPrefixes6 int      `json:"maxPrefixes6"`
	TransitASNs  []uint32 `json:"transitAsns"`
	RTR          []RTR    `json:"rtr"`
	StrictNobody bool     `json:"strictNobody"`
}

func DefaultSettings() Settings {
	return Settings{MaxLen4: 24, MaxLen6: 48, MaxPrefixes4: 250, MaxPrefixes6: 50,
		TransitASNs: []uint32{174, 701, 1299, 2914, 3257, 3320, 3356, 3491, 4134, 5511, 6453, 6461, 6762, 6830, 7018}}
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func rows[T any](ctx context.Context, q querier, scan func(*sql.Rows) (T, error), query string, args ...any) ([]T, error) {
	rs, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []T
	for rs.Next() {
		v, err := scan(rs)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rs.Err()
}

// Load reads one router and its sessions from a single snapshot and renders
// the configuration.
func Load(ctx context.Context, d *sql.DB, box *crypt.Box, handle string, now time.Time) (string, error) {
	text, _, err := load(ctx, d, box, handle, now, nil)
	return text, err
}

// Try is Load with lines of the exchange that nobody has saved yet, or with
// others in the place of those with the same number. data is what they got to
// work with, nil when the router has no place for them.
func Try(ctx context.Context, d *sql.DB, box *crypt.Box, handle string, now time.Time, lines Lines) (text string, data any, err error) {
	return load(ctx, d, box, handle, now, &lines)
}

func load(ctx context.Context, d *sql.DB, box *crypt.Box, handle string, now time.Time, try *Lines) (string, any, error) {
	tx, err := d.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()

	set := DefaultSettings()
	var raw string
	switch err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'routing'`).Scan(&raw); {
	case err == nil:
		if err := json.Unmarshal([]byte(raw), &set); err != nil {
			return "", nil, fmt.Errorf("routing settings: %w", err)
		}
	case !errors.Is(err, sql.ErrNoRows):
		return "", nil, err
	}

	var r Router
	var vlan int64
	var id, address, software string
	var version sql.NullString
	var quarantine bool
	var number int64
	err = tx.QueryRowContext(ctx, `SELECT r.handle, r.vlan_id, v.name, r.kind, r.family, r.asn, r.router_id, r.peering_ip, r.software, r.software_version,
		r.large_communities, r.rpki, r.pass_well_known, r.skip_md5, r.quarantine, r.id, r.name, v.tag, v.config_name FROM routers r JOIN vlans v ON v.id = r.vlan_id WHERE r.handle = ?`, handle).
		Scan(&r.Handle, &vlan, &r.VLAN, &r.Kind, &r.Family, &r.ASN, &id, &address, &software, &version, &r.LargeCommunities, &r.RPKI, &r.PassWellKnown, &r.SkipMD5, &quarantine, &number, &r.Name, &r.VLANTag, &r.VLANConfig)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, httpx.NotFound("Router")
	}
	if err != nil {
		return "", nil, err
	}
	if r.ID, err = netip.ParseAddr(id); err != nil {
		return "", nil, fmt.Errorf("router %s: router id: %w", handle, err)
	}
	if r.Address, err = netip.ParseAddr(address); err != nil {
		return "", nil, fmt.Errorf("router %s: peering address: %w", handle, err)
	}
	if r.BIRD, err = parseVersion(software, version.String); err != nil {
		return "", nil, fmt.Errorf("router %s: %w", handle, err)
	}

	r.VLANID, r.Quarantine = vlan, quarantine
	if r.Own, err = loadLines(ctx, tx, number, vlan, r, try); err != nil {
		return "", nil, err
	}

	need := map[Kind]string{Server: "AND pv.rs_client = 1", AS112: "AND pv.as112_client = 1"}[r.Kind]
	state := "connected"
	if quarantine {
		state = "quarantine"
	}
	type row struct {
		Session
		member        int64
		sealed        sql.NullString
		own, default_ sql.NullInt64
	}
	f := strconv.Itoa(r.Family)
	today, err := settings.Day(ctx, tx, now)
	if err != nil {
		return "", nil, err
	}
	found, err := rows(ctx, tx, func(rs *sql.Rows) (row, error) {
		var x row
		var addr string
		err := rs.Scan(&x.ID, &x.member, &x.ASN, &x.Name, &addr, &x.sealed, &x.own, &x.default_, &x.RSClient, &x.IRR, &x.MoreSpecifics, &x.IsServer)
		if err == nil {
			x.Address, err = netip.ParseAddr(addr)
		}
		return x, err
	}, `SELECT pv.id, m.id, m.asn, m.name, ip.address, pv.ipv`+f+`_md5_enc, pv.ipv`+f+`_max_prefixes, m.max_prefixes_v`+f+`, pv.rs_client, pv.irr_filter, pv.allow_more_specifics,
			EXISTS (SELECT 1 FROM routers o WHERE o.kind = 'server' AND o.asn = m.asn AND o.vlan_id = pv.vlan_id AND o.family = ?2)
		FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id JOIN ip_addresses ip ON ip.id = pv.ipv`+f+`_id
		WHERE pv.vlan_id = ?1 AND pv.ipv`+f+`_enabled = 1 AND m.asn IS NOT NULL AND m.asn <> ?3 AND m.kind <> 'associate' AND m.status <> 'suspended'
			AND (m.joined_on IS NULL OR m.joined_on <= ?4) AND (m.left_on IS NULL OR m.left_on >= ?4)
			AND EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = ?5) `+need+` ORDER BY m.asn, pv.id`, vlan, r.Family, r.ASN, today, state)
	if err != nil {
		return "", nil, err
	}

	siblings := map[uint32][]netip.Addr{}
	type owned struct {
		asn  uint32
		addr string
	}
	all, err := rows(ctx, tx, func(rs *sql.Rows) (o owned, err error) { return o, rs.Scan(&o.asn, &o.addr) }, `SELECT m.asn, ip.address FROM port_vlans pv
		JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id JOIN ip_addresses ip ON ip.id = pv.ipv`+f+`_id WHERE pv.vlan_id = ? AND m.asn IS NOT NULL`, vlan)
	if err != nil {
		return "", nil, err
	}
	for _, o := range all {
		a, err := netip.ParseAddr(o.addr)
		if err != nil {
			return "", nil, err
		}
		siblings[o.asn] = append(siblings[o.asn], a)
	}

	fallback := set.MaxPrefixes4
	if r.Family == 6 {
		fallback = set.MaxPrefixes6
	}
	var sessions []Session
	for _, x := range found {
		s := x.Session
		s.Siblings = siblings[s.ASN]
		s.MaxPrefixes = fallback
		for _, n := range []sql.NullInt64{x.default_, x.own} {
			if n.Int64 > 0 {
				s.MaxPrefixes = int(n.Int64)
			}
		}
		if s.MD5, err = box.Open(fmt.Sprintf("port_vlan:%d:ipv%d_md5", s.ID, r.Family), x.sealed.String); err != nil {
			return "", nil, fmt.Errorf("AS%d session %d MD5 key: %w", s.ASN, s.ID, err)
		}
		if r.Kind != AS112 {
			if err := loadIRR(ctx, tx, &s, x.member, r.Family); err != nil {
				return "", nil, err
			}
		}
		if r.Kind == Server {
			if err := loadRules(ctx, tx, &s, x.member, vlan, r.Family); err != nil {
				return "", nil, err
			}
		}
		sessions = append(sessions, s)
	}
	r.try = try
	g := &gen{r: r, maxLen: set.MaxLen4, bits: 32, p: Policy{MaxLen4: set.MaxLen4, MaxLen6: set.MaxLen6, Transit: set.TransitASNs, RTR: set.RTR, StrictNobody: set.StrictNobody}}
	text, err := g.generate(sessions, now)
	return text, g.seen, err
}

func loadIRR(ctx context.Context, q querier, s *Session, member int64, family int) (err error) {
	if s.Origins, err = rows(ctx, q, func(rs *sql.Rows) (n uint32, err error) { return n, rs.Scan(&n) }, `SELECT asn FROM irr_asns WHERE member_id = ? AND family = ?`, member, family); err != nil {
		return err
	}
	s.Prefixes, err = rows(ctx, q, func(rs *sql.Rows) (netip.Prefix, error) {
		var t string
		if err := rs.Scan(&t); err != nil {
			return netip.Prefix{}, err
		}
		return netip.ParsePrefix(t)
	}, `SELECT prefix FROM irr_prefixes WHERE member_id = ? AND family = ?`, member, family)
	return err
}

func loadRules(ctx context.Context, q querier, s *Session, member, vlan int64, family int) error {
	type stored struct {
		peer               sql.NullInt64
		named              bool
		out, in, advP, rcP sql.NullString
	}
	all, err := rows(ctx, q, func(rs *sql.Rows) (x stored, err error) {
		return x, rs.Scan(&x.peer, &x.named, &x.out, &x.in, &x.advP, &x.rcP)
	},
		`SELECT p.asn, r.peer_id IS NOT NULL, r.advertise, r.receive, r.advertise_prefix, r.receive_prefix FROM rs_rules r LEFT JOIN members p ON p.id = r.peer_id
		WHERE r.member_id = ? AND r.stage = 'live' AND r.enabled = 1 AND (r.vlan_id IS NULL OR r.vlan_id = ?) AND (r.family IS NULL OR r.family = ?) ORDER BY r.position`, member, vlan, family)
	if err != nil {
		return err
	}
	for _, x := range all {
		if x.named && !x.peer.Valid {
			continue // the peer has no ASN; treating it as "everyone" would be wrong
		}
		for _, side := range []struct {
			action, prefix sql.NullString
			into           *[]Rule
		}{{x.out, x.advP, &s.Advertise}, {x.in, x.rcP, &s.Receive}} {
			if !side.action.Valid {
				continue
			}
			rule := Rule{Peer: uint32(x.peer.Int64), Action: Action(side.action.String)}
			if n, ok := strings.CutPrefix(side.action.String, "prepend"); ok {
				rule.Action, rule.Times = Prepend, int(n[0]-'0')
			}
			if side.prefix.Valid {
				if rule.Prefix, err = netip.ParsePrefix(side.prefix.String); err != nil {
					return fmt.Errorf("AS%d route-server rule: %w", s.ASN, err)
				}
			}
			*side.into = append(*side.into, rule)
		}
	}
	return nil
}

func parseVersion(software, version string) (Version, error) {
	major, ok := map[string]int{"bird2": 2, "bird3": 3}[software]
	if !ok {
		return Version{}, &httpx.Error{Status: 422, Code: "unsupported_software", Message: "Configuration can only be generated for BIRD 2.14 or newer"}
	}
	v := Version{Major: major}
	if version == "" {
		if major == 2 {
			v.Minor = 14 // the oldest supported release, whose syntax all later ones read
		}
		return v, nil
	}
	if _, err := fmt.Sscanf(version, "%d.%d", &v.Major, &v.Minor); err != nil || v.Major != major {
		return v, fmt.Errorf("software version %q does not match %s", version, software)
	}
	return v, nil
}
