package legacy

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Note is one kind of event, with the records it happened to.
type Note struct {
	Text  string
	Count int
	Keys  []string // the first few
}

type notes []*Note

const keysShown = 12

func (n *notes) add(text, key string) {
	i := slices.IndexFunc(*n, func(x *Note) bool { return x.Text == text })
	if i < 0 {
		*n, i = append(*n, &Note{Text: text}), len(*n)
	}
	x := (*n)[i]
	x.Count++
	if key != "" && len(x.Keys) < keysShown {
		x.Keys = append(x.Keys, key)
	}
}

// Table accounts for every row of one source table: Read is always Written
// plus the sum of Skipped.
type Table struct {
	Name, Into    string
	Read, Written int
	Skipped, Warn notes
	Unused        notes // columns that held data and have no counterpart
}

func (t *Table) skipped() (n int) {
	for _, s := range t.Skipped {
		n += s.Count
	}
	return n
}

// Report is what the operator reads before trusting the new system.
type Report struct {
	Source  string
	DryRun  bool
	Failed  bool
	Tables  []*Table
	Rules   []string // route-server rules that act differently from now on
	Notes   []string // about the import as a whole
	Actions []string // what the operator has to do or check

	Settings []string // older settings without a counterpart, and what applies instead
	Skin     []string // files of the exchange's own, and what does their work now
}

func (r *Report) table(name string) *Table {
	for _, t := range r.Tables {
		if t.Name == name {
			return t
		}
	}
	return nil
}

func (n Note) line() string {
	if len(n.Keys) == 0 {
		return fmt.Sprintf("%d × %s", n.Count, n.Text)
	}
	more := ""
	if n.Count > len(n.Keys) {
		more = ", …"
	}
	return fmt.Sprintf("%d × %s (%s%s)", n.Count, n.Text, strings.Join(n.Keys, ", "), more)
}

// Write prints the report as plain text.
func (r *Report) Write(w io.Writer) error {
	b := &strings.Builder{}
	verb := "Imported"
	switch {
	case r.Failed:
		verb = "The import failed and nothing was kept. This is how far it got with"
	case r.DryRun:
		verb = "Dry run, nothing was kept. Read"
	}
	fmt.Fprintf(b, "%s %s.\n\n", verb, r.Source)
	wide := len("Source table")
	into := len("Into")
	for _, t := range r.Tables {
		wide, into = max(wide, len(t.Name)), max(into, len(t.Into))
	}
	fmt.Fprintf(b, "%-*s  %-*s  %9s  %9s  %9s\n", wide, "Source table", into, "Into", "Read", "Written", "Skipped")
	var read, written, skipped int
	for _, t := range r.Tables {
		fmt.Fprintf(b, "%-*s  %-*s  %9d  %9d  %9d\n", wide, t.Name, into, cmp.Or(t.Into, "-"), t.Read, t.Written, t.skipped())
		read, written, skipped = read+t.Read, written+t.Written, skipped+t.skipped()
	}
	fmt.Fprintf(b, "%-*s  %-*s  %9d  %9d  %9d\n", wide, "Total", into, "", read, written, skipped)
	section := func(title string, of func(*Table) notes) {
		first := true
		for _, t := range r.Tables {
			for _, n := range of(t) {
				if first {
					fmt.Fprintf(b, "\n%s\n", title)
					first = false
				}
				fmt.Fprintf(b, "  %s: %s\n", t.Name, n.line())
			}
		}
	}
	section("Skipped, and why", func(t *Table) notes { return t.Skipped })
	section("Changed on the way", func(t *Table) notes { return t.Warn })
	section("Columns that held data but have no counterpart", func(t *Table) notes { return t.Unused })
	for _, s := range []struct {
		title string
		lines []string
	}{{"Notes", r.Notes}, {"Older settings that were set and have no counterpart. This applies instead", r.Settings}, {"Files of your own that changed the older system, and what does their work here", r.Skin}, {"Route-server rules act in their written order from now on. These results change", r.Rules}, {"To do after the import", r.Actions}} {
		if len(s.lines) > 0 {
			fmt.Fprintf(b, "\n%s\n", s.title)
			for _, l := range s.lines {
				fmt.Fprintf(b, "  - %s\n", l)
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
