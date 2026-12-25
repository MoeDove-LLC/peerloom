package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
)

// membersRaw reads the request body before any transaction starts, so a slow
// client never holds the write lock.
func membersRaw(w http.ResponseWriter, r *http.Request) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := httpx.Decode(w, r, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// membersMerge writes the keys present in raw over v and leaves the rest.
func membersMerge(raw json.RawMessage, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return &httpx.Error{Status: 400, Code: "bad_json", Message: "Invalid request body: " + err.Error()}
	}
	return nil
}

func (a *API) membersCreate(w http.ResponseWriter, r *http.Request) error {
	raw, err := membersRaw(w, r)
	if err != nil {
		return err
	}
	today, err := a.today(r.Context(), a.DB)
	if err != nil {
		return err
	}
	in := MemberFields{Kind: "full", Status: "normal", JoinedOn: today, AllowPeeringDBLogin: true, MemberNOC: MemberNOC{PeeringPolicy: "open", InMatrix: true}}
	if err := membersMerge(raw, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var out Member
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if err := in.validate(ctx, tx, 0, nil); err != nil {
			return err
		}
		if in.Company.RegisteredName == "" {
			in.Company.RegisteredName = in.Name
		}
		id, err := membersStore(ctx, tx, 0, &in)
		if err != nil {
			return err
		}
		if out, err = membersGet(ctx, tx, id, identity.From(ctx).UserID); err != nil {
			return err
		}
		after, err := membersFlat(out.MemberFields)
		if err != nil {
			return err
		}
		after["version"] = out.Version
		return audit(ctx, tx, "create", "member", id, id, out.Name, nil, membersWithout(after))
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusCreated, out)
}

// membersStore inserts when id is 0 and updates otherwise. Unknown keys in the
// company and billing documents, such as those kept by an import, survive.
func membersStore(ctx context.Context, tx *sql.Tx, id int64, f *MemberFields) (int64, error) {
	company, err := json.Marshal(f.Company)
	if err != nil {
		return 0, err
	}
	billing, err := json.Marshal(f.Billing)
	if err != nil {
		return 0, err
	}
	args := []any{id, f.Name, f.ShortName, f.DisplayName, f.Kind, f.Status, f.ASN, f.AsSetV4, f.AsSetV6, f.IRRSourceID, f.MaxPrefixesV4, f.MaxPrefixesV6, f.PeeringPolicy, f.PeeringEmail, f.Website,
		f.NOCEmail, f.NOCPhone, f.NOCPhone24h, f.NOCHours, f.NOCURL, f.JoinedOn, f.LeftOn, f.IsReseller, f.ResellerID, f.AllowPeeringDBLogin, string(company), string(billing), f.InMatrix}
	q := `INSERT INTO members (id, name, short_name, display_name, kind, status, asn, as_set_v4, as_set_v6, irr_source_id, max_prefixes_v4, max_prefixes_v6, peering_policy, peering_email, website,
			noc_email, noc_phone, noc_phone_24h, noc_hours, noc_url, joined_on, left_on, is_reseller, reseller_id, allow_peeringdb_login, company, billing, in_matrix)
		VALUES (nullif(?1,0),?2,?3,?4,?5,?6,?7,nullif(?8,''),nullif(?9,''),?10,?11,?12,?13,nullif(?14,''),nullif(?15,''),nullif(?16,''),nullif(?17,''),nullif(?18,''),nullif(?19,''),nullif(?20,''),
			nullif(?21,''),nullif(?22,''),?23,?24,?25,?26,?27,?28) RETURNING id`
	if id != 0 {
		q = `UPDATE members SET name=?2, short_name=?3, display_name=?4, kind=?5, status=?6, asn=?7, as_set_v4=nullif(?8,''), as_set_v6=nullif(?9,''), irr_source_id=?10, max_prefixes_v4=?11, max_prefixes_v6=?12,
			peering_policy=?13, peering_email=nullif(?14,''), website=nullif(?15,''), noc_email=nullif(?16,''), noc_phone=nullif(?17,''), noc_phone_24h=nullif(?18,''), noc_hours=nullif(?19,''), noc_url=nullif(?20,''),
			joined_on=nullif(?21,''), left_on=nullif(?22,''), is_reseller=?23, reseller_id=?24, allow_peeringdb_login=?25, company=json_patch(company, ?26), billing=json_patch(billing, ?27), in_matrix=?28,
			version=version+1, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?1 RETURNING id`
	}
	err = tx.QueryRowContext(ctx, q, args...).Scan(&id)
	return id, taken(err, "members.short_name", "shortName")
}

// membersEdit applies change to one member. It refuses an edit that started
// from an older version, and stores nothing when nothing changed.
func (a *API) membersEdit(ctx context.Context, id int64, version *int64, change func(*sql.Tx, *Member) error) (Member, error) {
	var out Member
	if version == nil {
		return out, httpx.Invalid(map[string]string{"version": "required"})
	}
	reader := identity.From(ctx).UserID
	err := a.tx(ctx, func(tx *sql.Tx) error {
		old, err := membersGet(ctx, tx, id, reader)
		if err != nil {
			return err
		}
		if old.Version != *version {
			return a.membersConflict(ctx, tx, *version, old)
		}
		// Read twice instead of copying: the record holds pointers, and
		// decoding into a copy would write through them.
		cur, err := membersGet(ctx, tx, id, reader)
		if err != nil {
			return err
		}
		if err := change(tx, &cur); err != nil {
			return err
		}
		if err := cur.validate(ctx, tx, id, &old.MemberFields); err != nil {
			return err
		}
		before, err := membersFlat(old.MemberFields)
		if err != nil {
			return err
		}
		after, err := membersFlat(cur.MemberFields)
		if err != nil {
			return err
		}
		if d, err := diff(before, after); err != nil || d == "{}" {
			out = old
			return err
		}
		if _, err := membersStore(ctx, tx, id, &cur.MemberFields); err != nil {
			return err
		}
		if out, err = membersGet(ctx, tx, id, reader); err != nil {
			return err
		}
		if err := a.postBilling(ctx, tx, old, out); err != nil {
			return err
		}
		after["version"] = out.Version
		return audit(ctx, tx, "update", "member", id, id, out.Name, before, after)
	})
	if err == nil {
		a.post().Soon()
	}
	return out, err
}

// membersConflict answers with the record as the caller may see it.
func (a *API) membersConflict(ctx context.Context, tx *sql.Tx, sent int64, cur Member) error {
	if identity.From(ctx).Role == identity.Operator {
		return fresh(ctx, tx, "member", cur.ID, sent, cur.Version, cur)
	}
	profile, err := membersProfile(ctx, tx, cur)
	if err != nil {
		return err
	}
	return fresh(ctx, tx, "member", cur.ID, sent, cur.Version, profile)
}

func (a *API) membersOne(w http.ResponseWriter, r *http.Request, id int64) error {
	m, err := membersGet(r.Context(), a.DB, id, identity.From(r.Context()).UserID)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, m)
}

func (a *API) membersUpdate(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	raw, err := membersRaw(w, r)
	if err != nil {
		return err
	}
	var head struct{ Version *int64 }
	if err := json.Unmarshal(raw, &head); err != nil {
		return membersMerge(raw, &head)
	}
	out, err := a.membersEdit(r.Context(), id, head.Version, func(_ *sql.Tx, cur *Member) error {
		return membersMerge(raw, &struct {
			Version *int64 `json:"version"`
			*MemberFields
		}{MemberFields: &cur.MemberFields})
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// Members' own profile --------------------------------------------------------

// MemberProfile is what a member's own people see. It leaves out everything
// meant for exchange staff.
type MemberProfile struct {
	ID            int64  `json:"id"`
	Version       int64  `json:"version"`
	Name          string `json:"name"`
	ShortName     string `json:"shortName"`
	Kind          string `json:"kind"`
	Status        string `json:"status"`
	State         string `json:"state"`
	ASN           *int64 `json:"asn"`
	AsSetV4       string `json:"asSetV4"`
	AsSetV6       string `json:"asSetV6"`
	IRRSource     string `json:"irrSource"`
	MaxPrefixesV4 *int64 `json:"maxPrefixesV4"`
	MaxPrefixesV6 *int64 `json:"maxPrefixesV6"`
	JoinedOn      string `json:"joinedOn"`
	LeftOn        string `json:"leftOn"`
	MemberNOC
	Company     MemberRegistration    `json:"company"`
	Billing     *MemberBillingContact `json:"billing"`  // null when the reseller is invoiced instead
	BilledTo    string                `json:"billedTo"` // the reseller's name in that case
	Notes       int                   `json:"notes"`
	UnreadNotes int                   `json:"unreadNotes"`
	Support     peopleContact         `json:"support"` // who changes what the member cannot
}

func membersProfile(ctx context.Context, q membersQuerier, m Member) (MemberProfile, error) {
	p := MemberProfile{ID: m.ID, Version: m.Version, Name: m.Name, ShortName: m.ShortName, Kind: m.Kind, Status: m.Status, State: m.State, ASN: m.ASN, AsSetV4: m.AsSetV4, AsSetV6: m.AsSetV6, IRRSource: m.IRRSource,
		MaxPrefixesV4: m.MaxPrefixesV4, MaxPrefixesV6: m.MaxPrefixesV6, JoinedOn: m.JoinedOn, LeftOn: m.LeftOn, MemberNOC: m.MemberNOC, Company: m.Company.MemberRegistration, Billing: &m.Billing.MemberBillingContact}
	if m.BilledByReseller {
		p.Billing, p.BilledTo = nil, m.ResellerName
	}
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM member_notes WHERE member_id = ? AND internal = 0`, m.ID).Scan(&p.Notes)
	if err != nil {
		return p, err
	}
	if p.UnreadNotes, _, err = membersUnread(ctx, q, m.ID); err != nil {
		return p, err
	}
	who, err := settings.ReadExchange(ctx, q)
	p.Support = peopleContact{SupportEmail: who.SupportEmail, SupportPhone: who.SupportPhone}
	return p, err
}

func (a *API) membersOwn(w http.ResponseWriter, r *http.Request) error {
	p := identity.From(r.Context())
	m, err := membersGet(r.Context(), a.DB, p.MemberID, p.UserID)
	if err != nil {
		return err
	}
	out, err := membersProfile(r.Context(), a.DB, m)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// membersOwnUpdate lets a manager change the contact details of their own
// member. Legal name, AS number, AS-SETs and limits stay with the exchange.
func (a *API) membersOwnUpdate(w http.ResponseWriter, r *http.Request) error {
	raw, err := membersRaw(w, r)
	if err != nil {
		return err
	}
	var head struct{ Version *int64 }
	if err := json.Unmarshal(raw, &head); err != nil {
		return membersMerge(raw, &head)
	}
	ctx := r.Context()
	out, err := a.membersEdit(ctx, identity.From(ctx).MemberID, head.Version, func(_ *sql.Tx, cur *Member) error {
		noc, billing := cur.NOCEmail, cur.Billing.MemberBillingContact
		if err := membersMerge(raw, &struct {
			Version *int64 `json:"version"`
			*MemberNOC
			Billing *MemberBillingContact `json:"billing"`
		}{MemberNOC: &cur.MemberNOC, Billing: &cur.Billing.MemberBillingContact}); err != nil {
			return err
		}
		if noc != "" && strings.TrimSpace(cur.NOCEmail) == "" {
			return httpx.Invalid(map[string]string{"nocEmail": "required"})
		}
		if cur.BilledByReseller && billing != cur.Billing.MemberBillingContact {
			return &httpx.Error{Status: 403, Code: "billed_by_reseller", Message: "Invoices for this member go to its reseller"}
		}
		return nil
	})
	if err != nil {
		return err
	}
	profile, err := membersProfile(ctx, a.DB, out)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, profile)
}
