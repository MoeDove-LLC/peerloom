package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// MemberNote is written by exchange staff. Internal notes are never shown to
// the member.
type MemberNote struct {
	ID        int64  `json:"id"`
	MemberID  int64  `json:"memberId"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Internal  bool   `json:"internal"`
	Pinned    bool   `json:"pinned"`
	Author    string `json:"author"`
	Unread    bool   `json:"unread"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	Version   int64  `json:"version"` // see fresh
}

const membersNoteColumns = `n.id, n.member_id, n.title, n.body, n.internal, n.pinned, coalesce(nullif(u.name,''), u.username, n.author_name, ''),
	n.updated_at > coalesce((SELECT read_at FROM member_note_reads WHERE user_id = ?1 AND member_id = n.member_id), ''), n.created_at, n.updated_at, n.version FROM member_notes n LEFT JOIN users u ON u.id = n.author_id`

func (n *MemberNote) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&n.ID, &n.MemberID, &n.Title, &n.Body, &n.Internal, &n.Pinned, &n.Author, &n.Unread, &n.CreatedAt, &n.UpdatedAt, &n.Version)
}

func membersGetNote(ctx context.Context, q membersQuerier, id int64) (n MemberNote, err error) {
	err = n.scan(q.QueryRowContext(ctx, `SELECT `+membersNoteColumns+` WHERE n.id = ?2`, identity.From(ctx).UserID, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Note")
	}
	return n, err
}

// membersVisible returns the member in the URL. Other members' ids look the
// same as unknown ones.
func membersVisible(r *http.Request) (int64, error) {
	id, err := idParam(r)
	if err != nil {
		return 0, err
	}
	if !identity.From(r.Context()).CanSee(id) {
		return 0, httpx.NotFound("Member")
	}
	return id, nil
}

func (a *API) membersNotes(w http.ResponseWriter, r *http.Request) error {
	id, err := membersVisible(r)
	if err != nil {
		return err
	}
	p := identity.From(r.Context())
	staff := p.Role == identity.Operator
	var known bool
	if err := a.DB.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM members WHERE id = ?)`, id).Scan(&known); err != nil {
		return err
	}
	if !known {
		return httpx.NotFound("Member")
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT `+membersNoteColumns+` WHERE n.member_id = ?2 AND (?3 OR n.internal = 0) ORDER BY n.pinned DESC, n.updated_at DESC, n.id DESC`, p.UserID, id, staff)
	items, err := collect(rs, err, func(rs *sql.Rows, n *MemberNote) error {
		err := n.scan(rs)
		if !staff {
			n.Author = "" // members deal with the exchange, not with one person
		}
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, Page[MemberNote]{Items: items, Total: len(items)})
}

// membersUnread counts what the exchange has shared with a member and the reader
// has not seen yet. newest is the title of the latest.
func membersUnread(ctx context.Context, q membersQuerier, member int64) (n int, newest string, err error) {
	var at sql.NullString
	err = q.QueryRowContext(ctx, `SELECT count(*), coalesce(title, ''), max(updated_at) FROM member_notes n WHERE member_id = ?1 AND internal = 0
		AND updated_at > coalesce((SELECT read_at FROM member_note_reads WHERE user_id = ?2 AND member_id = ?1), '')`, member, identity.From(ctx).UserID).Scan(&n, &newest, &at)
	return n, newest, err
}

// membersNotesRead is a POST because it changes what counts as unread.
func (a *API) membersNotesRead(w http.ResponseWriter, r *http.Request) error {
	id, err := membersVisible(r)
	if err != nil {
		return err
	}
	if err := a.tx(r.Context(), func(tx *sql.Tx) error { return membersMarkRead(r.Context(), tx, id) }); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func membersMarkRead(ctx context.Context, tx *sql.Tx, member int64) error {
	if identity.From(ctx).ActorID != 0 { // the person whose account an operator uses has not read them
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO member_note_reads (user_id, member_id, read_at) SELECT ?1, id, ?3 FROM members WHERE id = ?2
		ON CONFLICT (user_id, member_id) DO UPDATE SET read_at = max(read_at, excluded.read_at)`, identity.From(ctx).UserID, member, membersNow())
	return err
}

func (a *API) membersNoteCreate(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	return a.membersSaveNote(w, r, 0, id)
}

func (a *API) membersNoteUpdate(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	return a.membersSaveNote(w, r, id, 0)
}

func (a *API) membersSaveNote(w http.ResponseWriter, r *http.Request, id, member int64) error {
	in := struct {
		Title    string `json:"title"`
		Body     string `json:"body"`
		Internal *bool  `json:"internal"` // must be stated: the default would decide who reads it
		Pinned   bool   `json:"pinned"`
		Version  int64  `json:"version"` // see fresh
	}{}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	c.line("title", &in.Title, true, 255)
	c.text("body", &in.Body, true, 65535)
	if in.Internal == nil {
		c["internal"] = "required"
	}
	ctx := r.Context()
	var out MemberNote
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var before any
		action, now, news := "create", membersNow(), true
		wasShared := false
		if id == 0 {
			if err := c.err(); err != nil {
				return err
			}
			if _, err := membersGet(ctx, tx, member, 0); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `INSERT INTO member_notes (member_id, author_id, title, body, internal, pinned, created_at, updated_at) VALUES (?,?,?,?,?,?,?7,?7) RETURNING id`,
				member, identity.From(ctx).UserID, in.Title, in.Body, *in.Internal, in.Pinned, now).Scan(&id); err != nil {
				return err
			}
		} else {
			old, err := membersGetNote(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "note", id, in.Version, old.Version, old); err != nil {
				return err
			}
			if err := c.keepLines(old, in); err != nil {
				return err
			}
			if old.Title == in.Title && old.Body == in.Body && old.Internal == *in.Internal && old.Pinned == in.Pinned {
				out = old
				return nil
			}
			// Pinning only moves a note, so it does not make it unread again.
			if old.Title == in.Title && old.Body == in.Body && old.Internal == *in.Internal {
				now, news = old.UpdatedAt, false
			}
			before, action, wasShared = membersNoteLog(old), "update", !old.Internal
			if _, err := tx.ExecContext(ctx, `UPDATE member_notes SET title=?, body=?, internal=?, pinned=?, updated_at=? WHERE id=?`, in.Title, in.Body, *in.Internal, in.Pinned, now, id); err != nil {
				return err
			}
		}
		var err error
		if out, err = membersGetNote(ctx, tx, id); err != nil {
			return err
		}
		if err := membersMarkRead(ctx, tx, out.MemberID); err != nil {
			return err
		}
		out.Unread = false
		if news {
			if err := a.postNote(ctx, tx, action, out); err != nil {
				return err
			}
		}
		if !out.Internal && !wasShared {
			if err := a.postShared(ctx, tx, out); err != nil {
				return err
			}
		}
		return audit(ctx, tx, action, "note", id, out.MemberID, out.Title, before, membersNoteLog(out))
	})
	if err != nil {
		return err
	}
	a.post().Soon()
	return httpx.JSON(w, 200, out)
}

func membersNoteLog(n MemberNote) map[string]any {
	return map[string]any{"title": n.Title, "body": n.Body, "internal": n.Internal, "pinned": n.Pinned, "version": n.Version}
}

func (a *API) membersNoteDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	err = a.tx(r.Context(), func(tx *sql.Tx) error {
		old, err := membersGetNote(r.Context(), tx, id)
		if err != nil {
			return err
		}
		if err := a.postNote(r.Context(), tx, "delete", old); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM member_notes WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(r.Context(), tx, "delete", "note", id, old.MemberID, old.Title, membersNoteLog(old), nil)
	})
	if err != nil {
		return err
	}
	a.post().Soon()
	w.WriteHeader(http.StatusNoContent)
	return nil
}
