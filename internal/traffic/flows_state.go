package traffic

import (
	"context"
	"database/sql"
	"time"
)

// FlowSource is a program that sends samples.
type FlowSource struct {
	Source, Username string
	FirstAt, LastAt  int64
	Calls            int64
	Lost, LostAt     int64
}

// FlowSender is a switch address with what became of its samples lately.
type FlowSender struct {
	FlowAgent
	FirstAt, LastAt       int64
	Samples, Bytes        int64
	Placed, PlacedSamples int64 // bytes and samples that belong to two port VLANs
}

// FlowState is how the collection of samples goes. Counts cover the last day.
type FlowState struct {
	Since, Last int64 // begin of the first period with samples and end of the newest one, 0 for none
	Sources     []FlowSource
	Senders     []FlowSender
	Reasons     map[string]FlowCount // by reason, "" for what was placed
	Strangers   []FlowStranger       // of today and yesterday, most traffic first
}

func (s *Store) FlowState(ctx context.Context, now time.Time) (*FlowState, error) {
	out := &FlowState{Sources: []FlowSource{}, Senders: []FlowSender{}, Reasons: map[string]FlowCount{}, Strangers: []FlowStranger{}}
	var err error
	each := func(query string, scan func(*sql.Rows) error, args ...any) {
		if err != nil {
			return
		}
		var rs *sql.Rows
		if rs, err = s.db.QueryContext(ctx, query, args...); err != nil {
			return
		}
		defer rs.Close()
		for rs.Next() && err == nil {
			err = scan(rs)
		}
		if err == nil {
			err = rs.Err()
		}
	}
	each(`SELECT source, username, first_at, last_at, calls, lost, lost_at FROM flow_collectors ORDER BY last_at DESC, source`, func(rs *sql.Rows) error {
		var x FlowSource
		err := rs.Scan(&x.Source, &x.Username, &x.FirstAt, &x.LastAt, &x.Calls, &x.Lost, &x.LostAt)
		out.Sources = append(out.Sources, x)
		return err
	})
	place := map[string]int{}
	each(`SELECT agent, switch_id, infrastructure, rate, first_at, last_at FROM flow_agents ORDER BY agent`, func(rs *sql.Rows) error {
		var x FlowSender
		err := rs.Scan(&x.Address, &x.Switch, &x.Infrastructure, &x.Rate, &x.FirstAt, &x.LastAt)
		// Also those that belong to no switch: somebody has to see them.
		if out.Since == 0 || x.FirstAt < out.Since {
			out.Since = x.FirstAt
		}
		out.Last = max(out.Last, x.LastAt)
		place[x.Address] = len(out.Senders)
		out.Senders = append(out.Senders, x)
		return err
	})
	each(`SELECT agent, reason, sum(samples), sum(bytes) FROM flow_counts WHERE time > ? GROUP BY agent, reason`, func(rs *sql.Rows) error {
		var x FlowCount
		err := rs.Scan(&x.Agent, &x.Reason, &x.Samples, &x.Bytes)
		if i, ok := place[x.Agent]; ok {
			a := &out.Senders[i]
			a.Samples, a.Bytes = a.Samples+x.Samples, a.Bytes+x.Bytes
			if x.Reason == "" {
				a.Placed, a.PlacedSamples = x.Bytes, x.Samples
			}
		}
		r := out.Reasons[x.Reason]
		r.Samples, r.Bytes = r.Samples+x.Samples, r.Bytes+x.Bytes
		out.Reasons[x.Reason] = r
		return err
	}, now.Add(-day).Unix())
	each(`SELECT mac, tag, agent, port, max(last_at), sum(samples), sum(bytes) FROM flow_strangers GROUP BY mac, tag ORDER BY sum(bytes) DESC, mac, tag`, func(rs *sql.Rows) error {
		var x FlowStranger
		err := rs.Scan(&x.MAC, &x.Tag, &x.Agent, &x.Port, &x.LastAt, &x.Samples, &x.Bytes)
		out.Strangers = append(out.Strangers, x)
		return err
	})
	return out, err
}
