package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"peerloom/internal/irr"
	"peerloom/internal/jobs"
	"peerloom/internal/snmp"
)

// Jobs is all work the server does by itself. Every name needs the texts
// platform.job.<name> and platform.jobAbout.<name>, and every code given to
// jobs.Say and jobs.Fail the text platform.jobs.result.<code>.
func (a *API) Jobs() []jobs.Job {
	all := []jobs.Job{
		{Name: "accounts", When: jobs.Every(5 * time.Minute), Timeout: 5 * time.Minute, Run: func(ctx context.Context) (string, error) {
			return "", a.PeopleMaintenance(ctx)
		}},
		{Name: "switch-poll", When: jobs.Every(5 * time.Minute), Run: func(ctx context.Context) (string, error) {
			sum, err := (&snmp.Poller{DB: a.DB, Box: a.Box}).PollAll(ctx)
			if err == nil {
				err = a.postIncidents(ctx, "switch", postRun{})
			}
			// One silent switch shows up in the work queue. When none answers,
			// the server itself is probably cut off.
			if err == nil && sum.Failed > 0 && sum.Polled == 0 {
				err = jobs.Fail("no_switch_answered", fmt.Errorf("no switch answered: %s", sum), "", "asked", sum.Failed)
			}
			return jobs.Say("switches_polled", "polled", sum.Polled, "failed", sum.Failed, "skipped", sum.Skipped), err
		}},
		// Members are timed one by one, so this looks often and rarely finds much.
		{Name: "irr-refresh", When: jobs.Every(5 * time.Minute), Timeout: 6 * time.Hour, Run: func(ctx context.Context) (string, error) {
			done, failed, err := (&irr.Updater{DB: a.DB}).RunDue(ctx)
			if ctx.Err() == nil {
				err = errors.Join(err, a.postIncidents(ctx, "irr", postRun{err, done > len(failed)}))
			}
			if err == nil && done > 1 && len(failed) == done {
				err = jobs.Fail("no_member_refreshed", fmt.Errorf("none of %d members could be refreshed completely", done), "", "members", done)
			}
			if cause := (*irr.Error)(nil); errors.As(err, &cause) {
				err = jobs.Fail("irr_"+cause.Code, err, cause.Detail)
			}
			return jobs.Say("members_refreshed", "done", done, "failed", len(failed)), err
		}},
		{Name: "cross-connect-files", When: jobs.Daily(3, 20), Run: func(ctx context.Context) (string, error) {
			found, err := a.PatchOrphans(ctx, false)
			return jobs.Say("leftover_files", "files", len(found)), err
		}},
	}
	return slices.Concat(all, a.PortsJobs(), a.PlatformJobs(), a.TrafficJobs(), a.PeeringJobs(), a.PostJobs(), a.MembersJobs(), a.RegistryJobs(), a.AtlasJobs(), a.ReportsJobs(), a.PTRJobs())
}
