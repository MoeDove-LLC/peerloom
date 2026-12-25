package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/ixf"
)

// platformSflow serves the files that traffic collectors load: who receives a
// copy of their own samples, and which port each MAC address belongs to.
func (a *API) platformSflow(r chi.Router) {
	handle(r, "GET", "/sflow-receivers/pretag.map", func(w http.ResponseWriter, r *http.Request) error {
		list, err := a.sflowTargets(r.Context())
		if err != nil {
			return err
		}
		b, seen := &strings.Builder{}, map[int64]bool{}
		for _, t := range list {
			if seen[t.Port] {
				continue // the tag is per port, however many receivers it has
			}
			seen[t.Port] = true
			for _, mac := range t.MACs.Learned {
				for _, side := range []string{"src", "dst"} {
					fmt.Fprintf(b, "set_tag=%d       %s_mac=%s\n", t.Port, side, mac)
				}
			}
		}
		return platformPlain(w, b.String())
	})
	handle(r, "GET", "/sflow-receivers/receivers.lst", func(w http.ResponseWriter, r *http.Request) error {
		list, err := a.sflowTargets(r.Context())
		if err != nil {
			return err
		}
		b := &strings.Builder{}
		for _, t := range list {
			fmt.Fprintf(b, "id=%d       ip=%s       tag=%[1]d\n", t.Port, net.JoinHostPort(t.IP, strconv.Itoa(t.UDP)))
		}
		return platformPlain(w, b.String())
	})
	handle(r, "GET", "/sflow-receivers.json", func(w http.ResponseWriter, r *http.Request) error {
		list, err := a.sflowTargets(r.Context())
		if err != nil {
			return err
		}
		version, _ := Build()
		return httpx.JSON(w, 200, map[string]any{"receiver_list": list, "timestamp": platformStamp(platformNow()), "ixpmanager_version": version})
	})
	handle(r, "GET", "/sflow-receivers.yaml", func(w http.ResponseWriter, r *http.Request) error {
		list, err := a.sflowTargets(r.Context())
		if err != nil {
			return err
		}
		return platformPlain(w, sflowYAML(list))
	})
	for path, query := range map[string]string{
		"/sflow-db-mapper/learned-macs":    `SELECT v.infrastructure_id, v.tag, l.mac, pv.id FROM learned_macs l JOIN port_vlans pv ON pv.port_id = l.port_id AND pv.vlan_id = l.vlan_id JOIN vlans v ON v.id = l.vlan_id ORDER BY pv.id`,
		"/sflow-db-mapper/configured-macs": `SELECT v.infrastructure_id, v.tag, m.mac, m.port_vlan_id FROM port_macs m JOIN vlans v ON v.id = m.vlan_id ORDER BY m.port_vlan_id`,
	} {
		handle(r, "GET", path, func(w http.ResponseWriter, r *http.Request) error {
			// Keyed by infrastructure, 802.1Q tag and MAC address. Where two
			// ports share an address the newer port wins, as readers expect.
			out := map[int64]map[int64]map[string]int64{}
			type row struct {
				infra, tag, port int64
				mac              string
			}
			rs, err := a.DB.QueryContext(r.Context(), query)
			list, err := collect(rs, err, func(rs *sql.Rows, x *row) error { return rs.Scan(&x.infra, &x.tag, &x.mac, &x.port) })
			if err != nil {
				return err
			}
			for _, x := range list {
				if len(x.mac) != 12 {
					continue
				}
				if out[x.infra] == nil {
					out[x.infra] = map[int64]map[string]int64{}
				}
				if out[x.infra][x.tag] == nil {
					out[x.infra][x.tag] = map[string]int64{}
				}
				out[x.infra][x.tag][x.mac] = x.port
			}
			if len(out) == 0 {
				return httpx.JSON(w, 200, []any{}) // collectors expect a list here
			}
			return httpx.JSON(w, 200, out)
		})
	}
	handle(r, "GET", "/vlan-interface/l2-addresses/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		var known bool
		if err := a.DB.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM port_vlans WHERE id = ?)`, id).Scan(&known); err != nil {
			return err
		}
		if !known {
			return httpx.NotFound("Port VLAN")
		}
		type row struct {
			id  int64
			mac string
		}
		rs, err := a.DB.QueryContext(r.Context(), `SELECT id, mac FROM port_macs WHERE port_vlan_id = ? ORDER BY id`, id)
		list, err := collect(rs, err, func(rs *sql.Rows, x *row) error { return rs.Scan(&x.id, &x.mac) })
		if err != nil {
			return err
		}
		out := map[int64]string{}
		for _, x := range list {
			out[x.id] = x.mac
		}
		return httpx.JSON(w, 200, out)
	})
}

type sflowTarget struct {
	Port int64  `json:"virtualinterfaceid"`
	IP   string `json:"dst_ip"`
	UDP  int    `json:"dst_port"`
	MACs struct {
		Learned    []string `json:"learned"`
		Configured []string `json:"configured"`
	} `json:"macaddresses"`
}

func (a *API) sflowTargets(ctx context.Context) ([]sflowTarget, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT t.port_id, t.ip, t.udp_port,
		(SELECT json_group_array(mac) FROM (SELECT DISTINCT mac FROM learned_macs WHERE port_id = t.port_id AND length(mac) = 12 ORDER BY mac)),
		(SELECT json_group_array(mac) FROM (SELECT DISTINCT m.mac FROM port_macs m JOIN port_vlans pv ON pv.id = m.port_vlan_id WHERE pv.port_id = t.port_id ORDER BY m.mac))
		FROM sflow_targets t ORDER BY t.port_id, t.id`)
	return collect(rs, err, func(rs *sql.Rows, t *sflowTarget) error {
		var learned, configured string
		if err := rs.Scan(&t.Port, &t.IP, &t.UDP, &learned, &configured); err != nil {
			return err
		}
		for _, x := range []struct {
			raw  string
			into *[]string
		}{{learned, &t.MACs.Learned}, {configured, &t.MACs.Configured}} {
			if err := json.Unmarshal([]byte(x.raw), x.into); err != nil {
				return err
			}
			for i, mac := range *x.into {
				(*x.into)[i] = ixf.Colons(mac)
			}
		}
		return nil
	})
}

// sflowYAML writes the same data as the JSON form. Every string is quoted:
// unquoted, some MAC addresses would read as base-60 numbers.
func sflowYAML(list []sflowTarget) string {
	version, _ := Build()
	b := &strings.Builder{}
	b.WriteString("receiver_list:")
	if len(list) == 0 {
		b.WriteString(" []")
	}
	b.WriteByte('\n')
	macs := func(name string, all []string) {
		fmt.Fprintf(b, "      %s:", name)
		if len(all) == 0 {
			b.WriteString(" []")
		}
		b.WriteByte('\n')
		for _, m := range all {
			fmt.Fprintf(b, "        - %q\n", m)
		}
	}
	for _, t := range list {
		fmt.Fprintf(b, "  - virtualinterfaceid: %d\n    dst_ip: %q\n    dst_port: %d\n    macaddresses:\n", t.Port, t.IP, t.UDP)
		macs("learned", t.MACs.Learned)
		macs("configured", t.MACs.Configured)
	}
	fmt.Fprintf(b, "timestamp: %q\nixpmanager_version: %q\n", platformStamp(platformNow()), version)
	return b.String()
}
