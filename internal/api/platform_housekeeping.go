package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"peerloom/internal/jobs"
	"peerloom/internal/settings"
)

// PlatformJobs returns the background work of this module, for the scheduler.
func (a *API) PlatformJobs() []jobs.Job {
	return []jobs.Job{{Name: "housekeeping", When: jobs.Daily(3, 4), Run: a.housekeeping}}
}

// housekeeping deletes records past the age set in the retention settings,
// credentials that ended long ago, and files no record refers to.
func (a *API) housekeeping(ctx context.Context) (string, error) {
	var keep struct{ AuditMonths, SignInMonths, DownloadMonths, JobRunDays int }
	if err := settings.Read(ctx, a.DB, "retention", &keep); err != nil {
		return "", err
	}
	now := platformNow()
	months := func(n int) string { return platformStamp(now.AddDate(0, -n, 0)) }
	days := func(n int) string { return platformStamp(now.AddDate(0, 0, -n)) }
	var done []any
	var failed error
	// Each statement stands alone: one that fails must not undo the others.
	for _, s := range []struct {
		label, query string
		before       string
		skip         bool
	}{
		{"audit_entries", `DELETE FROM audit_log WHERE at < ?`, months(keep.AuditMonths), keep.AuditMonths == 0},
		{"sign_ins", `DELETE FROM login_events WHERE at < ?`, months(keep.SignInMonths), keep.SignInMonths == 0},
		// The first time each person fetched a document is kept for good.
		{"downloads", `DELETE FROM document_downloads WHERE at < ? AND id NOT IN (SELECT min(id) FROM document_downloads GROUP BY document_id, user_id)`, months(keep.DownloadMonths), keep.DownloadMonths == 0},
		{"job_runs", `DELETE FROM job_runs WHERE started_at < ? AND status <> 'running'`, days(keep.JobRunDays), false},
		{"sessions", `DELETE FROM sessions WHERE expires_at < ?`, days(1), false},
		{"password_resets", `DELETE FROM password_resets WHERE expires_at < ?`, days(1), false},
		{"sign_in_blocks", `DELETE FROM login_throttle WHERE last_failure_at < ? AND coalesce(blocked_until,'') < last_failure_at`, days(1), false},
		{"api_keys", `DELETE FROM api_keys WHERE expires_at < ?`, days(28), false},
		{"app_passwords", `DELETE FROM app_passwords WHERE expires_at < ?`, days(28), false},
		{"app_password_uses", `DELETE FROM app_password_uses WHERE at < ?`, days(90), false},
		{"mailing_list_leavers", `DELETE FROM mailing_list_leavers WHERE at < ?`, days(90), false},
	} {
		if s.skip {
			continue
		}
		res, err := a.DB.ExecContext(ctx, s.query, s.before)
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s: %w", s.label, err))
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			done = append(done, s.label, n)
		}
	}
	files := 0
	for dir, used := range map[string]string{a.documentDir(): `document_versions`, a.logoDir(): `member_logos`, a.pageDir(): `page_files`} {
		n, err := a.sweepFiles(ctx, dir, used, now.Add(-24*time.Hour))
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("stored files: %w", err))
		}
		files += n
	}
	if files > 0 {
		done = append(done, "stored_files", files)
	}
	if failed != nil {
		return "", jobs.Fail("not_all_removed", failed, failed.Error())
	}
	if len(done) == 0 {
		return jobs.Say("nothing_to_remove"), nil
	}
	return jobs.Say("removed", done...), nil
}

// sweepFiles removes what a crash or a deleted member left behind in a
// directory: files that no record of the table names. Young ones may belong to
// an upload that is still being saved.
func (a *API) sweepFiles(ctx context.Context, dir, table string, before time.Time) (removed int, err error) {
	if table == "member_logos" { // the only files whose names can come back
		logoFiles.Lock()
		defer logoFiles.Unlock()
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) || err == nil && (!info.Mode().IsRegular() || info.ModTime().After(before)) {
			continue
		}
		if err != nil {
			return removed, err
		}
		var used bool
		if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE storage_key = ?)`, e.Name()).Scan(&used); err != nil {
			return removed, err
		}
		if used {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, err
		}
		removed++
	}
	return removed, nil
}
