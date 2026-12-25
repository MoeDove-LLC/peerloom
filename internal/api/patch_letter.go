package api

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/loa"
	"peerloom/internal/settings"
)

// PatchSettings is what an exchange fills in once for its letters and mail.
type PatchSettings struct {
	Exchange     string                   `json:"exchange"` // legal name
	Address      string                   `json:"address"`
	SupportEmail string                   `json:"supportEmail"`
	SupportPhone string                   `json:"supportPhone"`
	Language     string                   `json:"language"`
	ValidDays    int                      `json:"validDays"`
	Terms        string                   `json:"terms"` // empty: the standard conditions
	Footer       string                   `json:"footer"`
	Templates    map[string]PatchTemplate `json:"templates"`         // by "kind.language"; missing: the standard text
	Version      int64                    `json:"version,omitempty"` // see fresh; not stored
}

type PatchTemplate struct {
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

const (
	patchSettingsKey = "patch"
	patchLogoKey     = "patch.logo"
	patchValidDays   = 60
)

func loadPatchSettings(ctx context.Context, q patchQuerier) (PatchSettings, error) {
	set := PatchSettings{Language: loa.English, ValidDays: patchValidDays}
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, patchSettingsKey).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &set)
	} else if errors.Is(err, sql.ErrNoRows) {
		// Until somebody fills it in, the settings of the exchange answer.
		var x settings.Exchange
		x, err = settings.ReadExchange(ctx, q)
		set.Exchange, set.SupportEmail, set.SupportPhone, set.Language = x.LegalName, x.SupportEmail, x.SupportPhone, x.Language
	}
	if set.Templates == nil {
		set.Templates = map[string]PatchTemplate{}
	}
	if err != nil {
		return set, err
	}
	set.Version, err = settingVersion(ctx, q, patchSettingsKey, patchLogoKey)
	return set, err
}

func loadPatchLogo(ctx context.Context, q patchQuerier) ([]byte, error) {
	var raw string
	var logo []byte
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, patchLogoKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &logo)
	}
	return logo, err
}

func (s *PatchSettings) validate(c check) {
	c.line("exchange", &s.Exchange, true, 255)
	c.text("address", &s.Address, false, 500)
	c.email("supportEmail", &s.SupportEmail)
	c.line("supportPhone", &s.SupportPhone, false, 64)
	c.text("terms", &s.Terms, false, 5000)
	c.text("footer", &s.Footer, false, 500)
	patchOneOf(c, "language", s.Language, loa.English, loa.Chinese, loa.Both)
	if s.ValidDays < 1 || s.ValidDays > 365 {
		c["validDays"] = "range"
	}
	if s.Templates == nil {
		s.Templates = map[string]PatchTemplate{}
	}
	for key, t := range s.Templates {
		std, known := patchTemplates[key]
		field := "templates." + key
		if !known {
			c[field] = "choice"
			continue
		}
		c.text(field, &t.Subject, true, 255)
		c.text(field, &t.Text, true, 20000)
		if strings.ContainsAny(t.Subject, "\r\n") {
			c[field] = "one_line"
		}
		if name := patchUnknownPlace(t.Subject + t.Text); name != "" {
			c[field] = "placeholder"
		}
		// Saving the standard text stores nothing, so later improvements arrive.
		if t = (PatchTemplate{t.Subject, t.Text}); t == std {
			delete(s.Templates, key)
		} else {
			s.Templates[key] = t
		}
	}
}

type patchSettingsInput struct {
	PatchSettings
	Logo *string `json:"logo"` // data URL; absent keeps the current one, "" removes it
}

func (a *API) patchLetterRoutes(operator, viewer, public chi.Router) {
	handle(operator, "GET", "/patch/settings", func(w http.ResponseWriter, r *http.Request) error { return a.sendPatchSettings(w, r) })
	handle(operator, "PUT", "/patch/settings", func(w http.ResponseWriter, r *http.Request) error {
		in, logo, err := a.readPatchSettings(w, r)
		if err != nil {
			return err
		}
		ctx := r.Context()
		err = a.tx(ctx, func(tx *sql.Tx) error {
			old, err := loadPatchSettings(ctx, tx)
			if err != nil {
				return err
			}
			before, err := loadPatchLogo(ctx, tx)
			if err != nil {
				return err
			}
			picture := patchPicture(before)
			if err := freshSetting(ctx, tx, in.Version, patchSettingsInput{old, &picture}, patchSettingsKey, patchLogoKey); err != nil {
				return err
			}
			// Whoever has a question about a letter writes to this address.
			if in.SupportEmail != "" && in.SupportEmail != old.SupportEmail && !settings.FullDomain(in.SupportEmail) {
				return httpx.Invalid(map[string]string{"supportEmail": "email_domain"})
			}
			in.Version = 0
			for key, v := range map[string]any{patchSettingsKey: in.PatchSettings, patchLogoKey: logo} {
				b, err := json.Marshal(v)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_by) VALUES (?1, ?2, ?3) ON CONFLICT (key) DO UPDATE SET value = ?2, updated_by = ?3, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE value IS NOT ?2`, key, string(b), identity.From(ctx).UserID); err != nil {
					return err
				}
			}
			type entry struct {
				PatchSettings
				LogoBytes int `json:"logoBytes"`
			}
			return audit(ctx, tx, "update", "patch_settings", 0, 0, "Letters and mail for cross-connects", entry{old, len(before)}, entry{in.PatchSettings, len(logo)})
		})
		if err != nil {
			return err
		}
		return a.sendPatchSettings(w, r)
	})
	// Shows unsaved settings on a sample letter.
	handle(operator, "POST", "/patch/settings/preview", func(w http.ResponseWriter, r *http.Request) error {
		in, logo, err := a.readPatchSettings(w, r)
		if err != nil {
			return err
		}
		today, err := a.today(r.Context(), a.DB)
		if err != nil {
			return err
		}
		two := 2
		p := PatchPort{ID: 42, Reference: patchReference(42), fullName: "Example Networks Ltd", Facility: "North Campus", Rack: "R-12", RackColo: "R-12", Panel: "PP-3", PanelColo: "PP-3", Name: patchName("F", 1, &two), PairNumber: &two, DuplexNumber: 1, numbering: "duplex", Cable: "smf", Connector: "lc",
			code: strings.Repeat("0", 25), today: today, State: patchAwaiting, MemberID: new(int64)}
		p.Letter = p.letter(in.ValidDays)
		letter, err := a.patchLetter(p, in.PatchSettings, logo)
		if err != nil {
			return err
		}
		letter.Sample = true
		pdf, err := loa.Render(letter)
		if err != nil {
			return err
		}
		patchDownload(w, "sample.pdf", "application/pdf", "inline")
		_, err = w.Write(pdf)
		return err
	})
	handle(operator, "POST", "/patch/ports/{id}/letter", a.renewPatchLetter)
	handle(viewer, "GET", "/patch/ports/{id}/letter", a.downloadPatchLetter)
	handle(public, "GET", "/patch/letters/{id}/{code}", a.checkPatchLetter)
}

// patchPicture is the logo as a data URL.
func patchPicture(logo []byte) string {
	if len(logo) == 0 {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(logo)
}

func (a *API) sendPatchSettings(w http.ResponseWriter, r *http.Request) error {
	set, err := loadPatchSettings(r.Context(), a.DB)
	if err != nil {
		return err
	}
	logo, err := loadPatchLogo(r.Context(), a.DB)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"settings": set, "logo": patchPicture(logo), "standard": patchTemplates, "placeholders": patchPlaces})
}

func (a *API) readPatchSettings(w http.ResponseWriter, r *http.Request) (in patchSettingsInput, logo []byte, err error) {
	if err := httpx.Decode(w, r, &in); err != nil {
		return in, nil, err
	}
	c := check{}
	in.validate(c)
	if in.Logo == nil {
		if logo, err = loadPatchLogo(r.Context(), a.DB); err != nil {
			return in, nil, err
		}
	} else if *in.Logo != "" {
		_, data, ok := strings.Cut(*in.Logo, ";base64,")
		raw, err := base64.StdEncoding.DecodeString(data)
		if ok && err == nil {
			logo, err = loa.Logo(raw)
		}
		if !ok || err != nil {
			c["logo"] = "picture"
		}
	}
	return in, logo, c.err()
}

// patchLetter gathers the content of a letter. The caller has made sure that
// the port has one.
func (a *API) patchLetter(p PatchPort, set PatchSettings, logo []byte) (loa.Letter, error) {
	issued, err := time.Parse(time.DateOnly, p.Letter.IssuedOn)
	if err != nil {
		return loa.Letter{}, err
	}
	expires, err := time.Parse(time.DateOnly, p.Letter.ExpiresOn)
	if err != nil {
		return loa.Letter{}, err
	}
	say := patchSay(set.Language)
	return loa.Letter{
		Language: set.Language, Reference: p.Reference, Exchange: set.Exchange, Address: set.Address, Member: p.fullName, Issued: issued, Expires: expires, Facility: p.Facility, Rack: patchRackName(p), Panel: patchPanelName(p),
		Port: patchPortName(p, say), Cable: say("cable."+p.Cable) + ", " + say("connector."+p.Connector), Email: set.SupportEmail, Phone: set.SupportPhone, Terms: set.Terms, Footer: set.Footer,
		URL: a.BaseURL + "/patch-panel-port/" + strconv.FormatInt(p.ID, 10) + "/loa/verify/" + p.code, Logo: logo,
	}, nil
}

// patchRackName and patchPanelName use the facility's own names first, since
// that is what its staff find on the floor, and add ours when it differs.
func patchRackName(p PatchPort) string {
	if p.RackColo == "" {
		return p.Rack
	}
	return patchBoth(p.RackColo, p.Rack)
}
func patchPanelName(p PatchPort) string { return patchBoth(p.PanelColo, p.Panel) }

func patchBoth(theirs, ours string) string {
	if strings.EqualFold(theirs, ours) || ours == "" {
		return theirs
	}
	return theirs + " (" + ours + ")"
}

func patchPortName(p PatchPort, say func(string) string) string {
	if p.PairNumber == nil || p.numbering != "duplex" {
		return p.Name
	}
	return p.Name + " (" + say("duplex") + " " + strconv.Itoa(p.DuplexNumber) + ")"
}

func (a *API) renderPatchLetter(ctx context.Context, p PatchPort) ([]byte, string, error) {
	set, err := loadPatchSettings(ctx, a.DB)
	if err != nil {
		return nil, "", err
	}
	logo, err := loadPatchLogo(ctx, a.DB)
	if err != nil {
		return nil, "", err
	}
	letter, err := a.patchLetter(p, set, logo)
	if err != nil {
		return nil, "", err
	}
	pdf, err := loa.Render(letter)
	return pdf, "LoA-" + p.Reference + "-" + p.Letter.IssuedOn + ".pdf", err
}

var errPatchNoLetter = &httpx.Error{Status: 409, Code: "no_letter", Message: "This port has no letter of authority"}
var errPatchLetterExpired = &httpx.Error{Status: 409, Code: "letter_expired", Message: "This letter has expired. Issue it again first"}

// downloadPatchLetter sends the PDF. Members get it while it is useful, that is
// until the cross-connect is in place; operators as long as the port is taken.
func (a *API) downloadPatchLetter(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	p, err := getPatchPort(r.Context(), a.DB, id)
	if err != nil {
		return err
	}
	who := identity.From(r.Context())
	if who.Role != identity.Operator && (p.MemberID == nil || !who.CanSee(*p.MemberID)) {
		slog.Warn("letter of authority refused", "port", id, "user", who.UserID)
		return httpx.NotFound("Cross-connect")
	}
	if p.Letter == nil || (who.Role != identity.Operator && p.State != patchAwaiting) {
		return errPatchNoLetter
	}
	if p.Letter.Expired && who.Role != identity.Operator {
		return errPatchLetterExpired
	}
	pdf, name, err := a.renderPatchLetter(r.Context(), p)
	if err != nil {
		return err
	}
	how := "attachment"
	if r.URL.Query().Has("inline") {
		how = "inline"
	}
	patchDownload(w, name, "application/pdf", how)
	w.Header().Set("Content-Length", strconv.Itoa(len(pdf)))
	_, err = w.Write(pdf)
	return err
}

// renewPatchLetter starts the validity again and withdraws the earlier letter.
func (a *API) renewPatchLetter(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		p, err := getPatchPort(ctx, tx, id)
		if err != nil {
			return err
		}
		if p.State != patchAwaiting || p.MemberID == nil {
			return errPatchNoLetter
		}
		if err := patchIssue(ctx, tx, p.ID); err != nil {
			return err
		}
		before := any(nil)
		if p.Letter != nil {
			before = map[string]string{"issuedOn": p.Letter.IssuedOn}
		}
		return audit(ctx, tx, "issue_letter", "patch_port", p.ID, *p.MemberID, patchLabel(p), before, map[string]string{"issuedOn": p.today})
	})
	if err != nil {
		return err
	}
	return a.sendPatchPort(w, r, id)
}

// PatchCheck is the public answer about a letter. It never names the member.
type PatchCheck struct {
	Result       string `json:"result"` // valid, connected, expired, withdrawn or invalid
	Reference    string `json:"reference,omitempty"`
	IssuedOn     string `json:"issuedOn,omitempty"`
	ExpiresOn    string `json:"expiresOn,omitempty"`
	Facility     string `json:"facility,omitempty"`
	Rack         string `json:"rack,omitempty"`
	Panel        string `json:"panel,omitempty"`
	Port         string `json:"port,omitempty"`
	DuplexNumber int    `json:"duplexNumber,omitempty"`
	Cable        string `json:"cable,omitempty"`
	Connector    string `json:"connector,omitempty"`
	Exchange     string `json:"exchange"`
	SupportEmail string `json:"supportEmail"`
	SupportPhone string `json:"supportPhone"`
}

func (a *API) checkPatchLetter(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	ip := a.ID.ClientIP(r)
	if !patchChecks.allow(ip, time.Now()) {
		w.Header().Set("Retry-After", "60")
		return &httpx.Error{Status: 429, Code: "slow_down", Message: "Too many checks. Try again in a minute"}
	}
	ctx := r.Context()
	set, err := loadPatchSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	out := PatchCheck{Result: "invalid", Exchange: set.Exchange, SupportEmail: set.SupportEmail, SupportPhone: set.SupportPhone}
	id, idErr := idParam(r)
	var p PatchPort
	if idErr == nil {
		// Only the port that is printed on the letter counts, not its pair.
		err = p.scan(a.DB.QueryRowContext(ctx, `SELECT `+patchColumns+patchTables+` WHERE pp.pair_of_id IS NULL AND pp.id = ?`, id))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	// A port that does not exist and a wrong code look the same from outside.
	if p.code == "" || subtle.ConstantTimeCompare([]byte(p.code), []byte(chi.URLParam(r, "code"))) != 1 {
		slog.Warn("letter of authority check failed", "port", id, "ip", ip)
		return httpx.JSON(w, 200, out)
	}
	p.finish(set.ValidDays)
	switch {
	case p.Letter == nil || p.State == patchCeasing:
		out.Result = "withdrawn"
	case p.State == patchConnected:
		out.Result = "connected"
	case p.Letter.Expired:
		out.Result = "expired"
	default:
		out.Result = "valid"
	}
	out.Reference = p.Reference
	if p.Letter != nil {
		out.IssuedOn, out.ExpiresOn = p.Letter.IssuedOn, p.Letter.ExpiresOn
	}
	out.Facility, out.Rack, out.Panel, out.Port, out.Cable, out.Connector = p.Facility, patchRackName(p), patchPanelName(p), p.Name, p.Cable, p.Connector
	if p.PairNumber != nil && p.numbering == "duplex" {
		out.DuplexNumber = p.DuplexNumber
	}
	return httpx.JSON(w, 200, out)
}

// patchLimiter allows each address a number of checks per minute.
type patchLimiter struct {
	mu    sync.Mutex
	limit int
	until time.Time
	seen  map[string]int
}

var patchChecks = &patchLimiter{limit: 30}

func (l *patchLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.After(l.until) { // starting over also keeps the map small
		l.until, l.seen = now.Add(time.Minute), map[string]int{}
	}
	l.seen[ip]++
	return l.seen[ip] <= l.limit
}
