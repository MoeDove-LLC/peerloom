package api

import (
	"context"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
	"peerloom/internal/traffic"
)

// Functions that an exchange can close to its members and to visitors.
// Operators always have them. closed is the one place that decides: addresses
// ask it through needs, and the interface leaves out of the menu what it names,
// so nothing is offered that would be refused afterwards.
const (
	fnRules          = "rules"          // the page with the member's own route-server rules
	fnEditRules      = "editRules"      // changing them
	fnFilteredRoutes = "filteredRoutes" // its routes that the route servers keep back
	fnLookingGlass   = "lookingGlass"
	fnPeeringManager = "peeringManager"
	fnPeeringMatrix  = "peeringMatrix"
	fnDocuments      = "documents"
	fnTraffic        = "traffic" // graphs of the exchange; a member always sees its own
	fnAppPasswords   = "appPasswords"
	fnLogos          = "logos" // off at first
	fnAtlas          = "atlas" // the paths measured from and to the member; off at first
	fnMap            = "map"   // switches and core links with their traffic
	fnPairs          = "pairs" // traffic between members; not in anybody's menu until there is any
)

// closed names the functions the reader does not have. For a visitor these are
// only those that signing in would not open either.
func (a *API) closed(ctx context.Context, p *identity.Principal) ([]string, error) {
	out := []string{}
	// Only operators have application passwords, so this one can be missing for them.
	var signIn struct{ AppPasswords bool }
	if err := settings.Read(ctx, a.DB, "security", &signIn); err != nil {
		return nil, err
	}
	if !signIn.AppPasswords {
		out = append(out, fnAppPasswords)
	}
	if !a.flowsHave(ctx) { // nothing to show is no matter of rights
		out = append(out, fnPairs)
	}
	if p != nil && p.Role == identity.Operator {
		return out, nil
	}
	add := func(name string, closed bool) {
		if closed {
			out = append(out, name)
		}
	}
	routing, err := routingLoadSettings(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	if routing.MemberRules == "nobody" {
		// Rules that the exchange set for the member stay visible to it.
		live := false
		if p != nil {
			if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM rs_rules WHERE member_id = ? AND stage = 'live')`, p.MemberID).Scan(&live); err != nil {
				return nil, err
			}
		}
		add(fnRules, !live)
		add(fnEditRules, true)
	}
	add(fnFilteredRoutes, !routing.FilteredRoutes)
	add(fnLookingGlass, !routing.LookingGlass)
	peering, err := peeringLoadSettings(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	add(fnPeeringManager, !peering.Manager)
	var documents struct{ Open bool }
	if err := settings.Read(ctx, a.DB, "documents", &documents); err != nil {
		return nil, err
	}
	add(fnDocuments, !documents.Open)
	logos, err := logoSettings(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	add(fnLogos, !logos.Logos)
	var audience trafficAudience
	if err := settings.Read(ctx, a.DB, "traffic", &audience); err != nil {
		return nil, err
	}
	var paths struct{ MembersSee bool }
	if err := settings.Read(ctx, a.DB, "atlas", &paths); err != nil {
		return nil, err
	}
	add(fnAtlas, !paths.MembersSee)
	// Somebody who has yet to sign in could be anybody but an operator.
	reader := p
	if reader == nil {
		reader = &identity.Principal{Role: identity.Manager}
	}
	add(fnPeeringMatrix, peeringMatrixOpen(reader, peering) != nil)
	add(fnTraffic, !slices.ContainsFunc([]traffic.Kind{traffic.Exchange, traffic.Infrastructure, traffic.Facility, traffic.VLAN, traffic.Switch, traffic.CoreA, traffic.Member}, func(k traffic.Kind) bool { return audience.open(reader, k) }))
	add(fnMap, !audience.open(reader, traffic.CoreA))
	return out, nil
}

var errFunctionOff = &httpx.Error{Status: 403, Code: "function_off", Message: "The exchange has switched this function off"}

func (a *API) has(ctx context.Context, p *identity.Principal, function string) (bool, error) {
	closed, err := a.closed(ctx, p)
	return !slices.Contains(closed, function), err
}

// needs refuses requests of readers who do not have a function.
func (a *API) needs(function string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
			if ok, err := a.has(r.Context(), platformUser(r), function); err != nil {
				return err
			} else if !ok {
				return errFunctionOff
			}
			next.ServeHTTP(w, r)
			return nil
		})
	}
}

func (a *API) functionRoutes(public chi.Router) {
	handle(public, "GET", "/functions", func(w http.ResponseWriter, r *http.Request) error {
		p, members := platformUser(r), []string{}
		closed, err := a.closed(r.Context(), p)
		if err == nil && p != nil && p.Role == identity.Operator {
			// Operators keep the page, which then says that members do not have it.
			members, err = a.closed(r.Context(), &identity.Principal{Role: identity.Manager})
		}
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, map[string]any{"closed": closed, "closedToMembers": members})
	})
}
