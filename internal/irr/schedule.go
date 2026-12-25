package irr

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"peerloom/internal/settings"
)

// Members lists every member whose lists this package maintains.
func (u *Updater) Members(ctx context.Context) ([]int64, error) {
	today, err := settings.Day(ctx, u.DB, u.now())
	if err != nil {
		return nil, err
	}
	rs, err := u.DB.QueryContext(ctx, `SELECT m.id FROM members m WHERE `+current("?1")+` AND (EXISTS (SELECT 1 FROM irr_runs r WHERE r.member_id = m.id)
		OR `+fmt.Sprintf(wanted, 4)+` OR `+fmt.Sprintf(wanted, 6)+` OR EXISTS (SELECT 1 FROM irr_prefixes x WHERE x.member_id = m.id) OR EXISTS (SELECT 1 FROM irr_asns x WHERE x.member_id = m.id)) ORDER BY m.id`,
		today)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []int64
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rs.Err()
}

// Due lists the members to refresh now: those never asked about, those whose
// AS-SET, registry or services changed, and those whose data has aged.
func (u *Updater) Due(ctx context.Context) ([]int64, error) {
	set, err := LoadSettings(ctx, u.DB)
	if err != nil {
		return nil, err
	}
	all, err := u.Members(ctx)
	if err != nil {
		return nil, err
	}
	now := u.now()
	every := time.Duration(max(set.RefreshHours, 1)) * time.Hour
	fresh, retry := now.Add(-every).Format(layout), now.Add(-min(every, retryAfter)).Format(layout)
	var due []int64
	for _, m := range all {
		plan, err := LoadPlan(ctx, u.DB, m, now)
		if err != nil {
			return nil, err
		}
		is, err := u.due(ctx, plan, fresh, retry)
		if err != nil {
			return nil, err
		}
		if is {
			due = append(due, m)
		}
	}
	return due, nil
}

func (u *Updater) due(ctx context.Context, p *Plan, fresh, retry string) (bool, error) {
	for _, family := range []int{4, 6} {
		if !p.Wanted[family] {
			var left bool
			if err := u.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM irr_runs WHERE member_id = ?1 AND family = ?2) OR EXISTS (SELECT 1 FROM irr_prefixes WHERE member_id = ?1 AND family = ?2)
				OR EXISTS (SELECT 1 FROM irr_asns WHERE member_id = ?1 AND family = ?2)`, p.Member, family).Scan(&left); err != nil || left {
				return left, err
			}
			continue
		}
		for _, kind := range []string{Prefix, ASN} {
			var at string
			var query, failure sql.NullString
			err := u.DB.QueryRowContext(ctx, `SELECT attempted_at, query, error FROM irr_runs WHERE member_id = ? AND family = ? AND kind = ?`, p.Member, family, kind).Scan(&at, &query, &failure)
			if errors.Is(err, sql.ErrNoRows) {
				return true, nil
			}
			if err != nil {
				return false, err
			}
			limit := fresh
			switch failure.String {
			case "", "empty", "shrunk", "bad_object": // asking sooner would give the same answer
			default:
				limit = retry
			}
			if at <= limit || at > u.now().Format(layout) || query.String != p.Queries[listKey(kind, family)].key() {
				return true, nil
			}
		}
	}
	return false, nil
}

// RunDue refreshes due members one after another and returns those that need
// attention. Each member is timed from its own last run, so installations do
// not all ask at once.
func (u *Updater) RunDue(ctx context.Context) (done int, failed []int64, err error) {
	due, err := u.Due(ctx)
	if err != nil {
		return 0, nil, err
	}
	// An exchange that filters nobody by registry data does not need bgpq4.
	if len(due) > 0 && u.Path == "" {
		if _, err := Locate(); err != nil {
			return 0, nil, err
		}
	}
	silent := 0
	for _, m := range due {
		// When the registry server is down every query would run into its
		// timeout. Leave the rest for the next round.
		if silent == 3 {
			return done, failed, fail("timeout", "gave up after %d members in a row", silent)
		}
		j, err := u.Start(ctx, m, false)
		if errors.Is(err, ErrBusy) {
			continue
		}
		if err != nil {
			return done, failed, err
		}
		r := j.Run(ctx)
		if ctx.Err() != nil {
			return done, failed, ctx.Err()
		}
		done++
		silent++
		for _, i := range r.Items {
			if i.Code != "timeout" {
				silent = 0
			}
		}
		if len(r.Items) == 0 {
			silent = 0
		}
		if r.Failed() {
			failed = append(failed, m)
		}
	}
	return done, failed, nil
}
