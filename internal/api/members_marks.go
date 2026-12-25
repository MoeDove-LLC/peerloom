package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/httpx"
	"peerloom/internal/jobs"
	"peerloom/internal/settings"
)

// Two marks say what others publish about a member: that PeeringDB lists its
// network, and that it takes part in MANRS. Jobs refresh them once a day, each
// behind a switch of its own. Only whole answers count: when nothing comes, or
// everybody seems to have gone, the marks stay as they were.

// MembersJobs are the daily checks.
func (a *API) MembersJobs() []jobs.Job {
	return []jobs.Job{
		{Name: "peeringdb-marks", When: jobs.Daily(4, 10), Timeout: 10 * time.Minute, Run: a.membersPeeringDBMarks},
		{Name: "manrs-marks", When: jobs.Daily(4, 25), Timeout: 5 * time.Minute, Run: a.membersMANRSMarks},
	}
}

// membersAtOnce is how many AS numbers one request to PeeringDB names. More
// would make its address too long for some servers.
const membersAtOnce = 150

// membersToMark are the AS numbers of everybody who has not left.
func (a *API) membersToMark(ctx context.Context) ([]int64, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT DISTINCT m.asn FROM members m WHERE m.asn IS NOT NULL AND `+membersState("m")+` <> 'left' ORDER BY m.asn`)
	return collect(rs, err, func(rs *sql.Rows, n *int64) error { return rs.Scan(n) })
}

func (a *API) membersPeeringDBMarks(ctx context.Context) (string, error) {
	address, err := membersPeeringDBAddress(ctx, a.DB)
	if err != nil || address == "" {
		return jobs.Say("peeringdb_marks_off"), err
	}
	asked, err := a.membersToMark(ctx)
	if err != nil || len(asked) == 0 {
		return jobs.Say("nobody_to_check"), err
	}
	var found []int64
	for part := range slices.Chunk(asked, membersAtOnce) {
		names := make([]string, len(part))
		for i, n := range part {
			names[i] = strconv.FormatInt(n, 10)
		}
		nets, err := a.membersAskPeeringDB(ctx, address, url.Values{"asn__in": {strings.Join(names, ",")}, "fields": {"asn"}})
		if errors.Is(err, errNoNetwork) {
			err = errors.New("404 Not Found") // says something about one network, but not about many
		}
		if err != nil {
			return "", jobs.Fail("peeringdb_unread", err, membersCause(err))
		}
		for _, n := range nets {
			found = append(found, n.ASN)
		}
	}
	return a.membersMark(ctx, "peeringdb", asked, found)
}

func (a *API) membersMANRSMarks(ctx context.Context) (string, error) {
	var set struct {
		MANRSCheck bool
		MANRSURL   string
	}
	if err := settings.Read(ctx, a.DB, "members", &set); err != nil || !set.MANRSCheck {
		return jobs.Say("manrs_marks_off"), err
	}
	asked, err := a.membersToMark(ctx)
	if err != nil || len(asked) == 0 {
		return jobs.Say("nobody_to_check"), err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, set.MANRSURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Peerloom")
	res, err := membersPeeringDBClient.Do(req)
	if err != nil {
		return "", jobs.Fail("manrs_unread", err, err.Error())
	}
	defer res.Body.Close()
	var body struct{ ASNs []json.Number }
	if res.StatusCode != http.StatusOK {
		err = errors.New(res.Status)
	} else {
		err = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&body)
	}
	if err == nil && len(body.ASNs) == 0 {
		err = errors.New("the list is empty")
	}
	if err != nil {
		return "", jobs.Fail("manrs_unread", err, err.Error())
	}
	found := make([]int64, 0, len(body.ASNs))
	for _, x := range body.ASNs {
		if n, err := x.Int64(); err == nil {
			found = append(found, n)
		}
	}
	return a.membersMark(ctx, "manrs", asked, found)
}

// membersMark stores what was found about the AS numbers asked for. kind is
// peeringdb or manrs. It is no edit of the members, so their versions stay.
func (a *API) membersMark(ctx context.Context, kind string, asked, found []int64) (string, error) {
	given, err := json.Marshal(asked)
	if err != nil {
		return "", err
	}
	listed, err := json.Marshal(append([]int64{}, found...))
	if err != nil {
		return "", err
	}
	var marked, gone int
	err = a.tx(ctx, func(tx *sql.Tx) error {
		of := ` FROM members WHERE asn IN (SELECT value FROM json_each(?1)) AND `
		var before int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*)`+of+`in_`+kind+` = 1), (SELECT count(*)`+of+`in_`+kind+` = 1 AND asn NOT IN (SELECT value FROM json_each(?2))), (SELECT count(*)`+of+`asn IN (SELECT value FROM json_each(?2)))`, string(given), string(listed)).Scan(&before, &gone, &marked); err != nil {
			return err
		}
		if before > 2 && marked == 0 {
			// All of them left at once? The other side is more likely in
			// trouble. One or two may well have left, and their mark must not
			// stay for ever.
			return jobs.Fail(kind+"_nobody_found", errors.New("none of the members is listed any more"), "", "members", before)
		}
		_, err := tx.ExecContext(ctx, `UPDATE members SET in_`+kind+` = asn IN (SELECT value FROM json_each(?2)), `+kind+`_checked_at = ?3 WHERE asn IN (SELECT value FROM json_each(?1))`, string(given), string(listed), platformStamp(platformNow()))
		return err
	})
	if err != nil {
		return "", err
	}
	return jobs.Say(kind+"_marked", "listed", marked, "gone", gone, "asked", len(asked)), nil
}

func membersCause(err error) string {
	if e := (*httpx.Error)(nil); errors.As(err, &e) {
		return e.Message
	}
	return err.Error()
}

// membersCompare is membersPeeringDB for a member that exists: its AS number is
// looked up, and what comes of it is kept as its mark.
func (a *API) membersCompare(w http.ResponseWriter, r *http.Request, id int64) error {
	ctx := r.Context()
	var asn sql.NullInt64
	err := a.DB.QueryRowContext(ctx, `SELECT asn FROM members WHERE id = ?`, id).Scan(&asn)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !asn.Valid {
		return httpx.NotFound("Member")
	} else if err != nil {
		return err
	}
	net, err := a.membersFetchNetwork(ctx, asn.Int64)
	if err != nil && !errors.Is(err, errNoNetwork) {
		return err
	}
	if _, e := a.DB.ExecContext(ctx, `UPDATE members SET in_peeringdb = ?1, peeringdb_checked_at = ?2 WHERE asn = ?3`, err == nil, platformStamp(platformNow()), asn.Int64); e != nil {
		return fmt.Errorf("keep the mark: %w", e)
	}
	if err != nil {
		return err
	}
	out, err := a.membersSuggest(ctx, net)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}
