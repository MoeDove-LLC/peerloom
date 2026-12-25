package api

import (
	"context"
	"database/sql"
	"encoding/json"
)

// ConsoleServer gives access to serial ports when the network is down.
type ConsoleServer struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Hostname    string `json:"hostname"`
	VendorID    int64  `json:"vendorId"`
	Vendor      string `json:"vendor"` // read only
	RackID      int64  `json:"rackId"`
	Rack        string `json:"rack"`     // read only
	Facility    string `json:"facility"` // read only
	Model       string `json:"model"`
	Serial      string `json:"serial"`
	Active      bool   `json:"active"`
	Notes       string `json:"notes"`
	Connections int    `json:"connections"` // read only
	Version     int64  `json:"version"`     // see fresh
}

var networkConsoleServers = networkResource[ConsoleServer]{
	path: "/console-servers", entity: "console_server",
	from: `SELECT t.id, t.name, coalesce(t.hostname,''), t.vendor_id, v.name, t.rack_id, r.name, f.name, coalesce(t.model,''), coalesce(t.serial,''), t.active, coalesce(t.notes,''),
		(SELECT count(*) FROM console_connections WHERE console_server_id = t.id) AS connections, t.version
		FROM console_servers t JOIN vendors v ON v.id = t.vendor_id JOIN racks r ON r.id = t.rack_id JOIN facilities f ON f.id = r.facility_id`,
	sorts:  map[string]string{"name": "t.name COLLATE network_natural", "facility": "f.name COLLATE NOCASE, r.name COLLATE network_natural", "connections": "connections"},
	sort:   "name",
	search: `t.name LIKE ?1 ESCAPE '\' OR t.hostname LIKE ?1 ESCAPE '\' OR f.name LIKE ?1 ESCAPE '\'`,
	filter: map[string]string{"rack": "t.rack_id = ?"},
	scan: func(rs *sql.Rows, s *ConsoleServer) error {
		return rs.Scan(&s.ID, &s.Name, &s.Hostname, &s.VendorID, &s.Vendor, &s.RackID, &s.Rack, &s.Facility, &s.Model, &s.Serial, &s.Active, &s.Notes, &s.Connections, &s.Version)
	},
	check: func(ctx context.Context, tx *sql.Tx, s *ConsoleServer, c check) error {
		c.line("name", &s.Name, true, 255)
		networkHostname(c, "hostname", &s.Hostname, true)
		c.line("model", &s.Model, false, 255)
		c.line("serial", &s.Serial, false, 255)
		c.text("notes", &s.Notes, false, 65535)
		if err := networkExists(ctx, tx, c, "vendorId", "vendors", s.VendorID); err != nil {
			return err
		}
		return networkExists(ctx, tx, c, "rackId", "racks", s.RackID)
	},
	save: func(ctx context.Context, tx *sql.Tx, id any, s *ConsoleServer) (out int64, err error) {
		err = tx.QueryRowContext(ctx, `INSERT INTO console_servers (id, name, hostname, vendor_id, rack_id, model, serial, active, notes) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9)
			ON CONFLICT (id) DO UPDATE SET name=?2, hostname=?3, vendor_id=?4, rack_id=?5, model=?6, serial=?7, active=?8, notes=?9 RETURNING id`,
			id, s.Name, s.Hostname, s.VendorID, s.RackID, s.Model, s.Serial, s.Active, s.Notes).Scan(&out)
		return out, taken(err, "console_servers.name", "name")
	},
	// The interface says how many connections go with the server, and the
	// audit entry of the server keeps the number.
	remove: []string{`DELETE FROM console_connections WHERE console_server_id = ?`, `DELETE FROM console_servers WHERE id = ?`},
	label:  func(s ConsoleServer) (string, int64) { return s.Name, 0 }, version: func(s *ConsoleServer) *int64 { return &s.Version },
}

// ConsoleConnection is one serial line to a member's equipment.
type ConsoleConnection struct {
	ID          int64      `json:"id"`
	ServerID    int64      `json:"serverId"`
	Server      string     `json:"server"` // read only
	MemberID    int64      `json:"memberId"`
	Member      string     `json:"member"` // read only
	Port        string     `json:"port"`
	Description string     `json:"description"`
	Line        SerialLine `json:"line"`
	Notes       string     `json:"notes"`
	Version     int64      `json:"version"` // see fresh
}

// SerialLine holds the settings of a serial port. Zero values are unknown.
type SerialLine struct {
	Autobaud    bool   `json:"autobaud"` // the others are empty when set
	Speed       int    `json:"speed,omitempty"`
	Parity      string `json:"parity,omitempty"`
	StopBits    int    `json:"stopBits,omitempty"`
	FlowControl string `json:"flowControl,omitempty"`
}

var networkConsoleConnections = networkResource[ConsoleConnection]{
	path: "/console-connections", entity: "console_connection",
	from: `SELECT t.id, t.console_server_id, s.name, t.member_id, m.display_name, t.port, t.description, t.serial_settings, coalesce(t.notes,''), t.version
		FROM console_connections t JOIN console_servers s ON s.id = t.console_server_id JOIN members m ON m.id = t.member_id`,
	sorts:  map[string]string{"port": "s.name COLLATE network_natural, t.port COLLATE network_natural", "member": "m.display_name COLLATE NOCASE, t.port COLLATE network_natural"},
	sort:   "port",
	search: `s.name LIKE ?1 ESCAPE '\' OR m.display_name LIKE ?1 ESCAPE '\' OR t.port LIKE ?1 ESCAPE '\' OR t.description LIKE ?1 ESCAPE '\'`,
	filter: map[string]string{"server": "t.console_server_id = ?", "member": "t.member_id = ?"},
	scan: func(rs *sql.Rows, c *ConsoleConnection) error {
		var line []byte
		if err := rs.Scan(&c.ID, &c.ServerID, &c.Server, &c.MemberID, &c.Member, &c.Port, &c.Description, &line, &c.Notes, &c.Version); err != nil {
			return err
		}
		return json.Unmarshal(line, &c.Line)
	},
	check: func(ctx context.Context, tx *sql.Tx, v *ConsoleConnection, c check) error {
		c.line("port", &v.Port, true, 255)
		c.line("description", &v.Description, true, 255)
		c.text("notes", &v.Notes, false, 65535)
		l := &v.Line
		if l.Autobaud {
			*l = SerialLine{Autobaud: true}
		}
		switch l.Speed {
		case 0, 300, 600, 1200, 2400, 4800, 9600, 14400, 19200, 28800, 38400, 57600, 115200, 230400:
		default:
			c["speed"] = "choice"
		}
		if l.StopBits < 0 || l.StopBits > 2 {
			c["stopBits"] = "choice"
		}
		networkOneOf(c, "parity", l.Parity, false, "none", "even", "odd")
		networkOneOf(c, "flowControl", l.FlowControl, false, "none", "rtscts", "xonxoff")
		if err := networkExists(ctx, tx, c, "serverId", "console_servers", v.ServerID); err != nil {
			return err
		}
		return networkExists(ctx, tx, c, "memberId", "members", v.MemberID)
	},
	save: func(ctx context.Context, tx *sql.Tx, id any, v *ConsoleConnection) (out int64, err error) {
		line, err := json.Marshal(v.Line)
		if err != nil {
			return 0, err
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO console_connections (id, console_server_id, member_id, port, description, serial_settings, notes) VALUES (?1,?2,?3,?4,?5,?6,?7)
			ON CONFLICT (id) DO UPDATE SET console_server_id=?2, member_id=?3, port=?4, description=?5, serial_settings=?6, notes=?7 RETURNING id`,
			id, v.ServerID, v.MemberID, v.Port, v.Description, string(line), v.Notes).Scan(&out)
		return out, taken(err, "console_connections.console_server_id, console_connections.port", "port")
	},
	remove: []string{`DELETE FROM console_connections WHERE id = ?`},
	label:  func(c ConsoleConnection) (string, int64) { return c.Server + " " + c.Port, c.MemberID }, version: func(c *ConsoleConnection) *int64 { return &c.Version },
}

// Equipment belongs to a member and stands in one of our racks.
type Equipment struct {
	ID          int64  `json:"id"`
	MemberID    int64  `json:"memberId"`
	Member      string `json:"member"` // read only
	RackID      int64  `json:"rackId"`
	Rack        string `json:"rack"`     // read only
	Facility    string `json:"facility"` // read only
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     int64  `json:"version"` // see fresh
}

var networkEquipment = networkResource[Equipment]{
	path: "/equipment", entity: "equipment",
	from: `SELECT t.id, t.member_id, m.display_name, t.rack_id, r.name, f.name, t.name, coalesce(t.description,''), t.version
		FROM equipment t JOIN members m ON m.id = t.member_id JOIN racks r ON r.id = t.rack_id JOIN facilities f ON f.id = r.facility_id`,
	sorts:  map[string]string{"name": "t.name COLLATE network_natural", "member": "m.display_name COLLATE NOCASE, t.name", "rack": "f.name COLLATE NOCASE, r.name COLLATE network_natural"},
	sort:   "name",
	search: `t.name LIKE ?1 ESCAPE '\' OR t.description LIKE ?1 ESCAPE '\' OR m.display_name LIKE ?1 ESCAPE '\' OR r.name LIKE ?1 ESCAPE '\'`,
	filter: map[string]string{"rack": "t.rack_id = ?", "member": "t.member_id = ?"},
	scan: func(rs *sql.Rows, e *Equipment) error {
		return rs.Scan(&e.ID, &e.MemberID, &e.Member, &e.RackID, &e.Rack, &e.Facility, &e.Name, &e.Description, &e.Version)
	},
	check: func(ctx context.Context, tx *sql.Tx, e *Equipment, c check) error {
		c.line("name", &e.Name, true, 255)
		c.line("description", &e.Description, false, 255)
		if err := networkExists(ctx, tx, c, "memberId", "members", e.MemberID); err != nil {
			return err
		}
		return networkExists(ctx, tx, c, "rackId", "racks", e.RackID)
	},
	save: func(ctx context.Context, tx *sql.Tx, id any, e *Equipment) (out int64, err error) {
		err = tx.QueryRowContext(ctx, `INSERT INTO equipment (id, member_id, rack_id, name, description) VALUES (?1,?2,?3,?4,?5) ON CONFLICT (id) DO UPDATE SET member_id=?2, rack_id=?3, name=?4, description=?5 RETURNING id`,
			id, e.MemberID, e.RackID, e.Name, e.Description).Scan(&out)
		return out, err
	},
	remove: []string{`DELETE FROM equipment WHERE id = ?`},
	label:  func(e Equipment) (string, int64) { return e.Name, e.MemberID }, version: func(e *Equipment) *int64 { return &e.Version },
}
