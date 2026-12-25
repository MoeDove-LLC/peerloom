package registry

import (
	"slices"
	"sort"
	"strings"
)

// Line is one line of a comparison: "=" in both, "-" only in the older text,
// "+" only in the newer one.
type Line struct {
	Op   string `json:"op"`
	Text string `json:"text"`
}

// Diff compares two texts line by line. Spaces do not count, because a registry
// may set them differently. Lines of an object hardly ever repeat, so each is
// matched with its first unused twin, and the longest run of pairs that are in
// the same order on both sides stays.
func Diff(older, newer []string) []Line {
	key := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	where := map[string][]int{}
	for i, s := range older {
		where[key(s)] = append(where[key(s)], i)
	}
	twin := make([]int, len(newer)) // in older, -1 without one
	var ends, last []int            // ends[n] is the newer line that ends the best run of n+1 pairs
	before := make([]int, len(newer))
	for j, s := range newer {
		twin[j], before[j] = -1, -1
		at := where[key(s)]
		if len(at) == 0 {
			continue
		}
		twin[j], where[key(s)] = at[0], at[1:]
		n := sort.SearchInts(last, twin[j])
		if n > 0 {
			before[j] = ends[n-1]
		}
		if n == len(last) {
			last, ends = append(last, twin[j]), append(ends, j)
		} else {
			last[n], ends[n] = twin[j], j
		}
	}
	var kept []int
	if len(ends) > 0 {
		for j := ends[len(ends)-1]; j >= 0; j = before[j] {
			kept = append(kept, j)
		}
	}
	slices.Reverse(kept)
	out := []Line{}
	i, j := 0, 0
	upTo := func(a, b int) {
		for ; i < a; i++ {
			out = append(out, Line{"-", older[i]})
		}
		for ; j < b; j++ {
			out = append(out, Line{"+", newer[j]})
		}
	}
	for _, k := range kept {
		upTo(twin[k], k)
		out = append(out, Line{"=", newer[k]})
		i, j = i+1, j+1
	}
	upTo(len(older), len(newer))
	return out
}

// Changed says whether a comparison found anything.
func Changed(d []Line) bool { return slices.ContainsFunc(d, func(l Line) bool { return l.Op != "=" }) }

func split(text string) []string {
	if text = strings.TrimRight(text, "\n"); text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}
