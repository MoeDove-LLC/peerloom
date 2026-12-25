package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"peerloom/internal/atlas"
	"peerloom/internal/jobs"
)

const (
	// atlasAtOnce is how many measurements of all runs are at RIPE at the same
	// time. An account may have 100 there, and it is used for other things too.
	atlasAtOnce = 50
	// atlasTries is how often RIPE is asked for a measurement that it refuses.
	atlasTries = 3
	// atlasPatience is how long a measurement may take that RIPE does not end.
	atlasPatience = 2 * time.Hour
	// atlasLate is how long results may take once a measurement is over.
	atlasLate = 15 * time.Minute
	// atlasGiveUp ends a run in which nothing has happened for so long, because
	// RIPE cannot be reached, for example. No run stays open for ever.
	atlasGiveUp = 24 * time.Hour
)

type atlasOpenRun struct {
	id, vlan int64
	family   int
	stopped  bool
}

// atlasOne is a measurement as the job needs it.
type atlasOne struct {
	id, source, target, atlas int64
	address, mark             string
	attempts                  int
	asked                     bool // RIPE was asked to start it, and nobody knows what became of that
	sentAt, endedAt           time.Time
}

// atlasRound is one pass of the job over the open runs.
type atlasRound struct {
	*API
	c           *atlas.Client
	sent, ended int
	// refused is why RIPE takes no more measurements, such as a lack of credits.
	// What it has can still be read.
	refused *atlas.Error
	// odd is a fault with the last measurement that was looked at. Two in a row are a
	// fault of RIPE itself.
	odd *atlas.Error
}

// atlasFollow takes every run that is due one step further: it reads what has
// come of the measurements at RIPE, sends the next ones and closes what is over.
// Without such a run it asks for nothing.
func (a *API) atlasFollow(ctx context.Context) (string, error) {
	now := platformNow()
	rs, err := a.DB.QueryContext(ctx, `SELECT id, coalesce(vlan_id,0), family, stopped_at IS NOT NULL FROM atlas_runs WHERE finished_at IS NULL AND (scheduled_at <= ? OR stopped_at IS NOT NULL) ORDER BY id`, platformStamp(now))
	open, err := collect(rs, err, func(rs *sql.Rows, x *atlasOpenRun) error { return rs.Scan(&x.id, &x.vlan, &x.family, &x.stopped) })
	if err != nil || len(open) == 0 {
		return jobs.Say("atlas_idle"), err
	}
	c, off := a.atlasClient(ctx)
	if off != nil && !errors.Is(off, errAtlasOff) {
		return "", off
	}
	round, over := &atlasRound{API: a, c: c}, 0
	var trouble *atlas.Error // it would meet the next run as well
	for _, x := range open {
		if _, err := a.DB.ExecContext(ctx, `UPDATE atlas_runs SET started_at = ? WHERE id = ? AND started_at IS NULL AND stopped_at IS NULL`, platformStamp(now), x.id); err != nil {
			return "", err
		}
		problem := &atlas.Error{Code: "off"}
		if off == nil {
			if trouble == nil {
				if err := round.step(ctx, x); err != nil && !errors.As(err, &trouble) {
					return "", err
				}
			}
			if problem = trouble; problem == nil && !x.stopped {
				problem = cmp.Or(round.refused, round.odd)
			}
		}
		done, err := a.atlasClose(ctx, x.id, problem)
		if err != nil {
			return "", err
		}
		if done {
			over++
		}
	}
	switch trouble = cmp.Or(trouble, round.odd); {
	case off != nil:
		return jobs.Say("atlas_no_key", "runs", len(open)), nil
	case trouble != nil && trouble.Code == "denied":
		return "", jobs.Fail("atlas_denied", trouble, trouble.Detail)
	case trouble != nil:
		return "", jobs.Fail("atlas_unreached", trouble, trouble.Detail)
	case round.refused != nil:
		return "", jobs.Fail("atlas_refused", round.refused, round.refused.Detail)
	default:
		return jobs.Say("atlas_followed", "ended", round.ended, "sent", round.sent, "runs", over), nil
	}
}

func (r *atlasRound) list(ctx context.Context, run int64, where string) ([]atlasOne, error) {
	rs, err := r.DB.QueryContext(ctx, `SELECT id, source_id, target_id, coalesce(atlas_id,0), address, mark, attempts, asked_at IS NOT NULL, coalesce(sent_at,''), coalesce(ended_at,'') FROM atlas_measurements WHERE run_id = ? AND `+where, run)
	return collect(rs, err, func(rs *sql.Rows, x *atlasOne) error {
		var sent, ended string
		err := rs.Scan(&x.id, &x.source, &x.target, &x.atlas, &x.address, &x.mark, &x.attempts, &x.asked, &sent, &ended)
		x.sentAt, _ = time.Parse(time.RFC3339, sent)
		x.endedAt, _ = time.Parse(time.RFC3339, ended)
		return err
	})
}

// end closes a measurement without a path. What an earlier attempt said stays when
// there is nothing new. Whoever stopped the run was faster, if it is closed already.
func (r *atlasRound) end(ctx context.Context, id int64, state, detail string) error {
	r.ended++
	_, err := r.DB.ExecContext(ctx, `UPDATE atlas_measurements SET state = ?2, detail = iif(?3 = '', detail, ?3), finished_at = ?4 WHERE id = ?1 AND `+atlasOpen, id, state, cutText(detail, 500), platformStamp(platformNow()))
	return err
}

// cutText shortens what others say, which can be a whole page.
func cutText(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return s
}

// step works on one run. It returns an *atlas.Error when RIPE will not do more for
// now, and stops there.
func (r *atlasRound) step(ctx context.Context, x atlasOpenRun) error {
	if x.stopped {
		return r.cancel(ctx, x.id)
	}
	at, err := r.list(ctx, x.id, `state IN ('sent','running') ORDER BY id`)
	if err != nil {
		return err
	}
	var book *atlas.Book
	for _, m := range at {
		if book == nil {
			if book, err = atlas.Open(ctx, r.DB, x.vlan, x.family); err != nil {
				return err
			}
		}
		err := r.poll(ctx, m, book)
		e := atlas.Trouble(err)
		if err != nil && (r.odd != nil || e == nil || e.Code != "trouble") {
			return err
		}
		r.odd = e
	}
	if r.refused != nil {
		return nil
	}
	return r.send(ctx, x)
}

// cancel ends at RIPE what a stopped run still has there.
func (r *atlasRound) cancel(ctx context.Context, run int64) error {
	left, err := r.list(ctx, run, atlasOpen+` ORDER BY id`)
	if err != nil {
		return err
	}
	for _, m := range left {
		if m.atlas == 0 && m.asked {
			if m.atlas, err = r.c.Find(ctx, m.mark); atlas.Trouble(err) != nil {
				return err
			}
		}
		if m.atlas != 0 {
			if err := r.c.Stop(ctx, m.atlas); err != nil {
				return err
			}
		}
		if err := r.end(ctx, m.id, "cancelled", ""); err != nil {
			return err
		}
	}
	return nil
}

func (r *atlasRound) poll(ctx context.Context, m atlasOne, book *atlas.Book) error {
	said, err := r.c.Status(ctx, m.atlas)
	if e := (*atlas.Error)(nil); errors.As(err, &e) {
		if atlas.Trouble(err) != nil {
			return err
		}
		if e.Code == "gone" || e.Code == "refused" {
			return r.end(ctx, m.id, "failed", e.Detail)
		}
		// The answer cannot be read. The next round tries again, as long as there is time.
	} else if err != nil {
		return err
	}
	switch strings.ToLower(said) {
	case "stopped", "archived", "forced to stop":
		return r.read(ctx, m, book)
	case "failed":
		return r.end(ctx, m.id, "failed", "")
	case "no suitable probes":
		return r.end(ctx, m.id, "no_probes", "")
	}
	if platformNow().Sub(m.sentAt) > atlasPatience {
		detail := ""
		if e := atlas.Trouble(r.c.Stop(ctx, m.atlas)); e != nil {
			if detail = e.Detail; e.Code != "denied" { // a key that may not stop it holds up nothing else
				return e
			}
		}
		return r.end(ctx, m.id, "abandoned", detail)
	}
	if strings.EqualFold(said, "ongoing") {
		if _, err := r.DB.ExecContext(ctx, `UPDATE atlas_measurements SET state = 'running' WHERE id = ? AND state = 'sent'`, m.id); err != nil {
			return err
		}
	}
	return nil
}

// read fetches the path of a measurement that is over.
func (r *atlasRound) read(ctx context.Context, m atlasOne, book *atlas.Book) error {
	raw, err := r.c.Results(ctx, m.atlas)
	if atlas.Trouble(err) != nil {
		return err
	}
	now := platformNow()
	var found atlas.Trace
	if err == nil {
		found, err = atlas.Parse(raw)
	}
	if err != nil {
		// The probe may still be reporting.
		if m.endedAt.IsZero() {
			_, err := r.DB.ExecContext(ctx, `UPDATE atlas_measurements SET ended_at = ? WHERE id = ? AND `+atlasOpen, platformStamp(now), m.id)
			return err
		}
		if now.Sub(m.endedAt) < atlasLate {
			return nil
		}
		if errors.Is(err, atlas.ErrNoResult) {
			return r.end(ctx, m.id, "no_result", "")
		}
		return r.end(ctx, m.id, "failed", err.Error())
	}
	var target string
	if err := r.DB.QueryRowContext(ctx, `SELECT display_name FROM members WHERE id = ?`, m.target).Scan(&target); errors.Is(err, sql.ErrNoRows) {
		return nil // deleted in the meantime, and the measurement with it
	} else if err != nil {
		return err
	}
	verdict := book.Judge(found.Hops, m.source, m.target, m.address, target)
	b, err := json.Marshal(found.Hops)
	if err != nil {
		return err
	}
	r.ended++
	_, err = r.DB.ExecContext(ctx, `UPDATE atlas_measurements SET state = 'done', verdict = ?2, hops = ?3, detail = ?4, finished_at = ?5 WHERE id = ?1 AND `+atlasOpen, m.id, verdict, string(b), cutText(found.Said, 500), platformStamp(now))
	return err
}

// send asks RIPE for the next measurements of a run, as many as may be there at
// the same time.
func (r *atlasRound) send(ctx context.Context, x atlasOpenRun) error {
	var there int
	if err := r.DB.QueryRowContext(ctx, `SELECT count(*) FROM atlas_measurements WHERE state IN ('sent','running')`).Scan(&there); err != nil {
		return err
	}
	// What RIPE may have taken already comes first: as long as nobody can say, nothing
	// new is sent. Those that were refused go last, or they would hold up the others.
	waiting, err := r.list(ctx, x.id, `state = 'waiting' ORDER BY asked_at IS NULL, attempts, id`)
	if err != nil {
		return err
	}
	f, refused := map[int]string{4: "v4 = 1", 6: "v6 = 1"}[x.family], 0
	for _, m := range waiting {
		if there >= atlasAtOnce {
			return nil
		}
		if m.asked {
			id, err := r.c.Find(ctx, m.mark)
			if atlas.Trouble(err) != nil {
				return err
			}
			switch {
			case id != 0:
				there++
				err = r.taken(ctx, m, id)
			case err != nil || m.attempts >= atlasTries: // rather no result than one that is paid twice
				err = r.end(ctx, m.id, "request_failed", "")
			default:
				m.asked = false // RIPE has none, so it is asked again
			}
			if err != nil {
				return err
			}
			if m.asked {
				continue
			}
		}
		var asn, probes int64
		var to string
		// An anchor is always there and answers, so it is the better end of a path.
		err := r.DB.QueryRowContext(ctx, `SELECT coalesce((SELECT asn FROM members WHERE id = ?1), 0), (SELECT count(*) FROM atlas_probes WHERE member_id = ?1 AND ip`+f+`),
			coalesce((SELECT address_`+f[:2]+` FROM atlas_probes WHERE member_id = ?2 AND ip`+f+` ORDER BY anchor DESC, last_seen_at DESC, probe LIMIT 1), '')`, m.source, m.target).Scan(&asn, &probes, &to)
		if err != nil {
			return err
		}
		if asn == 0 || probes == 0 || to == "" { // the last reading of the probes did not find it any more
			if err := r.end(ctx, m.id, "no_probes", ""); err != nil {
				return err
			}
			continue
		}
		res, err := r.DB.ExecContext(ctx, `UPDATE atlas_measurements SET asked_at = ?2, address = ?3 WHERE id = ?1 AND state = 'waiting' AND (SELECT stopped_at FROM atlas_runs WHERE id = run_id) IS NULL`, m.id, platformStamp(platformNow()), to)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 { // somebody has stopped the run
			return err
		}
		id, err := r.c.Start(ctx, asn, to, x.family, m.mark)
		if err == nil {
			there++
			refused = 0
			if err := r.taken(ctx, m, id); err != nil {
				return err
			}
			continue
		}
		e := (*atlas.Error)(nil)
		if !errors.As(err, &e) {
			return err
		}
		// Whether RIPE has it stays open when nobody knows. A request that cannot have
		// had an effect of any kind does not count.
		if _, err := r.DB.ExecContext(ctx, `UPDATE atlas_measurements SET asked_at = iif(?2, asked_at, NULL), attempts = attempts + ?3, detail = iif(?3, ?4, detail) WHERE id = ?1`, m.id, e.Unclear, e.Unclear || atlas.Trouble(err) == nil, cutText(e.Detail, 500)); err != nil {
			return err
		}
		if atlas.Trouble(err) != nil {
			return err
		}
		if !e.Unclear && m.attempts+1 >= atlasTries {
			if err := r.end(ctx, m.id, "request_failed", ""); err != nil {
				return err
			}
		}
		if refused++; refused == 3 { // it is not about this one measurement
			r.refused = e
			return nil
		}
	}
	return nil
}

// taken notes the number of a measurement that RIPE has.
func (r *atlasRound) taken(ctx context.Context, m atlasOne, id int64) error {
	r.sent, r.odd = r.sent+1, nil
	res, err := r.DB.ExecContext(ctx, `UPDATE atlas_measurements SET state = 'sent', atlas_id = ?2, sent_at = asked_at, detail = '' WHERE id = ?1 AND state = 'waiting'`, m.id, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return r.c.Stop(ctx, id) // the member was deleted while RIPE was asked
}

// atlasClose notes what is wrong with a run, if anything, gives up on it when nothing has
// happened for a day, and ends it when nothing is open any more.
func (a *API) atlasClose(ctx context.Context, run int64, problem *atlas.Error) (over bool, err error) {
	now, code, detail := platformNow(), "", ""
	if problem != nil {
		code, detail = problem.Code, cutText(problem.Detail, 500)
	}
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE atlas_measurements SET state = iif(state = 'waiting', 'request_failed', 'abandoned'), detail = iif(detail = '', ?3, detail), finished_at = ?2 WHERE run_id = ?1 AND `+atlasOpen+`
			AND (SELECT max(coalesce(r.stopped_at, ''), coalesce(r.started_at, ''), coalesce((SELECT max(max(coalesce(sent_at,''), coalesce(ended_at,''), coalesce(finished_at,''))) FROM atlas_measurements WHERE run_id = r.id), '')) FROM atlas_runs r WHERE r.id = ?1) < ?4`,
			run, platformStamp(now), detail, platformStamp(now.Add(-atlasGiveUp))); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `UPDATE atlas_runs SET problem = ?2, detail = ?3, finished_at = iif(EXISTS (SELECT 1 FROM atlas_measurements WHERE run_id = ?1 AND `+atlasOpen+`), NULL, ?4) WHERE id = ?1 AND finished_at IS NULL RETURNING finished_at IS NOT NULL`,
			run, code, detail, platformStamp(now)).Scan(&over)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil // stopped or deleted while RIPE was asked
	}
	return over, err
}
