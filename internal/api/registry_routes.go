package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/jobs"
	"peerloom/internal/registry"
	"peerloom/internal/settings"
)

// registryRoutes registers the objects for the RIPE database and other
// registries, the comparison with other exchanges, and lookups that ask others.
func (a *API) registryRoutes(operator, viewer, public chi.Router) {
	handle(operator, "GET", "/registry-objects", a.registryList)
	handle(operator, "POST", "/registry-objects", func(w http.ResponseWriter, r *http.Request) error { return a.registrySave(w, r, 0) })
	handle(operator, "GET", "/registry-objects/existing", a.registryExisting)
	handle(operator, "GET", "/registry-objects/{id}", a.registryShow)
	handle(operator, "PUT", "/registry-objects/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.registrySave(w, r, id)
	})
	handle(operator, "DELETE", "/registry-objects/{id}", a.registryDelete)
	handle(operator, "GET", "/registry-objects/{id}/registry", a.registryCompare)
	handle(operator, "POST", "/registry-objects/{id}/send", a.registrySend)

	a.registryComparison(operator)

	handle(operator, "GET", "/as-names/list", a.registryNamesInfo)
	handle(viewer, "GET", "/as-names", a.registryNames)
	handle(viewer, "GET", "/lookup/whois", a.registryWhois)
	// Scripts may send an API key here instead of signing in.
	v4 := public.With(a.ID.LoadKey, identity.Require(identity.Viewer))
	handle(v4, "GET", "/v4/aut-num/{asn}", a.registryNumberV4)
	handle(v4, "GET", "/v4/prefix-whois/{prefix}", a.registryWhoisV4)
	handle(v4, "GET", "/v4/prefix-whois/{prefix}/{mask}", a.registryWhoisV4)
}

func (a *API) registry() *registry.Service {
	return &registry.Service{DB: a.DB, Box: a.Box, Post: a.post(), HTTP: a.Registry, Now: a.peopleNow}
}

// registryLookups is the "lookup" section of the settings.
type registryLookups struct {
	Names     bool
	NamesURL  string
	Contact   string
	Whois     bool
	WhoisHost string
	WhoisPort int
}

func registryLoadLookups(ctx context.Context, q settings.Queryer) (s registryLookups, err error) {
	return s, settings.Read(ctx, q, "lookup", &s)
}

// RegistryJobs send what goes out by itself and keep the names of AS numbers
// current.
func (a *API) RegistryJobs() []jobs.Job {
	return []jobs.Job{
		{Name: "registry-objects", When: jobs.Daily(5, 10), Timeout: 20 * time.Minute, Run: func(ctx context.Context) (string, error) {
			d, err := a.registry().RunDaily(ctx)
			if err != nil {
				return "", err
			}
			if names := append(d.Held, d.Failed...); len(names) > 0 {
				list := strings.Join(names, ", ")
				err = jobs.Fail("registry_open", fmt.Errorf("not sent to the registry: %s", list), list, "held", len(d.Held), "failed", len(d.Failed))
			}
			return jobs.Say("registry_sent", "sent", d.Sent, "unchanged", d.Unchanged, "off", d.Off), err
		}},
		{Name: "as-names", When: jobs.Every(7 * 24 * time.Hour), Timeout: 5 * time.Minute, Run: func(ctx context.Context) (string, error) {
			set, err := registryLoadLookups(ctx, a.DB)
			if err != nil || !set.Names {
				return jobs.Say("as_names_off"), err
			}
			list, skipped, err := a.registry().FetchNames(ctx, set.NamesURL, set.Contact)
			if err != nil {
				return "", jobs.Fail("as_names_unread", err, err.Error())
			}
			if err := a.registry().StoreNames(ctx, list, skipped, set.NamesURL, nil); err != nil {
				return "", err
			}
			return jobs.Say("as_names", "names", len(list), "skipped", skipped), nil
		}},
	}
}

// registryNamesRule fetches the names soon after somebody has switched that on.
// The job alone would come round within a week.
func (a *API) registryNamesRule(ctx context.Context, tx *sql.Tx, changes map[string]json.RawMessage) error {
	if string(changes["lookup.names"]) != "true" {
		return nil
	}
	err := jobs.Request(ctx, tx, "as-names", identity.From(ctx).UserID, platformNow())
	if errors.Is(err, jobs.ErrUnknown) || errors.Is(err, jobs.ErrRunning) {
		return nil
	}
	return err
}

// registryTrouble turns what went wrong with another system into an answer. The
// words of that system are for operators only.
func registryTrouble(ctx context.Context, err error) error {
	var t *registry.Trouble
	if !errors.As(err, &t) {
		return err
	}
	status, message := 409, registry.Known[t.Code]
	if strings.HasPrefix(t.Code, "registry_un") {
		status = 502
	}
	e := &httpx.Error{Status: status, Code: t.Code, Message: strings.ToUpper(message[:1]) + message[1:]}
	if p := identity.From(ctx); t.Detail != "" && p != nil && p.Role == identity.Operator {
		e.Details = map[string]string{"detail": t.Detail}
	}
	return e
}
