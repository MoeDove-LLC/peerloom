package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// portsRoutes registers ports, VLANs, addresses, MAC addresses, core links and
// sFlow targets. A member reads its own ports; portsOwn decides which those are.
func (a *API) portsRoutes(operator, manager, viewer, public chi.Router) {
	handle(viewer, "GET", "/ports", a.portsList)
	handle(viewer, "GET", "/ports/{id}", a.portsGet)
	// Managers change MAC addresses on their own ports while the setting allows it.
	// The setting decides who at a member may do this.
	handle(viewer, "POST", "/ports/{id}/vlans/{sub}/macs", a.portsMACAdd)
	handle(viewer, "DELETE", "/ports/{id}/vlans/{sub}/macs/{mac}", a.portsMACRemove)
	handle(manager, "POST", "/ports/{id}/vlans/{sub}/reveal", a.portsReveal)

	handle(operator, "GET", "/ports/options", a.portsOptions)
	handle(operator, "GET", "/ports/switch-ports", a.portsSwitchPorts)
	handle(operator, "GET", "/ports/suggest", a.portsSuggest)
	handle(operator, "GET", "/ports/settings", func(w http.ResponseWriter, r *http.Request) error {
		s, err := portsSettings(r.Context(), a.DB)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, s)
	})
	handle(operator, "PUT", "/ports/settings", a.portsSaveSettings)
	handle(operator, "POST", "/ports", func(w http.ResponseWriter, r *http.Request) error { return a.portsTurnUp(w, r, false) })
	handle(operator, "POST", "/ports/plan", func(w http.ResponseWriter, r *http.Request) error { return a.portsTurnUp(w, r, true) })
	handle(operator, "PUT", "/ports/{id}", a.portsUpdate)
	handle(operator, "GET", "/ports/{id}/removal", a.portsRemoval)
	handle(operator, "DELETE", "/ports/{id}", a.portsDelete)
	handle(operator, "POST", "/ports/{id}/links", func(w http.ResponseWriter, r *http.Request) error { return a.portsSaveLink(w, r, false) })
	handle(operator, "PUT", "/ports/{id}/links/{sub}", func(w http.ResponseWriter, r *http.Request) error { return a.portsSaveLink(w, r, true) })
	handle(operator, "DELETE", "/ports/{id}/links/{sub}", a.portsDeleteLink)
	handle(operator, "POST", "/ports/{id}/vlans", func(w http.ResponseWriter, r *http.Request) error { return a.portsSaveVLAN(w, r, false) })
	handle(operator, "PUT", "/ports/{id}/vlans/{sub}", func(w http.ResponseWriter, r *http.Request) error { return a.portsSaveVLAN(w, r, true) })
	handle(operator, "DELETE", "/ports/{id}/vlans/{sub}", a.portsDeleteVLAN)
	handle(operator, "POST", "/ports/{id}/vlans/{sub}/copy", a.portsCopyVLAN)
	handle(operator, "GET", "/ports/{id}/state", a.portsStatePreview)
	handle(operator, "POST", "/ports/{id}/state", a.portsStateChange)
	handle(operator, "POST", "/ports/{id}/sflow-targets", a.portsSaveSflow)
	handle(operator, "PUT", "/ports/{id}/sflow-targets/{sub}", a.portsSaveSflow)
	handle(operator, "DELETE", "/ports/{id}/sflow-targets/{sub}", a.portsDeleteSflow)
	handle(operator, "GET", "/sflow-targets", a.portsListSflow)

	handle(operator, "GET", "/macs", a.portsMACList)
	handle(operator, "GET", "/oui", a.portsOUIStatus)
	handle(operator, "PUT", "/oui", a.portsOUIUpload)
	handle(operator, "POST", "/oui/refresh", a.portsOUIRefresh)
	handle(operator, "GET", "/oui/{mac}", a.portsOUILookup)

	a.portsVLANRoutes(operator)
	a.portsCoreRoutes(operator)
	// Scripts may send an API key here instead of signing in.
	a.portsMACsV4(public.With(a.ID.LoadKey))
}

// PortSettings are the exchange-wide rules for ports, stored as one setting.
type PortSettings struct {
	MemberMACs       string `json:"memberMacs"` // who at a member may edit the MAC addresses of its ports, see memberMACs
	MinMACs          int    `json:"minMacs"`
	MaxMACs          int    `json:"maxMacs"`
	LAGFirst         int    `json:"lagFirst"`
	LAGLast          int    `json:"lagLast"`
	HostnameRequired bool   `json:"hostnameRequired"`
	HostnameDomain   string `json:"hostnameDomain"` // suggested names end in this
	LearnedMACDays   int    `json:"learnedMacDays"`
	VendorDownload   bool   `json:"vendorDownload"`    // fetch the IEEE's list of card makers every week
	Version          int64  `json:"version,omitempty"` // see fresh; not stored
}

// memberMACs says whether somebody with this role at a member may edit the MAC
// addresses of its ports.
func (s PortSettings) memberMACs(role identity.Role) bool {
	return s.MemberMACs == "everyone" || s.MemberMACs == "managers" && role.AtLeast(identity.Manager)
}

// noSwap says that members may change MAC addresses but could never replace a
// network card: the new address goes in before the old one goes out.
func (s PortSettings) noSwap() bool {
	return s.MemberMACs != "off" && s.MinMACs > 0 && s.MaxMACs <= s.MinMACs
}

type portsQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func portsSettings(ctx context.Context, q portsQuerier) (PortSettings, error) {
	s := PortSettings{MemberMACs: "off", MinMACs: 1, MaxMACs: 2, LAGFirst: 1, LAGLast: 999, LearnedMACDays: 30}
	var raw string
	var version int64
	err := q.QueryRowContext(ctx, `SELECT value, version FROM settings WHERE key = 'ports'`).Scan(&raw, &version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return s, err
	}
	if err == nil {
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			return s, err
		}
	}
	s.Version = version + 1 // as settingVersion counts
	return s, nil
}

func (a *API) portsSaveSettings(w http.ResponseWriter, r *http.Request) error {
	var in PortSettings
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	between := func(field string, v, low, high int) {
		if v < low || v > high {
			c[field] = "range"
		}
	}
	between("minMacs", in.MinMACs, 0, 100)
	between("maxMacs", in.MaxMACs, max(in.MinMACs, 1), 100)
	between("lagFirst", in.LAGFirst, 1, 65535)
	between("lagLast", in.LAGLast, in.LAGFirst, 65535)
	between("learnedMacDays", in.LearnedMACDays, 1, 3650)
	membersOneOf(c, "memberMacs", in.MemberMACs, []string{"off", "managers", "everyone"})
	in.HostnameDomain = strings.Trim(strings.TrimSpace(in.HostnameDomain), ".")
	if in.HostnameDomain != "" && !portsHostname(in.HostnameDomain) {
		c["hostnameDomain"] = "hostname"
	}
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	err := a.tx(ctx, func(tx *sql.Tx) error {
		before, err := portsSettings(ctx, tx)
		if err != nil {
			return err
		}
		if err := freshSetting(ctx, tx, in.Version, before, "ports"); err != nil {
			return err
		}
		kept := in.MemberMACs == before.MemberMACs && in.MinMACs == before.MinMACs && in.MaxMACs == before.MaxMACs
		if in.noSwap() && !kept {
			return portsField("maxMacs", "above_minimum")
		}
		in.Version = 0
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_by) VALUES ('ports', ?1, ?3) ON CONFLICT (key) DO UPDATE SET value = ?1, updated_at = ?2, updated_by = ?3 WHERE value IS NOT ?1`, string(raw), portsNow(), identity.From(ctx).UserID); err != nil {
			return err
		}
		if in.Version, err = settingVersion(ctx, tx, "ports"); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "settings", 0, 0, "ports", before, in)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, in)
}

func portsNow() string { return time.Now().UTC().Format(time.RFC3339) }

// portsParam reads a numeric path parameter.
func portsParam(r *http.Request, name string) (int64, error) {
	n, err := strconv.ParseInt(chi.URLParam(r, name), 10, 64)
	if err != nil || n < 1 {
		return 0, httpx.NotFound("Record")
	}
	return n, nil
}

func portsInt(r *http.Request, name string) int64 {
	n, _ := strconv.ParseInt(r.URL.Query().Get(name), 10, 64)
	return n
}

var errPortsForbidden = &httpx.Error{Status: 403, Code: "forbidden", Message: "You do not have permission to do that"}

// portsOwn returns the member that holds the port, after checking that the
// reader may see it. A foreign port does not exist for the reader, so that
// nobody can count the ports of the exchange.
func portsOwn(ctx context.Context, q portsQuerier, port int64) (member int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT member_id FROM ports WHERE id = ?`, port).Scan(&member)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, httpx.NotFound("Port")
	}
	if err == nil && !identity.From(ctx).CanSee(member) {
		return 0, httpx.NotFound("Port")
	}
	return member, err
}

// portsHolder is a record behind a field error. Why is the code of the error,
// so that the page can say what the record has to do with it.
type portsHolder struct {
	Blocker
	Why string `json:"why"`
}

func portsHolders(code string, list []Blocker) (out []portsHolder) {
	for _, b := range list {
		out = append(out, portsHolder{b, code})
	}
	return out
}

// portsInvalid is a set of field errors that also names what holds the values.
func portsInvalid(fields map[string]string, holders []portsHolder) error {
	e := httpx.Invalid(fields)
	if len(holders) > 0 {
		e.Details = holders
	}
	return e
}

func portsField(field, code string, holders ...Blocker) error {
	return portsInvalid(map[string]string{field: code}, portsHolders(code, holders))
}

func portsRefuse(code, message string, holder ...Blocker) error {
	e := &httpx.Error{Status: 409, Code: code, Message: message}
	if len(holder) > 0 {
		e.Details = holder
	}
	return e
}

// portsProblems gathers field errors together with the records behind them.
type portsProblems struct {
	check
	holders []portsHolder
}

func (p *portsProblems) add(field, code string, holder ...Blocker) {
	if _, ok := p.check[field]; !ok {
		p.check[field] = code
		p.holders = append(p.holders, portsHolders(code, holder)...)
	}
}

// speed checks the agreed speed of a link. Forms send 0 for one left empty.
func (p *portsProblems) speed(field string, mbps int64) {
	if mbps == 0 {
		p.add(field, "required")
	} else if mbps < 1 || mbps > portsMaxSpeed {
		p.add(field, "range")
	}
}

func (p *portsProblems) err() error {
	if len(p.check) == 0 {
		return nil
	}
	return portsInvalid(p.check, p.holders)
}

// keep is check.keep that still names the holders of what remains.
func (p *portsProblems) keep(known *portsProblems, before, after any) error {
	if err := p.check.keep(known.check, before, after); err == nil || len(p.check) == 0 {
		return err
	}
	return p.err()
}

// PortWarning is something worth knowing that does not stop a change.
type PortWarning struct {
	Code   string            `json:"code"`
	Params map[string]string `json:"params,omitempty"`
}

func portsWarn(code string, params ...string) PortWarning {
	w := PortWarning{Code: code}
	for i := 0; i+1 < len(params); i += 2 {
		if w.Params == nil {
			w.Params = map[string]string{}
		}
		w.Params[params[i]] = params[i+1]
	}
	return w
}

var errPortsRollback = errors.New("rolled back on purpose")

// portsStep is for changes that may be large, such as blocks of addresses. Their
// plan returns before the first write, and so it does not hold up anybody who
// saves something meanwhile. fn must check plan itself.
func (a *API) portsStep(ctx context.Context, plan bool, fn func(*sql.Tx) error) error {
	if !plan {
		return a.tx(ctx, fn)
	}
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return fn(tx)
}

// portsTry runs fn and undoes it, so a plan and the change itself are the same
// code and cannot disagree.
func (a *API) portsTry(ctx context.Context, plan bool, fn func(*sql.Tx) error) error {
	err := a.tx(ctx, func(tx *sql.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		if plan {
			return errPortsRollback
		}
		return nil
	})
	if errors.Is(err, errPortsRollback) {
		return nil
	}
	return err
}
