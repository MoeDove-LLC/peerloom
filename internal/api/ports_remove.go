package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"peerloom/internal/httpx"
)

// PortRemoval lists everything that goes when a port or a link is deleted.
type PortRemoval struct {
	Ports     []Blocker `json:"ports"` // ports deleted with it
	Links     []string  `json:"links"` // switch ports that become free
	Addresses []string  `json:"addresses"`
	VLANs     []string  `json:"vlans"`
	MACs      int       `json:"macs"`
	Learned   int       `json:"learnedMacs"`
	Sflow     int       `json:"sflowTargets"`
	Related   *Blocker  `json:"related"` // the other half of a reseller handover
}

func (out *PortRemoval) add(p *Port) {
	out.Ports = append(out.Ports, Blocker{"port", p.ID, portsLabel(p)})
	out.Sflow += len(p.Sflow)
	for _, v := range p.VLANs {
		out.VLANs = append(out.VLANs, v.VLAN)
		out.MACs += len(v.MACs)
		out.Learned += len(v.Learned)
		for _, addr := range []string{v.IPv4.Address, v.IPv6.Address} {
			if addr != "" {
				out.Addresses = append(out.Addresses, addr)
			}
		}
	}
}

// portsHandoverRemoval lists what goes when the link of a resold member is no
// longer handed to its reseller, see portsPutFanout.
func portsHandoverRemoval(ctx context.Context, tx *sql.Tx, l PortLink) (PortRemoval, error) {
	out := PortRemoval{Ports: []Blocker{}, Links: []string{}, Addresses: []string{}, VLANs: []string{}}
	if l.fanoutPort == nil {
		return out, nil
	}
	p, err := portsLoad(ctx, tx, *l.fanoutPort)
	if err != nil {
		return out, err
	}
	out.Related, out.Links = &Blocker{"port", p.ID, portsLabel(&p)}, append(out.Links, l.Fanout)
	if len(p.Links) == 1 {
		out.add(&p)
	}
	return out, nil
}

// portsRemove deletes the given links of one port, or the whole port when links
// is nil. A link handed to a reseller has a partner on another port; related
// says whether that goes too.
func portsRemove(ctx context.Context, tx *sql.Tx, p *Port, links []PortLink, related bool) (PortRemoval, error) {
	out := PortRemoval{Ports: []Blocker{}, Links: []string{}, Addresses: []string{}, VLANs: []string{}}
	if p.CoreBundle != nil {
		return out, portsRefuse("core_port", "This port is one side of a core link. Change it there", *p.CoreBundle)
	}
	whole := links == nil
	if whole {
		links = p.Links
		out.add(p)
	}
	role := func(id *int64, role string) error {
		_, err := tx.ExecContext(ctx, `UPDATE switch_ports SET role = ? WHERE id = ?`, role, id)
		return err
	}
	for _, l := range links {
		if l.Name != "" {
			out.Links = append(out.Links, l.Switch+" "+l.Name)
		}
		partner := l.fanoutPort // set on the member's side
		if partner == nil {
			partner = l.FanoutFor // set on the reseller's side
		}
		if partner != nil {
			other, err := portsLoad(ctx, tx, *partner)
			if err != nil {
				return out, err
			}
			out.Related = &Blocker{"port", other.ID, portsLabel(&other)}
			i := slices.IndexFunc(other.Links, func(x PortLink) bool {
				return (l.fanoutLink != nil && x.ID == *l.fanoutLink) || (x.fanoutLink != nil && *x.fanoutLink == l.ID)
			})
			if i < 0 {
				return out, errors.New("ports: the other half of a fanout link is missing")
			}
			half := other.Links[i]
			switch {
			case related:
				out.Links = append(out.Links, half.Switch+" "+half.Name)
				if len(other.Links) == 1 {
					out.add(&other)
					if err := portsLog(ctx, tx, "delete", &other, nil, nil); err != nil {
						return out, err
					}
					if _, err := tx.ExecContext(ctx, `DELETE FROM ports WHERE id = ?`, other.ID); err != nil {
						return out, err
					}
				} else {
					if _, err := tx.ExecContext(ctx, `DELETE FROM port_links WHERE id = ?`, half.ID); err != nil {
						return out, err
					}
					left, err := portsLoad(ctx, tx, other.ID)
					if err != nil {
						return out, err
					}
					if err := portsLog(ctx, tx, "update", &other, &left, nil); err != nil {
						return out, err
					}
				}
				if half.role == "fanout" {
					if err := role(half.SwitchPortID, "unset"); err != nil {
						return out, err
					}
				}
			case l.fanoutPort != nil:
				// The reseller keeps the link and can now use it as its own.
				if err := role(half.SwitchPortID, "peering"); err != nil {
					return out, err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM port_links WHERE id = ?`, l.ID); err != nil {
			return out, err
		}
		if l.role == "fanout" {
			if err := role(l.SwitchPortID, "unset"); err != nil {
				return out, err
			}
		}
	}
	if whole {
		_, err := tx.ExecContext(ctx, `DELETE FROM ports WHERE id = ?`, p.ID)
		return out, err
	}
	return out, portsSettleLAG(ctx, tx, p.ID, &portsProblems{check: check{}})
}

// portsRemoval answers what deleting the port, or one link of it, would do, or
// with handover=1 what clearing the handover port of that link would do.
func (a *API) portsRemoval(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out PortRemoval
	err = a.portsTry(ctx, true, func(tx *sql.Tx) error {
		p, links, err := portsPick(ctx, tx, id, portsInt(r, "link"))
		if err != nil {
			return err
		}
		if len(links) == 1 && r.URL.Query().Get("handover") == "1" {
			out, err = portsHandoverRemoval(ctx, tx, links[0])
			return err
		}
		out, err = portsRemove(ctx, tx, &p, links, r.URL.Query().Get("related") == "1")
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func portsPick(ctx context.Context, tx *sql.Tx, port, link int64) (Port, []PortLink, error) {
	p, err := portsLoad(ctx, tx, port)
	if err != nil || link == 0 {
		return p, nil, err
	}
	i := slices.IndexFunc(p.Links, func(l PortLink) bool { return l.ID == link })
	if i < 0 {
		return p, nil, httpx.NotFound("Link")
	}
	return p, p.Links[i : i+1], nil
}

func (a *API) portsDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		p, err := portsLoad(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := portsRemove(ctx, tx, &p, nil, r.URL.Query().Get("related") == "1"); err != nil {
			return err
		}
		return portsLog(ctx, tx, "delete", &p, nil, nil)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *API) portsDeleteLink(w http.ResponseWriter, r *http.Request) error {
	sub, err := portsParam(r, "sub")
	if err != nil {
		return err
	}
	return a.portsChange(w, r, false, func(tx *sql.Tx, before *Port) (map[string]any, error) {
		i := slices.IndexFunc(before.Links, func(l PortLink) bool { return l.ID == sub })
		if i < 0 {
			return nil, httpx.NotFound("Link")
		}
		_, err := portsRemove(r.Context(), tx, before, before.Links[i:i+1], r.URL.Query().Get("related") == "1")
		return nil, err
	})
}
