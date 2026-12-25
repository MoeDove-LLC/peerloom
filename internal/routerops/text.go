// Package routerops follows what happens to a router's configuration after it
// was generated: what the router fetched, whether it reported success, and how
// that text differs from what would be generated now.
package routerops

import (
	"regexp"
	"slices"
	"strings"
)

var password = regexp.MustCompile(`(password\s+")[^"\n]*(")`)

// Mask hides BGP passwords. Everything shown to a person goes through it.
func Mask(s string) string { return password.ReplaceAllString(s, "${1}********${2}") }

const generated = "# Generated:"

// Same tells whether a router would skip its reload: scripts ignore lines that
// start with #.
func Same(a, b string) bool {
	return slices.Equal(effective(a), effective(b))
}

func effective(s string) []string {
	return slices.DeleteFunc(strings.Split(s, "\n"), func(l string) bool { return strings.HasPrefix(l, "#") || strings.TrimSpace(l) == "" })
}

// Line is one line of a diff. Op is " ", "+" or "-"; Old and New are line
// numbers, 0 where the line does not exist.
type Line struct {
	Op   string `json:"op"`
	Old  int    `json:"old"`
	New  int    `json:"new"`
	Text string `json:"text"`
}

type Diff struct {
	Hunks     [][]Line `json:"hunks"`
	Added     int      `json:"added"`
	Removed   int      `json:"removed"`
	Truncated bool     `json:"truncated"` // more changes exist than are listed
}

const (
	around   = 3    // unchanged lines shown on each side of a change
	maxLines = 4000 // more than a person will read
	maxEdits = 2000 // beyond this the texts have little in common
)

// Compare returns the changed lines with passwords hidden. The comparison
// itself sees them, so a changed password still shows as a changed line.
func Compare(old, cur string) Diff {
	a, b := lines(old), lines(cur)
	d := Diff{Hunks: [][]Line{}}
	var all []Line
	i, j := 0, 0
	keep := func(n int) {
		for range n {
			all = append(all, Line{" ", i + 1, j + 1, b[j]})
			i++
			j++
		}
	}
	for _, m := range match(a, b) {
		for ; i < m[0]; i++ {
			all = append(all, Line{"-", i + 1, 0, a[i]})
			d.Removed++
		}
		for ; j < m[1]; j++ {
			all = append(all, Line{"+", 0, j + 1, b[j]})
			d.Added++
		}
		keep(m[2])
	}
	last := -1 // index of the last line already in a hunk
	shown := 0
	for k := 0; k < len(all); k++ {
		if all[k].Op == " " {
			continue
		}
		end := k
		for n := k; n < len(all) && n <= end+2*around; n++ {
			if all[n].Op != " " {
				end = n
			}
		}
		from, to := max(last+1, k-around), min(len(all), end+around+1)
		if shown+to-from > maxLines {
			to, d.Truncated = from+maxLines-shown, true
		}
		hunk := slices.Clone(all[from:to])
		for n := range hunk {
			hunk[n].Text = Mask(hunk[n].Text)
		}
		if len(hunk) > 0 {
			d.Hunks = append(d.Hunks, hunk)
		}
		if d.Truncated {
			break
		}
		shown += to - from
		last, k = to-1, to-1
	}
	return d
}

func lines(s string) []string {
	return slices.DeleteFunc(strings.Split(strings.TrimRight(s, "\n"), "\n"), func(l string) bool { return strings.HasPrefix(l, generated) })
}

// match lists common runs as {start in a, start in b, length}, ending with an
// empty run at the end of both. It is Myers' shortest edit script, given up
// for a plain replacement when the texts differ too much.
func match(a, b []string) [][3]int {
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	end := 0
	for end < len(a)-head && end < len(b)-head && a[len(a)-1-end] == b[len(b)-1-end] {
		end++
	}
	runs := [][3]int{{0, 0, head}}
	x, y := a[head:len(a)-end], b[head:len(b)-end]
	for _, m := range middle(x, y) {
		runs = append(runs, [3]int{m[0] + head, m[1] + head, m[2]})
	}
	return append(runs, [3]int{len(a) - end, len(b) - end, end})
}

func middle(a, b []string) (runs [][3]int) {
	limit := min(len(a)+len(b), maxEdits)
	reach := make([]int32, 2*limit+3)
	at := func(k int) *int32 { return &reach[k+limit+1] }
	var steps [][]int32
	for d := 0; d <= limit; d++ {
		steps = append(steps, slices.Clone(reach[limit+1-d:limit+2+d]))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || k != d && *at(k - 1) < *at(k + 1) {
				x = int(*at(k + 1))
			} else {
				x = int(*at(k - 1)) + 1
			}
			for x < len(a) && x-k < len(b) && a[x] == b[x-k] {
				x++
			}
			*at(k) = int32(x)
			if x >= len(a) && x-k >= len(b) {
				return trace(a, b, steps, d)
			}
		}
	}
	return nil
}

func trace(a, b []string, steps [][]int32, d int) (runs [][3]int) {
	x, y := len(a), len(b)
	for ; d > 0; d-- {
		// steps[d] is the state before round d, indexed from diagonal -d.
		at := func(k int) int { return int(steps[d][k+d]) }
		k, from := x-y, 0
		if k == -d || k != d && at(k-1) < at(k+1) {
			from = k + 1
		} else {
			from = k - 1
		}
		px := at(from)
		py := px - from
		start := px
		if from == k-1 {
			start++
		}
		if x > start {
			runs = append(runs, [3]int{start, start - k, x - start})
		}
		x, y = px, py
	}
	if x > 0 {
		runs = append(runs, [3]int{0, 0, x})
	}
	slices.Reverse(runs)
	return runs
}

var session = regexp.MustCompile(`(?m)^protocol bgp (\w+) \{\n  description "([^"\n]*)"`)

// Sessions names the BGP sessions of a config, by protocol name.
func Sessions(conf string) map[string]string {
	out := map[string]string{}
	for _, m := range session.FindAllStringSubmatch(conf, -1) {
		out[m[1]] = m[2]
	}
	return out
}
