package api

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"peerloom/internal/fdb"
	"peerloom/internal/jobs"
	"peerloom/internal/oui"
)

// PortsJobs keep the MAC address pages current. The same work is available on
// the command line as learn-macs and oui-update.
func (a *API) PortsJobs() []jobs.Job {
	return []jobs.Job{
		{Name: "learn-macs", When: jobs.Every(10 * time.Minute), Timeout: 15 * time.Minute, Run: a.portsLearnJob},
		{Name: "vendor-list", When: jobs.Every(7 * 24 * time.Hour), Timeout: 5 * time.Minute, Run: a.portsVendorJob},
	}
}

func (a *API) portsLearnJob(ctx context.Context) (string, error) {
	rep, err := (&fdb.Learner{DB: a.DB, Box: a.Box}).Run(ctx, "")
	if err != nil {
		return "", err
	}
	summary := jobs.Say("macs_learned", "switches", rep.Switches, "addresses", rep.Addresses, "expired", rep.Expired)
	if len(rep.Failed) == 0 {
		return summary, nil
	}
	failed := make([]string, 0, len(rep.Failed))
	for name, why := range rep.Failed {
		failed = append(failed, fmt.Sprintf("%s: %s", name, why))
	}
	sort.Strings(failed)
	detail := strings.Join(failed, "\n")
	return summary, jobs.Fail("switches_unread", fmt.Errorf("%d switches could not be read: %s", len(failed), detail), detail, "failed", len(failed))
}

func (a *API) portsVendorJob(ctx context.Context) (string, error) {
	// The server calls other systems by itself only where an operator said so.
	if s, err := portsSettings(ctx, a.DB); err != nil || !s.VendorDownload {
		return jobs.Say("vendor_list_off"), err
	}
	list, err := oui.Fetch(ctx, portsOUISource)
	if err != nil {
		return "", jobs.Fail("vendor_list_unread", err, err.Error())
	}
	if err := a.tx(ctx, func(tx *sql.Tx) error { return oui.Save(ctx, tx, list, false) }); err != nil {
		return "", err
	}
	return jobs.Say("vendor_list", "prefixes", len(list)), nil
}
