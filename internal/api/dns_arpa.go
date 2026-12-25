package api

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
)

// dnsRoutes serves the reverse names of the addresses on a VLAN. Name servers
// of exchanges fetch them, so the paths and the names in the answer are fixed.
func (a *API) dnsRoutes(r chi.Router) {
	handle(r, "GET", "/dns/arpa/{vlan}/{protocol}", a.dnsArpa)
	handle(r, "GET", "/dns/arpa/{vlan}/{protocol}/{template}", func(w http.ResponseWriter, r *http.Request) error { return a.templateAnswer(w, r, "dns") })
}

type dnsPointer struct {
	Enabled  bool   `json:"enabled"` // the protocol may be off while the name stays
	Address  string `json:"address"`
	Hostname string `json:"hostname"`
	Number   string `json:"aton"` // decimal for IPv4, 32 hex digits for IPv6
	Arpa     string `json:"arpa"`
}

func (a *API) dnsPointers(r *http.Request) (vlan int64, family int, out []dnsPointer, err error) {
	vlan, _, family, err = a.nagiosVLAN(r)
	if err != nil {
		return
	}
	out, err = dnsNames(r.Context(), a.DB, vlan, family)
	return
}

// dnsNames are the host names of the addresses on a VLAN: for the lines above
// and for the records at Cloudflare, so that both say the same.
func dnsNames(ctx context.Context, q portsQuerier, vlan int64, family int) ([]dnsPointer, error) {
	f := strconv.Itoa(family)
	rs, err := q.QueryContext(ctx, `SELECT pv.ipv`+f+`_enabled, i.address, pv.ipv`+f+`_hostname FROM port_vlans pv JOIN ip_addresses i ON i.id = pv.ipv`+f+`_id
		WHERE pv.vlan_id = ? AND trim(coalesce(pv.ipv`+f+`_hostname, ''), ' .') <> '' ORDER BY i.sort_key`, vlan)
	return collect(rs, err, func(rs *sql.Rows, x *dnsPointer) error {
		if err := rs.Scan(&x.Enabled, &x.Address, &x.Hostname); err != nil {
			return err
		}
		ip, err := netip.ParseAddr(x.Address)
		if err != nil {
			return err
		}
		x.Hostname = strings.TrimRight(strings.TrimSpace(x.Hostname), ".")
		x.Number, x.Arpa = dnsReverse(ip)
		return nil
	})
}

// dnsReverse returns an address as a number and as its name in the reverse tree.
func dnsReverse(ip netip.Addr) (number, name string) {
	if ip.Is4() {
		b := ip.As4()
		return fmt.Sprint(binary.BigEndian.Uint32(b[:])), fmt.Sprintf("%d.%d.%d.%d.in-addr.arpa.", b[3], b[2], b[1], b[0])
	}
	b := ip.As16()
	number = hex.EncodeToString(b[:])
	var out strings.Builder
	for i := len(number) - 1; i >= 0; i-- {
		out.WriteByte(number[i])
		out.WriteByte('.')
	}
	return number, out.String() + "ip6.arpa."
}

func (a *API) dnsArpa(w http.ResponseWriter, r *http.Request) error {
	_, _, list, err := a.dnsPointers(r)
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusOK, list)
}

// dnsZoneName is the name of a host. BIND accepts no other in the reverse tree,
// not even one with an underscore.
var dnsZoneName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

// dnsUsable says whether a host name can stand in a zone.
func dnsUsable(name string) bool { return len(name) <= 253 && dnsZoneName.MatchString(name) }

// dnsRecord is one line of a zone, unless its host name cannot stand in one:
// BIND refuses the whole zone over one line that it cannot read.
type dnsRecord struct {
	dnsPointer
	Usable bool
}

type dnsZoneData struct {
	VLAN      nagiosVLANData
	Family    int
	Generated string
	Serial    int64 // seconds since 1970, for whoever writes a whole zone
	Records   []dnsRecord
}

// dnsArpaZone is what the lines for a zone are made of. The zone file around
// them, with its SOA and NS records, belongs to the name server, or to a template
// of the exchange.
func (a *API) dnsArpaZone(r *http.Request) (any, error) {
	vlan, family, list, err := a.dnsPointers(r)
	if err != nil {
		return nil, err
	}
	d := dnsZoneData{Family: family, Generated: nagiosNow(), Serial: platformNow().Unix(), Records: []dnsRecord{}}
	if d.VLAN, err = a.nagiosVLANData(r, vlan); err != nil {
		return nil, err
	}
	for _, x := range list {
		usable := dnsUsable(x.Hostname)
		x.Hostname = nagiosText(x.Hostname) // one line, for templates that do not ask whether it is usable
		d.Records = append(d.Records, dnsRecord{x, usable})
	}
	return d, nil
}
