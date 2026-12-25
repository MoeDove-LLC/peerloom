package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"peerloom/internal/httpx"
	"peerloom/internal/registry"
	"peerloom/internal/settings"
)

// RegistryRow is an object in the list.
type RegistryRow struct {
	registry.Object
	Entries    int    `json:"entries"` // members in it now
	Changed    bool   `json:"changed"`
	Hold       string `json:"hold"` // why it does not go out by itself, see registry.State
	Off        string `json:"off"`
	AcceptedAt string `json:"acceptedAt"`
	Last       string `json:"last"` // result of the last attempt
}

// RegistryDetail is one object with the text that would go out now.
type RegistryDetail struct {
	RegistryRow
	Text          string          `json:"text"`
	Hash          string          `json:"hash"` // send it back to say what was looked at
	Notes         []registry.Note `json:"notes"`
	Own           []int64         `json:"own"`
	EntriesBefore int             `json:"entriesBefore"` // when it was last accepted
	Changes       []registry.Line `json:"changes"`       // since then
	Sends         []registry.Sent `json:"sends"`
	Password      bool            `json:"password"` // the mail carries one
}

func registryRow(v registry.State) RegistryRow {
	r := RegistryRow{Object: v.Object, Entries: v.Text.Entries, Changed: v.Changed, Hold: v.Hold, Off: v.Off}
	if v.Accepted != nil {
		r.AcceptedAt = v.Accepted.At
	}
	if len(v.Sends) > 0 {
		r.Last = v.Sends[0].Result
	}
	return r
}

func (a *API) registryList(w http.ResponseWriter, r *http.Request) error {
	all, err := registry.All(r.Context(), a.DB)
	if err != nil {
		return err
	}
	var set registry.Settings
	if err := settings.Read(r.Context(), a.DB, "registry", &set); err != nil {
		return err
	}
	page := struct {
		Page[RegistryRow]
		Ripe bool `json:"ripe"` // whether the RIPE database may be asked
	}{Page[RegistryRow]{Items: []RegistryRow{}, Total: len(all)}, set.Ripe}
	for _, o := range all {
		v, err := a.registry().Look(r.Context(), o.ID)
		if errors.Is(err, sql.ErrNoRows) {
			continue // deleted a moment ago
		}
		if err != nil {
			return err
		}
		page.Items = append(page.Items, registryRow(v))
	}
	return httpx.JSON(w, 200, page)
}

func (a *API) registryLook(r *http.Request) (registry.State, error) {
	id, err := idParam(r)
	if err != nil {
		return registry.State{}, err
	}
	v, err := a.registry().Look(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Registry object")
	}
	return v, err
}

func (a *API) registryDetail(ctx context.Context, w http.ResponseWriter, v registry.State) error {
	out := RegistryDetail{RegistryRow: registryRow(v), Text: v.Text.String(), Hash: v.Hash(), Notes: v.Text.Notes, Own: v.Text.Own, Changes: append([]registry.Line{}, v.Changes...), Sends: v.Sends[:min(len(v.Sends), 10)]}
	if v.Accepted != nil {
		out.EntriesBefore = v.Accepted.Entries
	}
	if v.Object.Channel == "mail" {
		if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM settings WHERE key = 'registry' AND coalesce(value->>'passwordEnc','') <> '')`).Scan(&out.Password); err != nil {
			return err
		}
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) registryShow(w http.ResponseWriter, r *http.Request) error {
	v, err := a.registryLook(r)
	if err != nil {
		return err
	}
	return a.registryDetail(r.Context(), w, v)
}

func (a *API) registrySave(w http.ResponseWriter, r *http.Request, id int64) error {
	var in registry.Object
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, ctx := check(in.Check()), r.Context()
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		var before any
		action, key := "create", any(nil)
		if id != 0 {
			old, err := registryGet(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "registry_object", id, in.Version, old.Version, old); err != nil {
				return err
			}
			before, action, key = old, "update", id
		}
		if err := c.err(); err != nil {
			return err
		}
		out, err := json.Marshal(in.LeaveOut)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO registry_objects (id, kind, name, channel, source, before, after, members, style, announce, leave_out, automatic) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12)
			ON CONFLICT (id) DO UPDATE SET kind=?2, name=?3, channel=?4, source=?5, before=?6, after=?7, members=?8, style=?9, announce=?10, leave_out=?11, automatic=?12 RETURNING id`,
			key, in.Type, in.Name, in.Channel, in.Source, in.Before, in.After, in.Members, in.Style, in.Announce, string(out), in.Automatic).Scan(&id); err != nil {
			return taken(err, "registry_objects.source", "name")
		}
		after, err := registryGet(ctx, tx, id)
		if err != nil {
			return err
		}
		return audit(ctx, tx, action, "registry_object", id, 0, after.Name, before, after)
	}); err != nil {
		return err
	}
	v, err := a.registry().Look(ctx, id)
	if err != nil {
		return err
	}
	return a.registryDetail(ctx, w, v)
}

func registryGet(ctx context.Context, q registry.Querier, id int64) (registry.Object, error) {
	o, err := registry.Get(ctx, q, id)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Registry object")
	}
	return o, err
}

// registryDelete forgets an object here. In the registry it stays.
func (a *API) registryDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		old, err := registryGet(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := a.registry().Forget(ctx, tx, id); err != nil {
			return registryTrouble(ctx, err)
		}
		return audit(ctx, tx, "delete", "registry_object", id, 0, old.Name, old, nil)
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// registryCompare asks the registry what it has now.
func (a *API) registryCompare(w http.ResponseWriter, r *http.Request) error {
	v, err := a.registryLook(r)
	if err != nil {
		return err
	}
	theirs, lines, err := a.registry().Compare(r.Context(), v)
	if err != nil {
		return registryTrouble(r.Context(), err)
	}
	return httpx.JSON(w, 200, map[string]any{"found": theirs.Found, "filtered": theirs.Filtered, "same": theirs.Found && !registry.Changed(lines), "lines": append([]registry.Line{}, lines...), "at": platformStamp(platformNow())})
}

// registryExisting fills the form for an object that the registry has already.
func (a *API) registryExisting(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	o := registry.Object{Type: q.Get("type"), Name: q.Get("name"), Channel: q.Get("channel"), Members: "none", Style: "simple"}
	if c := check(o.Check()); len(c) > 0 {
		return c.err()
	}
	theirs, err := a.registry().Existing(r.Context(), o)
	if err != nil {
		return registryTrouble(r.Context(), err)
	}
	before, after := theirs.Parts()
	return httpx.JSON(w, 200, map[string]any{"found": theirs.Found, "filtered": theirs.Filtered, "before": before, "after": after})
}

func (a *API) registrySend(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Create bool   `json:"create"`
		Seen   string `json:"seen"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Seen == "" {
		return httpx.Invalid(map[string]string{"seen": "required"})
	}
	v, err := a.registryLook(r)
	if err != nil {
		return err
	}
	ctx, id := r.Context(), v.Object.ID
	_, err = a.registry().Send(ctx, id, registry.Order{Way: "person", User: postMe(ctx), Create: in.Create, Seen: in.Seen, Wait: peopleWait, Log: func(ctx context.Context, tx *sql.Tx, x registry.Sent) error {
		return audit(ctx, tx, "send", "registry_object", id, 0, v.Object.Name, nil, registryOutcome{x.Result, x.Entries})
	}})
	if err != nil {
		return registryTrouble(ctx, err)
	}
	if v, err = a.registry().Look(ctx, id); err != nil {
		return err
	}
	return a.registryDetail(ctx, w, v)
}

type registryOutcome struct {
	Outcome string `json:"outcome"`
	Entries int    `json:"members"`
}
