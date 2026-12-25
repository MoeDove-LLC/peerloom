package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"peerloom/internal/atlas"
	"peerloom/internal/httpx"
	"peerloom/internal/jobs"
)

// AtlasProbe is a probe of RIPE Atlas in the network of a member.
type AtlasProbe struct {
	ID        int64  `json:"id"`
	Probe     int64  `json:"probe"` // its number at RIPE
	MemberID  int64  `json:"memberId"`
	Member    string `json:"member"`
	ASN       int64  `json:"asn"`
	AddressV4 string `json:"addressV4"`
	AddressV6 string `json:"addressV6"`
	IPv4      bool   `json:"ipv4"` // works there, so that paths to it can be measured
	IPv6      bool   `json:"ipv6"`
	Anchor    bool   `json:"anchor"`
	LastSeen  string `json:"lastSeenAt"`
	ReadAt    string `json:"readAt"`
}

// atlasAsked are the members whose networks are looked for: present ones with
// a network of their own.
var atlasAsked = `m.asn IS NOT NULL AND m.kind <> 'associate' AND ` + membersListed

// AtlasRead says what a reading of the probes brought.
type AtlasRead struct {
	Asked, Members, Probes, Failed int
	Detail                         string // of the last failure
}

// AtlasReadProbes asks RIPE Atlas which probes stand in the networks of all
// members, or of one. It stores only whole answers, member by member. When RIPE
// cannot be asked at all, it stops and everything not read stays as it was.
func (a *API) AtlasReadProbes(ctx context.Context, member int64) (sum AtlasRead, err error) {
	c, err := a.atlasClient(ctx)
	if err != nil {
		return sum, err
	}
	type network struct{ id, asn int64 }
	rs, err := a.DB.QueryContext(ctx, `SELECT m.id, m.asn FROM members m WHERE `+atlasAsked+` AND ?1 IN (0, m.id) ORDER BY m.asn, m.id`, member)
	asked, err := collect(rs, err, func(rs *sql.Rows, n *network) error { return rs.Scan(&n.id, &n.asn) })
	if err != nil {
		return sum, err
	}
	var of int64 // the AS number that found is about; two members can share one
	var found map[int64]*AtlasProbe
	for _, n := range asked {
		if n.asn != of {
			of, found = n.asn, nil
			got := map[int64]*AtlasProbe{}
			for _, family := range []int{4, 6} {
				var list []atlas.Probe
				if list, err = c.Probes(ctx, n.asn, family); err != nil {
					break
				}
				for _, p := range list {
					x := got[p.ID]
					if x == nil {
						x = &AtlasProbe{Probe: p.ID, Anchor: p.Anchor}
						got[p.ID] = x
					}
					// Between the two lists a probe can have got an address.
					x.AddressV4, x.AddressV6 = cmp.Or(p.V4, x.AddressV4), cmp.Or(p.V6, x.AddressV6)
					if !p.LastSeen.IsZero() {
						x.LastSeen = platformStamp(p.LastSeen)
					}
					works := !slices.Contains(p.Broken, family)
					x.IPv4 = x.IPv4 || family == 4 && works && p.V4 != ""
					x.IPv6 = x.IPv6 || family == 6 && works && p.V6 != ""
				}
			}
			if e := (*atlas.Error)(nil); errors.As(err, &e) && atlas.Trouble(err) == nil {
				sum.Detail, err = e.Detail, nil
			} else if err != nil {
				return sum, err
			} else {
				found = got
			}
		}
		if sum.Asked++; found == nil {
			sum.Failed++
			continue
		}
		if err := a.tx(ctx, func(tx *sql.Tx) error { return atlasKeepProbes(ctx, tx, n.id, n.asn, found) }); err != nil {
			return sum, err
		}
		if len(found) > 0 {
			sum.Members++
			sum.Probes += len(found)
		}
	}
	if member == 0 { // who is not asked about any more has none
		_, err = a.DB.ExecContext(ctx, `DELETE FROM atlas_probes WHERE member_id NOT IN (SELECT m.id FROM members m WHERE `+atlasAsked+`)`)
	}
	return sum, err
}

func atlasKeepProbes(ctx context.Context, tx *sql.Tx, member, asn int64, found map[int64]*AtlasProbe) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM atlas_probes WHERE member_id = ?`, member); err != nil {
		return err
	}
	now := platformStamp(platformNow())
	for _, p := range found {
		// The AS number may have changed while RIPE was asked.
		if _, err := tx.ExecContext(ctx, `INSERT INTO atlas_probes (member_id, probe, asn, address_v4, address_v6, ipv4, ipv6, anchor, last_seen_at, read_at)
			SELECT id, ?2, ?3, nullif(?4,''), nullif(?5,''), ?6, ?7, ?8, nullif(?9,''), ?10 FROM members WHERE id = ?1 AND asn = ?3`, member, p.Probe, asn, p.AddressV4, p.AddressV6, p.IPv4, p.IPv6, p.Anchor, p.LastSeen, now); err != nil {
			return err
		}
	}
	return nil
}

func (a *API) atlasProbesJob(ctx context.Context) (string, error) {
	sum, err := a.AtlasReadProbes(ctx, 0)
	switch e := atlas.Trouble(err); {
	case errors.Is(err, errAtlasOff):
		return jobs.Say("atlas_off"), nil
	case e != nil:
		return "", jobs.Fail("atlas_unread", err, e.Detail)
	case err != nil:
		return "", err
	case sum.Asked > 0 && sum.Failed == sum.Asked:
		return "", jobs.Fail("atlas_unread", errors.New(sum.Detail), sum.Detail)
	}
	return jobs.Say("atlas_probes_read", "probes", sum.Probes, "members", sum.Members, "asked", sum.Asked, "failed", sum.Failed), nil
}

// AtlasState is what the pages say above the lists.
type AtlasState struct {
	Ready      bool   `json:"ready"`   // there is a key
	Reading    bool   `json:"reading"` // the probes are being read, or will be in a moment
	Failed     bool   `json:"failed"`  // the last reading
	Raw        string `json:"raw,omitempty"`
	ReadAt     string `json:"readAt"` // empty: never
	Probes     int    `json:"probes"`
	Members    int    `json:"members"` // with a probe
	Asked      int    `json:"asked"`   // members whose network can have some
	Price      int    `json:"price"`   // credits for one measurement
	MaxCredits int    `json:"maxCredits"`
	AtOnce     int    `json:"atOnce"`
	MembersSee bool   `json:"membersSee"`
}

func (a *API) atlasState(w http.ResponseWriter, r *http.Request) error {
	ctx, out := r.Context(), AtlasState{Price: atlas.Credits, AtOnce: atlasAtOnce}
	set, key, err := a.atlasSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	out.Ready, out.MaxCredits, out.MembersSee = key != "", set.MaxCredits, set.MembersSee
	if err := a.DB.QueryRowContext(ctx, `SELECT count(DISTINCT probe), count(DISTINCT member_id), coalesce(max(read_at),''), (SELECT count(*) FROM members m WHERE `+atlasAsked+`) FROM atlas_probes`).Scan(&out.Probes, &out.Members, &out.ReadAt, &out.Asked); err != nil {
		return err
	}
	list, err := jobs.List(ctx, a.DB, platformNow())
	if err != nil {
		return err
	}
	for _, j := range list {
		if j.Name != "atlas-probes" {
			continue
		}
		out.Reading, out.Failed = out.Ready && (j.Running || j.Requested), j.Status == "failed"
		if j.Result != nil && j.Result.Code == "atlas_probes_read" && j.SucceededAt > out.ReadAt {
			out.ReadAt = j.SucceededAt // it may have found none
		}
		if out.Failed && j.Result != nil {
			out.Raw = j.Result.Detail
		}
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) atlasProbes(w http.ResponseWriter, r *http.Request) error {
	q := parseList(r, map[string]string{"member": "m.display_name COLLATE NOCASE", "probe": "b.probe", "asn": "b.asn", "lastSeenAt": "b.last_seen_at"}, "member")
	works := map[string]string{"4": "b.ipv4 = 1", "6": "b.ipv6 = 1", "anchor": "b.anchor = 1"}[r.URL.Query().Get("works")]
	if works == "" {
		works = "1"
	}
	from := ` FROM atlas_probes b JOIN members m ON m.id = b.member_id WHERE (m.display_name LIKE ?1 ESCAPE '\' OR m.short_name LIKE ?1 ESCAPE '\' OR b.probe LIKE ?1 ESCAPE '\' OR 'AS' || b.asn LIKE ?1 ESCAPE '\' OR b.address_v4 LIKE ?1 ESCAPE '\' OR b.address_v6 LIKE ?1 ESCAPE '\') AND ` + works
	page := Page[AtlasProbe]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+from, q.Search).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT b.id, b.probe, m.id, m.display_name, b.asn, coalesce(b.address_v4,''), coalesce(b.address_v6,''), b.ipv4, b.ipv6, b.anchor, coalesce(b.last_seen_at,''), b.read_at`+from+` ORDER BY `+q.Order+`, b.id LIMIT ? OFFSET ?`, q.Search, q.Limit, q.Offset)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, p *AtlasProbe) error {
		return rs.Scan(&p.ID, &p.Probe, &p.MemberID, &p.Member, &p.ASN, &p.AddressV4, &p.AddressV6, &p.IPv4, &p.IPv6, &p.Anchor, &p.LastSeen, &p.ReadAt)
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

// AtlasJobs reads the probes once a week and follows the measurements.
func (a *API) AtlasJobs() []jobs.Job {
	return []jobs.Job{
		{Name: "atlas-probes", When: jobs.Every(7 * 24 * time.Hour), Timeout: 2 * time.Hour, Run: a.atlasProbesJob},
		{Name: "atlas-runs", When: jobs.Every(5 * time.Minute), Run: a.atlasFollow},
	}
}
