package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/irr"
	"peerloom/internal/routerconf"
)

type routingRTR struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// routingSettings joins the two stored settings that shape routing: "routing",
// read by routerconf, and "irr", read by the irr package.
type routingSettings struct {
	MaxLen4         int          `json:"maxLen4"`
	MaxLen6         int          `json:"maxLen6"`
	MaxPrefixes4    int          `json:"maxPrefixes4"`
	MaxPrefixes6    int          `json:"maxPrefixes6"`
	TransitASNs     []int64      `json:"transitAsns"`
	RTR             []routingRTR `json:"rtr"`
	StrictNobody    bool         `json:"strictNobody"`
	DefaultSourceID int64        `json:"defaultSourceId"`
	RefreshHours    int          `json:"refreshHours"`
	routingAccess
	Version int64 `json:"version"` // see fresh
}

// routingAccess says what members may do themselves. Only the pages here read
// it, not routerconf. See functions.go.
type routingAccess struct {
	MemberRules    string `json:"memberRules"`    // who sets route-server rules for a member: "managers" of its own, or "nobody" but operators
	FilteredRoutes bool   `json:"filteredRoutes"` // members see their routes that the route servers keep back
	LookingGlass   bool   `json:"lookingGlass"`   // open to members and visitors, as far as the router allows
}

func routingLoadSettings(ctx context.Context, q routingQuerier) (routingSettings, error) {
	d := struct {
		routerconf.Settings
		routingAccess
	}{routerconf.DefaultSettings(), routingAccess{"managers", true, true}}
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'routing'`).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &d)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return routingSettings{}, fmt.Errorf("routing settings: %w", err)
	}
	s := routingSettings{MaxLen4: d.MaxLen4, MaxLen6: d.MaxLen6, MaxPrefixes4: d.MaxPrefixes4, MaxPrefixes6: d.MaxPrefixes6, StrictNobody: d.StrictNobody, TransitASNs: []int64{}, RTR: []routingRTR{}, routingAccess: d.routingAccess}
	for _, n := range d.TransitASNs {
		s.TransitASNs = append(s.TransitASNs, int64(n))
	}
	for _, x := range d.RTR {
		s.RTR = append(s.RTR, routingRTR{x.Host, x.Port})
	}
	i, err := irr.LoadSettings(ctx, q)
	if err != nil {
		return s, err
	}
	s.DefaultSourceID, s.RefreshHours = i.DefaultSourceID, i.RefreshHours
	s.Version, err = settingVersion(ctx, q, "routing", "irr")
	return s, err
}

func (s *routingSettings) validate(c check) {
	within := func(field string, v, low, high int) {
		if v < low || v > high {
			c[field] = "range"
		}
	}
	within("maxLen4", s.MaxLen4, 8, 32)
	within("maxLen6", s.MaxLen6, 16, 128)
	within("maxPrefixes4", s.MaxPrefixes4, 1, 10_000_000)
	within("maxPrefixes6", s.MaxPrefixes6, 1, 10_000_000)
	within("refreshHours", s.RefreshHours, 1, 168)
	routingOneOf(c, "memberRules", s.MemberRules, "managers", "nobody")
	if len(s.TransitASNs) > 200 {
		c["transitAsns"] = "too_long"
	}
	seen := map[int64]bool{}
	list := []int64{}
	for _, n := range s.TransitASNs {
		if n < 1 || n > 4294967295 {
			c["transitAsns"] = "asn"
		}
		if !seen[n] {
			seen[n] = true
			list = append(list, n)
		}
	}
	s.TransitASNs = list
	if len(s.RTR) > 4 {
		c["rtr"] = "too_long"
	}
	if s.RTR == nil {
		s.RTR = []routingRTR{}
	}
	for i := range s.RTR {
		at := fmt.Sprintf("rtr.%d.", i)
		host, ok := irr.CleanHost(s.RTR[i].Host)
		if s.RTR[i].Host = host; host == "" {
			c[at+"host"] = "required"
		} else if !ok {
			c[at+"host"] = "host"
		}
		within(at+"port", s.RTR[i].Port, 1, 65535)
	}
}

func (a *API) routingSettingsRoutes(r chi.Router) {
	handle(r, "GET", "/routing/settings", func(w http.ResponseWriter, r *http.Request) error {
		s, err := routingLoadSettings(r.Context(), a.DB)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, s)
	})
	handle(r, "PUT", "/routing/settings", func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		known, err := routingLoadSettings(ctx, a.DB)
		if err != nil {
			return err
		}
		in := routingSettings{routingAccess: known.routingAccess} // scripts from before these existed do not close them
		if err := httpx.Decode(w, r, &in); err != nil {
			return err
		}
		c := check{}
		in.validate(c)
		err = a.tx(ctx, func(tx *sql.Tx) error {
			old, err := routingLoadSettings(ctx, tx)
			if err != nil {
				return err
			}
			if err := freshSetting(ctx, tx, in.Version, old, "routing", "irr"); err != nil {
				return err
			}
			if len(in.RTR) == 0 {
				// Without a validator no config of these routers can be generated.
				var used bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM routers WHERE rpki = 1)`).Scan(&used); err != nil {
					return err
				}
				if used {
					c["rtr"] = "rtr_in_use"
				}
			}
			if in.DefaultSourceID != 0 {
				var found bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM irr_sources WHERE id = ?)`, in.DefaultSourceID).Scan(&found); err != nil {
					return err
				}
				if !found {
					c["defaultSourceId"] = "missing"
				}
			}
			if err := c.err(); err != nil {
				return err
			}
			for key, v := range map[string]any{
				"routing": map[string]any{"maxLen4": in.MaxLen4, "maxLen6": in.MaxLen6, "maxPrefixes4": in.MaxPrefixes4, "maxPrefixes6": in.MaxPrefixes6, "transitAsns": in.TransitASNs, "rtr": in.RTR, "strictNobody": in.StrictNobody,
					"memberRules": in.MemberRules, "filteredRoutes": in.FilteredRoutes, "lookingGlass": in.LookingGlass},
				"irr": irr.Settings{DefaultSourceID: in.DefaultSourceID, RefreshHours: in.RefreshHours},
			} {
				b, err := json.Marshal(v)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_by) VALUES (?1, ?2, ?3) ON CONFLICT (key) DO UPDATE SET value = ?2, updated_by = ?3, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE value IS NOT ?2`, key, string(b), identity.From(ctx).UserID); err != nil {
					return err
				}
			}
			if in.Version, err = settingVersion(ctx, tx, "routing", "irr"); err != nil {
				return err
			}
			return audit(ctx, tx, "update", "routing_settings", 0, 0, "Routing", old, in)
		})
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, in)
	})
}

// routingRulePrefix checks a prefix for a route-server rule. One prefix with
// host bits set would make BIRD refuse the config of every member.
func routingRulePrefix(c check, field string, v **string, family *int, set routingSettings) {
	if *v == nil {
		return
	}
	s := **v
	if c.text(field, &s, false, 64); s == "" || c[field] != "" {
		*v = nil
		return
	}
	if family == nil {
		c[field] = "needs_family"
		return
	}
	p, err := netip.ParsePrefix(s)
	limit := set.MaxLen4
	if *family == 6 {
		limit = set.MaxLen6
	}
	switch {
	case err != nil || p.Addr().Is4In6() || p.Bits() == 0:
		c[field] = "prefix"
	case p.Addr().Is4() != (*family == 4):
		c[field] = "family"
	case p != p.Masked():
		c[field] = "host_bits"
	case p.Bits() > limit:
		c[field] = "too_specific"
	default:
		s = p.String()
		*v = &s
	}
}
