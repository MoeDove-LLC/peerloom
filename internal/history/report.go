package history

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"
)

// Report says what was found, what became of it, and why the rest was left out.
type Report struct {
	Dry   bool
	Lines []*Line
	Left  []*Left
	Notes []string
	from  []string // what was read
}

// Line sums up the series of one kind.
type Line struct {
	What          string
	Files, Series int
	Added         int   // new values
	Full          int   // series to which nothing was added
	Since         int64 // begin of the oldest value in the files
}

// Left is a reason, and the files it kept out.
type Left struct {
	Why   string
	Count int      // files
	Files []string // the first few names
	names int
}

const filesShown = 5

func (r *Report) read(what, dir string, files int) {
	unit := "files"
	if files == 1 {
		unit = "file"
	}
	r.from = append(r.from, fmt.Sprintf("%d %s of %s in %s", files, unit, what, dir))
}

func (r *Report) leave(why, file string) { r.leaveAll(why, file, 1) }

// leaveAll names several files at once, by what their names have in common.
func (r *Report) leaveAll(why, file string, files int) {
	i := slices.IndexFunc(r.Left, func(l *Left) bool { return l.Why == why })
	if i < 0 {
		r.Left, i = append(r.Left, &Left{Why: why}), len(r.Left)
	}
	l := r.Left[i]
	l.Count += files
	if l.names++; len(l.Files) < filesShown {
		l.Files = append(l.Files, file)
	}
}

func (r *Report) count(what string, files, added int, since int64) {
	i := slices.IndexFunc(r.Lines, func(l *Line) bool { return l.What == what })
	if i < 0 {
		r.Lines, i = append(r.Lines, &Line{What: what, Since: math.MaxInt64}), len(r.Lines)
	}
	l := r.Lines[i]
	l.Files, l.Series, l.Added, l.Since = l.Files+files, l.Series+1, l.Added+added, min(l.Since, since)
	if added == 0 {
		l.Full++
	}
}

func (r *Report) added() (n int) {
	for _, l := range r.Lines {
		n += l.Added
	}
	return n
}

// Write prints the report as plain text.
func (r *Report) Write(w io.Writer) error {
	b := &strings.Builder{}
	verb := "Read"
	if r.Dry {
		verb = "Dry run, nothing was kept. Read"
	}
	fmt.Fprintf(b, "%s %s.\n", verb, strings.Join(r.from, " and "))
	wide := len("Traffic of")
	for _, l := range r.Lines {
		wide = max(wide, len(l.What))
	}
	if len(r.Lines) > 0 {
		fmt.Fprintf(b, "\n%-*s  %7s  %7s  %10s  %s\n", wide, "Traffic of", "Files", "Series", "New values", "Oldest")
	}
	full := 0
	for _, l := range r.Lines {
		fmt.Fprintf(b, "%-*s  %7d  %7d  %10d  %s\n", wide, l.What, l.Files, l.Series, l.Added, time.Unix(l.Since, 0).UTC().Format(time.DateOnly))
		full += l.Full
	}
	if len(r.Left) > 0 {
		b.WriteString("\nLeft out, and why\n")
	}
	for _, l := range r.Left {
		more := ""
		if l.names > len(l.Files) {
			more = ", …"
		}
		fmt.Fprintf(b, "  - %d × %s (%s%s)\n", l.Count, l.Why, strings.Join(l.Files, ", "), more)
	}
	notes := slices.Clone(r.Notes)
	if full > 0 {
		notes = append(notes, fmt.Sprintf("Nothing was new for %d series. They were imported before, or their files hold nothing from the time before Peerloom began to measure.", full))
	}
	if r.added() > 0 {
		notes = append(notes, "Only what lies before the first value that Peerloom measured itself comes over. Its own values stay as they are.")
	}
	if len(notes) > 0 {
		b.WriteString("\nNotes\n")
	}
	for _, n := range notes {
		fmt.Fprintf(b, "  - %s\n", n)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
