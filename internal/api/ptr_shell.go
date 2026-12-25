package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"peerloom/internal/cloudflare"
	"peerloom/internal/settings"
)

// The PTR records from the shell, for scripts and for the time when the web
// server does not run. The words are English there.

// ptrShellTrouble says in a sentence what the pages say in their own texts.
var ptrShellTrouble = map[string]string{
	"token_wrong": "Cloudflare does not know this token. Enter it again under Administration, Reverse DNS", "token_disabled": "the token is disabled at Cloudflare", "token_expired": "the token has run out. Make a new one at Cloudflare",
	"denied": "Cloudflare does not accept the token for this", "no_zone_right": "the token has no right to see zones. It needs Zone, Zone, Read", "no_read": "the token has no right to read the records of this zone", "no_write": "the token has no right to change the records of this zone. It needs Zone, DNS, Edit",
	"busy": "Cloudflare asks for a pause because of too many requests", "unreachable": "Cloudflare cannot be reached", "trouble": "Cloudflare has a failure of its own", "unreadable": "the answer of Cloudflare was not complete", "spent": "there is more to do than fits into one run. Run the command again",
}

func ptrShellError(err error) error {
	e := (*cloudflare.Error)(nil)
	if !errors.As(err, &e) {
		return err
	}
	said := ptrShellTrouble[e.Code]
	if said == "" {
		said = e.Code
	}
	if e.Detail != "" {
		said += "\n  " + e.Detail
	}
	return errors.New(said)
}

// PTRStatus prints what the last comparison found. It asks nobody.
func (a *API) PTRStatus(ctx context.Context, w io.Writer) error {
	page, err := a.ptrRead(ctx)
	if err != nil {
		return err
	}
	if !page.Settings.HasToken {
		fmt.Fprintln(w, "No token for Cloudflare is stored. Enter one under Administration, Reverse DNS")
		return nil
	}
	fmt.Fprintf(w, "Last comparison: %s\n", a.ptrWhen(ctx, page.AskedAt))
	if page.Problem != "" {
		fmt.Fprintln(w, "It failed:", ptrShellError(&cloudflare.Error{Code: page.Problem, Detail: page.Detail}))
	}
	any := false
	for _, s := range page.Subnets {
		if s.ID == 0 {
			continue
		}
		any = true
		n := s.Counts
		fmt.Fprintf(w, "%s, %s: %d in step, %d waiting, %d failed, %d in conflict, %d left to others, %d unknown here\n", s.VLAN, s.Prefix, n["ok"], n["waiting"], n["failed"], n["conflict"], n["left"], n["unknown"])
		switch s.Problem {
		case "no_zone":
			fmt.Fprintf(w, "  No zone at Cloudflare for %s\n", s.Detail)
		case "pending":
			fmt.Fprintf(w, "  Not active yet at Cloudflare: %s\n", s.Detail)
		case "overlap":
			fmt.Fprintf(w, "  %s has the same addresses and was switched on first\n", s.Detail)
		}
		if s.Held > 0 {
			fmt.Fprintf(w, "  %d records are about to be deleted. Answer under Administration, Reverse DNS\n", s.Held)
		}
		if s.Ending {
			fmt.Fprintln(w, "  Switched off, its records are being removed")
		}
	}
	if !any {
		fmt.Fprintln(w, "No subnet is switched on")
	}
	return nil
}

// PTRRun compares with Cloudflare and prints what is not in step. With apply it
// puts that right first. It returns whether everything is in step now.
func (a *API) PTRRun(ctx context.Context, w io.Writer, apply bool) (bool, error) {
	out, err := a.ptrWork(ctx, 10*time.Minute, apply)
	for _, s := range out.subnets {
		fmt.Fprintf(w, "%s, %s\n", s.vlan, s.text)
		for _, f := range s.found {
			if f.state == "ok" || f.state == "left" || f.state == "unknown" && apply {
				continue
			}
			line := f.state
			if f.step != "" {
				line += ", " + f.step
			}
			switch line = fmt.Sprintf("  %-18s %s", line, f.addr); {
			case f.here != "" && len(f.there) > 0:
				line += fmt.Sprintf("  here %s, there %s", f.here, strings.Join(f.there, ", "))
			case f.here != "":
				line += "  " + f.here
			default:
				line += "  " + strings.Join(f.there, ", ")
			}
			if f.reason != "" {
				line += "  (" + strings.TrimSpace(f.reason+" "+f.detail) + ")"
			}
			fmt.Fprintln(w, line)
		}
	}
	if err != nil {
		return false, ptrShellError(err)
	}
	if len(out.subnets) == 0 {
		fmt.Fprintln(w, "No subnet is switched on")
		return true, nil
	}
	if apply {
		fmt.Fprintf(w, "%d added, %d changed, %d removed, %d taken over as they were\n", out.added, out.changed, out.removed, out.taken)
	}
	fmt.Fprintf(w, "%d in step, %d waiting, %d failed, %d in conflict\n", out.same, out.waiting, out.failed, out.conflicts)
	return out.waiting+out.failed+out.conflicts == 0, nil
}

// ptrWhen is a time as the exchange counts it.
func (a *API) ptrWhen(ctx context.Context, at string) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return "never"
	}
	if x, err := settings.ReadExchange(ctx, a.DB); err == nil {
		if z, err := time.LoadLocation(x.TimeZone); err == nil {
			t = t.In(z)
		}
	}
	return t.Format("2006-01-02 15:04 MST")
}
