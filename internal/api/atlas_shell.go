package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"peerloom/internal/httpx"
)

// AtlasFromShell starts a run from the shell of the server, or only says what it
// would be. Without AS numbers everybody on the VLAN with a probe takes part. The
// error is a sentence for whoever typed the command.
func (a *API) AtlasFromShell(ctx context.Context, in AtlasStart, asns []int64, start bool) (id int64, p AtlasPlan, err error) {
	can := []AtlasMember{}
	if in.Family == 4 || in.Family == 6 {
		if can, err = atlasCanJoin(ctx, a.DB, in.VLANID, in.Family); err != nil {
			return 0, p, err
		}
	}
	for _, x := range can {
		if len(asns) == 0 || slices.Contains(asns, x.ASN) {
			in.Members = append(in.Members, x.ID)
		}
	}
	for _, n := range asns {
		if !slices.ContainsFunc(can, func(x AtlasMember) bool { return x.ASN == n }) {
			return 0, p, fmt.Errorf("AS%d has no probe that works for IPv%d, or is not on this VLAN", n, in.Family)
		}
	}
	if start {
		id, p, err = a.AtlasBegin(ctx, in, "shell")
	} else {
		p, err = a.AtlasPrepare(ctx, a.DB, in)
	}
	if e := (*httpx.Error)(nil); errors.As(err, &e) && len(e.Fields) > 0 {
		var said []string
		for _, field := range slices.Sorted(maps.Keys(e.Fields)) {
			said = append(said, map[string]string{"family.required": "--family is 4 or 6", "vlanId.required": "--vlan is the number of a VLAN that is not private, as in the address of its page",
				"at.atlas_time": "--at is a time such as 2026-01-31T22:00:00Z", "at.atlas_past": "--at lies in the past", "at.atlas_far": "--at is more than a year away",
				"members.atlas_two": "a run needs two members on the VLAN whose probes work for the protocol", "members.atlas_expensive": "this costs more credits than the settings allow for one run", "members.atlas_same": "the same run is open already, see the command atlas runs",
			}[field+"."+e.Fields[field]])
		}
		err = errors.New(strings.Join(said, "; "))
	} else if e != nil {
		err = errors.New(e.Message)
	}
	return id, p, err
}
