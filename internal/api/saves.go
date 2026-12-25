package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// Conflict tells the second of two editors what the first one did.
type Conflict struct {
	Current   any    `json:"current"`   // the record as the caller may see it
	ChangedBy string `json:"changedBy"` // empty when the change came from no person's save of this record
	ChangedAt string `json:"changedAt"`
	// ByExchange stands in for the name when a member's own people ask and staff
	// made the change: members deal with the exchange, not with one person.
	ByExchange bool `json:"byExchange"`
}

func conflict(c Conflict) error {
	return &httpx.Error{Status: 409, Code: "conflict", Message: "Someone else changed this record in the meantime", Details: c}
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// fresh refuses a save whose form was opened on an older state of the record.
// Every handler that replaces a whole record calls it inside its transaction,
// before writing. sent is the version the form was opened with, now the one of
// current; entity and id name the record in the audit log. The database counts
// versions by itself, see migration 0031.
func fresh(ctx context.Context, q rowQuerier, entity string, id, sent, now int64, current any) error {
	if sent == now {
		return nil
	}
	if sent < 1 {
		return httpx.Invalid(map[string]string{"version": "required"})
	}
	c := Conflict{Current: current}
	// The first entry of this version is the change; later ones, such as a pause,
	// left the record alone. Without one, the change followed from another record
	// or a job, and nobody is named: the last entry may be years old. Entries up to
	// a deletion are about an earlier record with the same number.
	p := identity.From(ctx)
	var staff, colleague bool
	err := q.QueryRowContext(ctx, `SELECT `+auditActor+`, l.at, EXISTS (SELECT 1 FROM memberships WHERE user_id = l.actor_id AND role = 'operator'), EXISTS (SELECT 1 FROM memberships WHERE user_id = l.actor_id AND member_id = ?4)
		FROM audit_log l LEFT JOIN users u ON u.id = l.actor_id WHERE l.entity = ?1 AND l.entity_id = ?2
		AND l.version = ?3
		AND l.id > coalesce((SELECT max(id) FROM audit_log WHERE entity = ?1 AND entity_id = ?2 AND action = 'delete'), 0) ORDER BY l.id LIMIT 1`, entity, id, now, p.MemberID).Scan(&c.ChangedBy, &c.ChangedAt, &staff, &colleague)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if p.Role != identity.Operator && (staff || !colleague) {
		c.ChangedBy, c.ByExchange = "", staff
	}
	return conflict(c)
}

// freshSetting is fresh for one or more rows of the settings table that are
// edited together. A row nobody has saved yet counts too, so the version of a
// setting is never 0.
func freshSetting(ctx context.Context, q rowQuerier, sent int64, current any, keys ...string) error {
	now, err := settingVersion(ctx, q, keys...)
	if err != nil || sent == now {
		return err
	}
	if sent < 1 {
		return httpx.Invalid(map[string]string{"version": "required"})
	}
	c := Conflict{Current: current}
	list, _ := json.Marshal(keys)
	err = q.QueryRowContext(ctx, `SELECT coalesce(nullif(u.name,''), u.username, s.updated_by_username, ''), s.updated_at FROM settings s LEFT JOIN users u ON u.id = s.updated_by WHERE s.key IN (SELECT value FROM json_each(?)) ORDER BY s.updated_at DESC LIMIT 1`, string(list)).
		Scan(&c.ChangedBy, &c.ChangedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return conflict(c)
}

func settingVersion(ctx context.Context, q rowQuerier, keys ...string) (v int64, err error) {
	list, err := json.Marshal(keys)
	if err != nil {
		return 0, err
	}
	err = q.QueryRowContext(ctx, `SELECT 1 + coalesce(sum(version), 0) FROM settings WHERE key IN (SELECT value FROM json_each(?))`, string(list)).Scan(&v)
	return v, err
}

// keep forgives what was wrong before. Imported data may lack a value that new
// records must have, and such a gap must not stand in the way of changing
// something else. known are the problems of the stored record; a problem stays
// only when it is new or when its field was changed.
func (c check) keep(known check, before, after any) error {
	if len(c) == 0 || len(known) == 0 {
		return c.err()
	}
	was, err := savedValue(before)
	if err != nil {
		return err
	}
	is, err := savedValue(after)
	if err != nil {
		return err
	}
	for field, code := range c {
		if v := was(field); known[field] == code && v == is(field) && (v != "" || code == "required") {
			delete(c, field)
		}
	}
	return c.err()
}

// keepLines is keep for what any older name may hold: a line break or another
// control character from the time before line refused them.
func (c check) keepLines(before, after any) error {
	known := check{}
	for field, code := range c {
		if code == "one_line" {
			known[field] = code
		}
	}
	return c.keep(known, before, after)
}

// savedValue reads the fields of a record by the paths that name them in field
// errors, such as "company.city" or "links.0.subnet".
func savedValue(record any) (func(field string) string, error) {
	b, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	return func(field string) string {
		at := json.RawMessage(b)
		for _, name := range strings.Split(field, ".") {
			var next json.RawMessage
			var list []json.RawMessage
			var object map[string]json.RawMessage
			if json.Unmarshal(at, &object) == nil {
				next = object[name]
				for _, k := range slices.Sorted(maps.Keys(object)) { // "speed" for "line.speed"
					var inner map[string]json.RawMessage
					if next == nil && json.Unmarshal(object[k], &inner) == nil {
						next = inner[name]
					}
				}
			} else if i, err := strconv.Atoi(name); err == nil && json.Unmarshal(at, &list) == nil && i >= 0 && i < len(list) {
				next = list[i]
			}
			at = next
		}
		return string(at)
	}, nil
}

// changePlaces moves a record one step up or down among the others of a table with
// a position, and says from which place to which. Both are 0 when it stands at the
// end already, because somebody else has moved it there.
func changePlaces(ctx context.Context, tx *sql.Tx, table string, id int64, up bool) (from, to int, err error) {
	rs, err := tx.QueryContext(ctx, `SELECT id FROM `+table+` ORDER BY position, id`)
	order, err := collect(rs, err, func(rs *sql.Rows, n *int64) error { return rs.Scan(n) })
	if err != nil {
		return 0, 0, err
	}
	from = slices.Index(order, id)
	to = from + 1
	if up {
		to = from - 1
	}
	if from < 0 || to < 0 || to >= len(order) {
		return 0, 0, nil
	}
	order[from], order[to] = order[to], order[from]
	for i, n := range order {
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET position = ? WHERE id = ?`, i+1, n); err != nil {
			return 0, 0, err
		}
	}
	return from + 1, to + 1, nil
}
