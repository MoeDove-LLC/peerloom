package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
)

// Document is a file in the general library, or in one member's when MemberID
// is set. Uploading again adds a version; readers always get the newest.
type Document struct {
	ID          int64  `json:"id"`
	MemberID    *int64 `json:"memberId"`
	FolderID    *int64 `json:"folderId"`
	Folder      string `json:"folder"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MinRole     string `json:"minRole"`
	UpdatedAt   string `json:"updatedAt"`
	Version     int    `json:"version"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	Readable    bool   `json:"readable"` // plain text that a browser may show
	Revision    int64  `json:"revision"` // of the details, see fresh; Version numbers the file

	// For operators only.
	Downloads *int `json:"downloads,omitempty"`
	People    *int `json:"people,omitempty"`
}

type DocumentVersion struct {
	Number     int    `json:"number"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	Note       string `json:"note"`
	UploadedBy string `json:"uploadedBy"`
	UploadedAt string `json:"uploadedAt"`
}

type DocumentFolder struct {
	ID          int64  `json:"id"`
	MemberID    *int64 `json:"memberId"`
	ParentID    *int64 `json:"parentId"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Documents   int    `json:"documents"` // the caller can see, at any depth; read only
	Version     int64  `json:"version"`   // see fresh
}

var documentRank = []string{"public", string(identity.Viewer), string(identity.Manager), string(identity.Operator)}

// documentRoles lists the minimum roles the caller satisfies.
func documentRoles(p *identity.Principal) []string {
	switch {
	case p == nil:
		return documentRank[:1]
	case p.Role == identity.Operator:
		return documentRank
	case p.Role == identity.Manager:
		return documentRank[:3]
	}
	return documentRank[:2]
}

func (a *API) platformDocuments(operator, public chi.Router) {
	// Open to visitors, who see what is marked public. Every handler decides
	// by the caller's role and member.
	handle(public.With(a.needs(fnDocuments)), "GET", "/documents", a.documentList)
	handle(public, "GET", "/documents/{id}/download", func(w http.ResponseWriter, r *http.Request) error {
		return a.documentLink(w, r, r.URL.Query().Get("view") == "1", false)
	})
	handle(operator, "GET", "/documents/members", a.documentMembers)
	handle(operator, "GET", "/documents/limits", func(w http.ResponseWriter, r *http.Request) error {
		limit, err := a.documentLimit(r.Context())
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, map[string]int64{"bytes": limit})
	})
	handle(operator, "POST", "/documents", func(w http.ResponseWriter, r *http.Request) error { return a.documentUpload(w, r, 0) })
	handle(operator, "PUT", "/documents/{id}", a.documentEdit)
	handle(operator, "DELETE", "/documents/{id}", a.documentDelete)
	handle(operator, "GET", "/documents/{id}/versions", a.documentVersions)
	handle(operator, "POST", "/documents/{id}/versions", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.documentUpload(w, r, id)
	})
	handle(operator, "GET", "/documents/{id}/downloads", a.documentDownloads)
	handle(operator, "GET", "/document-folders", a.documentFolders)
	handle(operator, "POST", "/document-folders", func(w http.ResponseWriter, r *http.Request) error { return a.documentSaveFolder(w, r, 0) })
	handle(operator, "PUT", "/document-folders/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.documentSaveFolder(w, r, id)
	})
	handle(operator, "DELETE", "/document-folders/{id}", a.documentDeleteFolder)
}

var errDocument = httpx.NotFound("Document")

// documentScope returns the member whose library is asked for, 0 for the
// general one. Someone else's library looks like one that does not exist.
func documentScope(r *http.Request) (member int64, err error) {
	raw := r.URL.Query().Get("member")
	if raw == "" {
		return 0, nil
	}
	if member, err = strconv.ParseInt(raw, 10, 64); err != nil || member < 1 {
		return 0, httpx.NotFound("Member")
	}
	p := platformUser(r)
	if p == nil {
		return 0, identity.ErrSignedOut
	}
	if !p.CanSee(member) {
		return 0, httpx.NotFound("Member")
	}
	return member, nil
}

const documentRows = `SELECT d.id, d.member_id, d.folder_id, coalesce(f.name,''), d.name, d.description, d.min_role, d.updated_at, v.number, v.size, v.sha256, d.version
	FROM documents d JOIN document_versions v ON v.document_id = d.id AND v.number = (SELECT max(number) FROM document_versions WHERE document_id = d.id) LEFT JOIN document_folders f ON f.id = d.folder_id`

func (d *Document) scan(row interface{ Scan(...any) error }, more ...any) error {
	err := row.Scan(append([]any{&d.ID, &d.MemberID, &d.FolderID, &d.Folder, &d.Name, &d.Description, &d.MinRole, &d.UpdatedAt, &d.Version, &d.Size, &d.SHA256, &d.Revision}, more...)...)
	d.Readable = documentReadable(d.Name)
	return err
}

func getDocument(ctx context.Context, q platformQuery, id int64) (d Document, err error) {
	err = d.scan(q.QueryRowContext(ctx, documentRows+` WHERE d.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = errDocument
	}
	return d, err
}

func getDocumentFolder(ctx context.Context, q platformQuery, id int64) (f DocumentFolder, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, member_id, parent_id, name, description, version FROM document_folders WHERE id = ?`, id).Scan(&f.ID, &f.MemberID, &f.ParentID, &f.Name, &f.Description, &f.Version)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Folder")
	}
	return f, err
}

func memberOf(id *int64) int64 {
	if id == nil {
		return 0
	}
	return *id
}

func (a *API) documentList(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	member, err := documentScope(r)
	if err != nil {
		return err
	}
	p := platformUser(r)
	operator := p != nil && p.Role == identity.Operator
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	type crumb struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	out := struct {
		Member  *crumb           `json:"member"`
		Folder  *DocumentFolder  `json:"folder"`
		Path    []crumb          `json:"path"`
		Folders []DocumentFolder `json:"folders"`
		Page[Document]
	}{Path: []crumb{}, Folders: []DocumentFolder{}}
	if member != 0 {
		out.Member = &crumb{}
		if err := tx.QueryRowContext(ctx, `SELECT id, display_name FROM members WHERE id = ?`, member).Scan(&out.Member.ID, &out.Member.Name); errors.Is(err, sql.ErrNoRows) {
			return httpx.NotFound("Member")
		} else if err != nil {
			return err
		}
	}
	args := []any{member}
	roles := `d.min_role IN (`
	for i, role := range documentRoles(p) {
		if i > 0 {
			roles += ","
		}
		args = append(args, role)
		roles += "?" + strconv.Itoa(len(args))
	}
	visible := `coalesce(d.member_id,0) = ?1 AND ` + roles + `)`
	folder := int64(0)
	if raw := r.URL.Query().Get("folder"); raw != "" {
		if folder, err = strconv.ParseInt(raw, 10, 64); err != nil || folder < 1 {
			return httpx.NotFound("Folder")
		}
		f, err := getDocumentFolder(ctx, tx, folder)
		if err != nil {
			return err
		}
		if memberOf(f.MemberID) != member {
			return httpx.NotFound("Folder")
		}
		for up := f.ParentID; up != nil; {
			parent, err := getDocumentFolder(ctx, tx, *up)
			if err != nil {
				return err
			}
			out.Path = slices.Insert(out.Path, 0, crumb{parent.ID, parent.Name})
			up = parent.ParentID
		}
		out.Folder = &f
	}
	args = append(args, folder)
	here := "?" + strconv.Itoa(len(args))
	q := parseList(r, map[string]string{"name": "d.name COLLATE NOCASE", "updated": "d.updated_at", "size": "v.size"}, "name")
	searching := strings.TrimSpace(r.URL.Query().Get("q")) != ""
	if out.Folder != nil && !operator {
		// Nobody but operators sees a folder without a document for them, at any
		// depth, whatever else they ask for.
		var shown bool
		if err := tx.QueryRowContext(ctx, `WITH RECURSIVE below(id) AS (SELECT `+here+` UNION SELECT f.id FROM document_folders f JOIN below ON f.parent_id = below.id)
			SELECT EXISTS (SELECT 1 FROM documents d JOIN below ON below.id = d.folder_id WHERE `+visible+`)`, args...).Scan(&shown); err != nil {
			return err
		}
		if !shown {
			return httpx.NotFound("Folder")
		}
	}
	if !searching {
		// Counting everything below a folder also decides whether it is listed.
		rs, err := tx.QueryContext(ctx, `WITH RECURSIVE below(top, id) AS (SELECT id, id FROM document_folders WHERE coalesce(member_id,0) = ?1 AND coalesce(parent_id,0) = `+here+`
				UNION SELECT below.top, f.id FROM document_folders f JOIN below ON f.parent_id = below.id)
			SELECT f.id, f.member_id, f.parent_id, f.name, f.description, (SELECT count(*) FROM below b JOIN documents d ON d.folder_id = b.id WHERE b.top = f.id AND `+visible+`), f.version
			FROM document_folders f WHERE coalesce(f.member_id,0) = ?1 AND coalesce(f.parent_id,0) = `+here+` ORDER BY f.name COLLATE NOCASE`, args...)
		all, err := collect(rs, err, func(rs *sql.Rows, f *DocumentFolder) error {
			return rs.Scan(&f.ID, &f.MemberID, &f.ParentID, &f.Name, &f.Description, &f.Documents, &f.Version)
		})
		if err != nil {
			return err
		}
		for _, f := range all {
			if operator || f.Documents > 0 {
				out.Folders = append(out.Folders, f)
			}
		}
	}
	where := ` WHERE ` + visible + ` AND coalesce(d.folder_id,0) = ` + here
	if searching { // the whole library, whatever folder is open
		args = append(args, q.Search)
		n := "?" + strconv.Itoa(len(args))
		where = ` WHERE ` + visible + ` AND ` + here + ` >= 0 AND (d.name LIKE ` + n + ` ESCAPE '\' OR d.description LIKE ` + n + ` ESCAPE '\')`
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM documents d`+where, args...).Scan(&out.Total); err != nil {
		return err
	}
	rs, err := tx.QueryContext(ctx, documentRows+where+` ORDER BY `+q.Order+`, d.id LIMIT `+strconv.Itoa(q.Limit)+` OFFSET `+strconv.Itoa(q.Offset), args...)
	if out.Items, err = collect(rs, err, func(rs *sql.Rows, d *Document) error { return d.scan(rs) }); err != nil {
		return err
	}
	if operator {
		for i := range out.Items {
			d := &out.Items[i]
			d.Downloads, d.People = new(int), new(int)
			if err := tx.QueryRowContext(ctx, `SELECT count(*), count(DISTINCT user_id) FROM document_downloads WHERE document_id = ?`, d.ID).Scan(d.Downloads, d.People); err != nil {
				return err
			}
		}
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) documentMembers(w http.ResponseWriter, r *http.Request) error {
	type row struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		Documents int    `json:"documents"`
		UpdatedAt string `json:"updatedAt"`
	}
	q := parseList(r, map[string]string{"name": "m.display_name COLLATE NOCASE", "documents": "3", "updated": "4"}, "name")
	const where = ` FROM members m JOIN documents d ON d.member_id = m.id WHERE m.display_name LIKE ?1 ESCAPE '\' OR m.name LIKE ?1 ESCAPE '\'`
	page := Page[row]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(DISTINCT m.id)`+where, q.Search).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT m.id, m.display_name, count(*), max(d.updated_at)`+where+` GROUP BY m.id ORDER BY `+q.Order+`, m.id LIMIT ?2 OFFSET ?3`, q.Search, q.Limit, q.Offset)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, x *row) error { return rs.Scan(&x.ID, &x.Name, &x.Documents, &x.UpdatedAt) }); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

func documentReadable(name string) bool {
	return slices.Contains([]string{".txt", ".md", ".csv", ".log", ".json", ".yaml", ".yml", ".conf"}, strings.ToLower(filepath.Ext(name)))
}

func (a *API) documentDir() string { return filepath.Join(a.FilesDir, "documents") }

// documentLink answers a link to a document. Whoever follows one in a browser
// never reads JSON: without a session the sign-in page leads back here, and what
// is closed, missing or hidden, always the same way, to the page of documents.
// Scripts get the error. Links to the general library made before know no others.
func (a *API) documentLink(w http.ResponseWriter, r *http.Request, view, generalOnly bool) error {
	err := a.documentSend(w, r, view, generalOnly)
	var refused *httpx.Error
	if !errors.As(err, &refused) || identity.SentKey(r) || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		return err
	}
	to := "/documents?missing=1"
	if platformUser(r) == nil {
		// Only the path that led here, or the way back could lead to another site.
		back := url.URL{Path: r.URL.Path, RawQuery: r.URL.RawQuery}
		to = "/login?" + url.Values{"next": {back.String()}}.Encode()
	}
	http.Redirect(w, r, to, http.StatusFound)
	return nil
}

func (a *API) documentSend(w http.ResponseWriter, r *http.Request, view, generalOnly bool) error {
	ctx, p := r.Context(), platformUser(r)
	if ok, err := a.has(ctx, p, fnDocuments); err != nil {
		return err
	} else if !ok {
		return errFunctionOff
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	d, err := getDocument(ctx, a.DB, id)
	if err != nil && !errors.Is(err, errDocument) {
		return err
	}
	if err != nil || generalOnly && d.MemberID != nil || !slices.Contains(documentRoles(p), d.MinRole) || d.MemberID != nil && !p.CanSee(*d.MemberID) {
		// The same answer for a missing document and a hidden one, so nobody
		// learns which numbers exist.
		if p == nil {
			return identity.ErrSignedOut
		}
		return errDocument
	}
	number := d.Version
	if raw := r.URL.Query().Get("version"); raw != "" {
		// Earlier versions may have been replaced for a reason.
		if number, err = strconv.Atoi(raw); err != nil || p == nil || p.Role != identity.Operator {
			return errDocument
		}
	}
	var key, at string
	err = a.DB.QueryRowContext(ctx, `SELECT storage_key, uploaded_at FROM document_versions WHERE document_id = ? AND number = ?`, id, number).Scan(&key, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return errDocument
	}
	if err != nil {
		return err
	}
	if view && !d.Readable {
		q := url.Values{}
		if number != d.Version {
			q.Set("version", strconv.Itoa(number))
		}
		http.Redirect(w, r, "/api/documents/"+strconv.FormatInt(id, 10)+"/download?"+q.Encode(), http.StatusFound)
		return nil
	}
	f, err := os.Open(filepath.Join(a.documentDir(), key))
	if err != nil {
		return err // logged with the path; the reader is told the server failed
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": d.Name}))
	if view {
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": d.Name}))
	}
	// Uploaded files never run as part of this site, even opened directly.
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox; frame-ancestors 'none'")
	h.Set("Cache-Control", "private, no-store")
	// Browsers fetch large files in pieces; only the first piece counts.
	if from := r.Header.Get("Range"); p != nil && r.Method == "GET" && (from == "" || strings.HasPrefix(from, "bytes=0-")) {
		user := p.UserID
		if p.ActorID != 0 {
			user = p.ActorID
		}
		if _, err := a.DB.ExecContext(ctx, `INSERT INTO document_downloads (document_id, version, user_id, at) VALUES (?,?,?,?)`, id, number, user, platformStamp(platformNow())); err != nil {
			return err
		}
	}
	http.ServeContent(w, r, "", st.ModTime(), f)
	return nil
}

func (a *API) documentLimit(ctx context.Context) (int64, error) {
	var s struct{ MaxMegabytes int64 }
	err := settings.Read(ctx, a.DB, "documents", &s)
	return s.MaxMegabytes << 20, err
}

// documentFile is an upload that has reached the disk but not the database.
type documentFile struct {
	fields    map[string]string
	key, sum  string
	filename  string
	size      int64
	dir       string
	committed bool
}

func (f *documentFile) discard() {
	if f.key != "" && !f.committed {
		if err := os.Remove(filepath.Join(f.dir, f.key)); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Error("removing an unused upload", "err", err)
		}
	}
}

// receive streams a multipart form to disk, so a large file never sits in memory.
func (a *API) documentReceive(w http.ResponseWriter, r *http.Request) (f *documentFile, err error) {
	limit, err := a.documentLimit(r.Context())
	if err != nil {
		return nil, err
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+1<<20) // the form around the file
	parts, err := r.MultipartReader()
	if err != nil {
		return nil, &httpx.Error{Status: 400, Code: "bad_form", Message: "Send the file as multipart/form-data"}
	}
	f = &documentFile{fields: map[string]string{}, dir: a.documentDir()}
	defer func() {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			err = &httpx.Error{Status: 413, Code: "too_large", Message: "The file is larger than allowed", Details: map[string]int64{"bytes": limit}}
		}
		if err != nil {
			f.discard()
		}
	}()
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return f, err
	}
	for {
		part, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		var tooBig *http.MaxBytesError
		if err != nil && !errors.As(err, &tooBig) {
			return f, &httpx.Error{Status: 400, Code: "bad_form", Message: "The upload was cut short"}
		}
		if err != nil {
			return f, err
		}
		if part.FormName() == "file" {
			if f.key != "" {
				return f, &httpx.Error{Status: 400, Code: "bad_form", Message: "Send one file at a time"}
			}
			if err := f.write(part, limit); err != nil {
				return f, err
			}
			continue
		}
		b, err := io.ReadAll(io.LimitReader(part, 64<<10))
		if err != nil {
			return f, err
		}
		f.fields[part.FormName()] = string(b)
	}
	return f, nil
}

func (f *documentFile) write(part *multipart.Part, limit int64) error {
	f.filename = part.FileName()
	f.key = strings.ToLower(rand.Text())
	out, err := os.OpenFile(filepath.Join(f.dir, f.key), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	sum := sha256.New()
	if f.size, err = io.Copy(io.MultiWriter(out, sum), io.LimitReader(part, limit+1)); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		return &httpx.Error{Status: 400, Code: "bad_form", Message: "The upload was cut short"}
	}
	if f.size > limit {
		return &http.MaxBytesError{Limit: limit}
	}
	f.sum = hex.EncodeToString(sum.Sum(nil))
	return out.Sync()
}

func documentName(c check, field string, v *string) {
	c.text(field, v, true, 100)
	if c[field] == "" && (strings.ContainsFunc(*v, func(r rune) bool { return unicode.IsControl(r) || r == '/' || r == '\\' }) || strings.Trim(*v, ".") == "") {
		c[field] = "characters"
	}
}

// documentPlace checks that a folder belongs to the same library.
func documentPlace(ctx context.Context, q platformQuery, folder *int64, member int64, field string) error {
	if folder == nil {
		return nil
	}
	f, err := getDocumentFolder(ctx, q, *folder)
	var e *httpx.Error
	if errors.As(err, &e) && e.Status == 404 || err == nil && memberOf(f.MemberID) != member {
		return httpx.Invalid(map[string]string{field: "missing"})
	}
	return err
}

func documentTaken(err error) error {
	return taken(err, "index 'documents_name'", "name")
}

// documentUpload creates a document when id is 0 and adds a version otherwise.
func (a *API) documentUpload(w http.ResponseWriter, r *http.Request, id int64) error {
	if id != 0 { // before accepting a large body for nothing
		if _, err := getDocument(r.Context(), a.DB, id); err != nil {
			return err
		}
	}
	f, err := a.documentReceive(w, r)
	if err != nil {
		return err
	}
	defer f.discard()
	in := Document{Name: f.fields["name"], Description: f.fields["description"], MinRole: f.fields["minRole"]}
	if in.Name == "" && f.filename != "" {
		in.Name = filepath.Base(strings.ReplaceAll(f.filename, `\`, "/"))
	}
	note, c := f.fields["note"], check{}
	c.text("note", &note, false, 500)
	switch {
	case f.key == "":
		c["file"] = "required"
	case f.size == 0:
		c["file"] = "empty"
	}
	if want := strings.ToLower(strings.TrimSpace(f.fields["sha256"])); want != "" && want != f.sum {
		c["sha256"] = "mismatch"
	}
	if id == 0 {
		documentName(c, "name", &in.Name)
		c.text("description", &in.Description, false, 4000)
		for field, into := range map[string]**int64{"memberId": &in.MemberID, "folderId": &in.FolderID} {
			if raw := f.fields[field]; raw != "" {
				n, err := strconv.ParseInt(raw, 10, 64)
				if err != nil || n < 1 {
					c[field] = "missing"
				}
				*into = &n
			}
		}
		documentRole(c, &in)
	}
	if err := c.err(); err != nil {
		return err
	}
	// The body may have taken longer than the request's own time limit.
	ctx := context.WithoutCancel(r.Context())
	now, user := platformStamp(platformNow()), identity.From(ctx).UserID
	var out Document
	err = a.tx(ctx, func(tx *sql.Tx) error {
		action, before := "create", any(nil)
		if id == 0 {
			if in.MemberID != nil {
				var ok bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE id = ?)`, *in.MemberID).Scan(&ok); err != nil {
					return err
				}
				if !ok {
					return httpx.Invalid(map[string]string{"memberId": "missing"})
				}
			}
			if err := documentPlace(ctx, tx, in.FolderID, memberOf(in.MemberID), "folderId"); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `INSERT INTO documents (member_id, folder_id, name, description, min_role, updated_at) VALUES (?,?,?,?,?,?) RETURNING id`,
				in.MemberID, in.FolderID, in.Name, in.Description, in.MinRole, now).Scan(&id); err != nil {
				return documentTaken(err)
			}
		} else {
			old, err := getDocument(ctx, tx, id)
			if err != nil {
				return err
			}
			before, action = old, "update"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO document_versions (document_id, number, size, sha256, storage_key, note, uploaded_by, uploaded_at)
			SELECT ?1, coalesce(max(number),0) + 1, ?2, ?3, ?4, ?5, ?6, ?7 FROM document_versions WHERE document_id = ?1`, id, f.size, f.sum, f.key, note, user, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET updated_at = ? WHERE id = ?`, now, id); err != nil {
			return err
		}
		if out, err = getDocument(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "document", id, memberOf(out.MemberID), out.Name, before, out)
	})
	if err != nil {
		return err
	}
	f.committed = true
	return httpx.JSON(w, 200, out)
}

func documentRole(c check, d *Document) {
	if d.MinRole == "" {
		d.MinRole = string(identity.Operator) // nothing is published by accident
	}
	if !slices.Contains(documentRank, d.MinRole) || d.MemberID != nil && d.MinRole == "public" {
		c["minRole"] = "choice"
	}
}

func (a *API) documentEdit(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Name, Description, MinRole string
		FolderID                   *int64
		Revision                   int64 // see fresh
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var out Document
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := getDocument(ctx, tx, id)
		if err != nil {
			return err
		}
		if in.Revision < 1 {
			return httpx.Invalid(map[string]string{"revision": "required"})
		}
		if err := fresh(ctx, tx, "document", id, in.Revision, old.Revision, old); err != nil {
			return err
		}
		c, known, d, was := check{}, check{}, Document{MemberID: old.MemberID, MinRole: in.MinRole}, old
		documentName(c, "name", &in.Name)
		documentName(known, "name", &was.Name)
		c.text("description", &in.Description, false, 4000)
		documentRole(c, &d)
		if err := c.keep(known, was, map[string]any{"name": in.Name}); err != nil {
			return err
		}
		if err := documentPlace(ctx, tx, in.FolderID, memberOf(old.MemberID), "folderId"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET name = ?, description = ?, min_role = ?, folder_id = ? WHERE id = ?`, in.Name, in.Description, d.MinRole, in.FolderID, id); err != nil {
			return documentTaken(err)
		}
		if out, err = getDocument(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "document", id, memberOf(out.MemberID), out.Name, old, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// documentKeys lists stored files, which are removed only after the commit.
func documentKeys(ctx context.Context, tx *sql.Tx, where string, id int64) ([]string, error) {
	rs, err := tx.QueryContext(ctx, `SELECT v.storage_key FROM document_versions v JOIN documents d ON d.id = v.document_id WHERE `+where, id)
	return collect(rs, err, func(rs *sql.Rows, k *string) error { return rs.Scan(k) })
}

func (a *API) documentRemove(keys []string) {
	for _, k := range keys {
		// A file that cannot go now is picked up by the nightly clean-up.
		if err := os.Remove(filepath.Join(a.documentDir(), k)); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("removing a deleted document", "err", err)
		}
	}
}

func (a *API) documentDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var keys []string
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := getDocument(ctx, tx, id)
		if err != nil {
			return err
		}
		if keys, err = documentKeys(ctx, tx, `d.id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "document", id, memberOf(old.MemberID), old.Name, old, nil)
	})
	if err != nil {
		return err
	}
	a.documentRemove(keys)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *API) documentVersions(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if _, err := getDocument(r.Context(), a.DB, id); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT v.number, v.size, v.sha256, v.note, coalesce(u.username, v.uploaded_by_username, ''), v.uploaded_at FROM document_versions v LEFT JOIN users u ON u.id = v.uploaded_by WHERE v.document_id = ? ORDER BY v.number DESC`, id)
	list, err := collect(rs, err, func(rs *sql.Rows, v *DocumentVersion) error {
		return rs.Scan(&v.Number, &v.Size, &v.SHA256, &v.Note, &v.UploadedBy, &v.UploadedAt)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"items": list})
}

// documentDownloads lists who fetched a document, one line per person.
func (a *API) documentDownloads(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if _, err := getDocument(r.Context(), a.DB, id); err != nil {
		return err
	}
	type row struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
		Name     string `json:"name"`
		Times    int    `json:"times"`
		Version  int    `json:"version"` // newest one fetched
		First    string `json:"first"`
		Last     string `json:"last"`
	}
	q := parseList(r, map[string]string{"last": "7 DESC", "username": "2"}, "last")
	page := Page[row]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(DISTINCT user_id) FROM document_downloads WHERE document_id = ?`, id).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT d.user_id, coalesce(u.username, d.username, ''), coalesce(u.name, d.name, ''), count(*), max(d.version), min(d.at), max(d.at) FROM document_downloads d LEFT JOIN users u ON u.id = d.user_id
		WHERE d.document_id = ? GROUP BY d.user_id ORDER BY `+q.Order+`, d.user_id LIMIT ? OFFSET ?`, id, q.Limit, q.Offset)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, x *row) error {
		return rs.Scan(&x.ID, &x.Username, &x.Name, &x.Times, &x.Version, &x.First, &x.Last)
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

// documentFolders lists a whole library's folders for a "move to" choice.
func (a *API) documentFolders(w http.ResponseWriter, r *http.Request) error {
	member, err := documentScope(r)
	if err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT f.id, f.member_id, f.parent_id, f.name, f.description, (SELECT count(*) FROM documents WHERE folder_id = f.id), f.version FROM document_folders f WHERE coalesce(f.member_id,0) = ? ORDER BY f.name COLLATE NOCASE`, member)
	list, err := collect(rs, err, func(rs *sql.Rows, f *DocumentFolder) error {
		return rs.Scan(&f.ID, &f.MemberID, &f.ParentID, &f.Name, &f.Description, &f.Documents, &f.Version)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"items": list})
}

func (a *API) documentSaveFolder(w http.ResponseWriter, r *http.Request, id int64) error {
	var in struct {
		Name, Description  string
		MemberID, ParentID *int64
		Version            int64 // see fresh
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	documentName(c, "name", &in.Name)
	c.text("description", &in.Description, false, 4000)
	ctx := r.Context()
	var out DocumentFolder
	err := a.tx(ctx, func(tx *sql.Tx) error {
		action, before, known := "create", any(nil), check{}
		if id != 0 {
			old, err := getDocumentFolder(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "document_folder", id, in.Version, old.Version, old); err != nil {
				return err
			}
			before, action, in.MemberID = old, "update", old.MemberID // a folder never changes library
			documentName(known, "name", &old.Name)
		}
		if err := c.keep(known, before, map[string]any{"name": in.Name}); err != nil {
			return err
		}
		if id == 0 && in.MemberID != nil {
			var ok bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE id = ?)`, *in.MemberID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return httpx.Invalid(map[string]string{"memberId": "missing"})
			}
		}
		if err := documentPlace(ctx, tx, in.ParentID, memberOf(in.MemberID), "parentId"); err != nil {
			return err
		}
		var err error
		if id == 0 {
			err = tx.QueryRowContext(ctx, `INSERT INTO document_folders (member_id, parent_id, name, description) VALUES (?,?,?,?) RETURNING id`, in.MemberID, in.ParentID, in.Name, in.Description).Scan(&id)
		} else {
			if in.ParentID != nil {
				var inside bool
				if err := tx.QueryRowContext(ctx, documentBelow+`SELECT EXISTS (SELECT 1 FROM below WHERE id = ?2)`, id, *in.ParentID).Scan(&inside); err != nil {
					return err
				}
				if inside {
					return httpx.Invalid(map[string]string{"parentId": "loop"})
				}
			}
			_, err = tx.ExecContext(ctx, `UPDATE document_folders SET parent_id = ?, name = ?, description = ? WHERE id = ?`, in.ParentID, in.Name, in.Description, id)
		}
		if err != nil {
			return taken(err, "index 'document_folders_name'", "name")
		}
		if out, err = getDocumentFolder(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "document_folder", id, memberOf(out.MemberID), out.Name, before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

const documentBelow = `WITH RECURSIVE below(id) AS (SELECT ?1 UNION SELECT f.id FROM document_folders f JOIN below ON f.parent_id = below.id) `

// documentDeleteFolder removes everything inside as well. Without
// ?contents=delete it refuses a folder that is not empty and says what is in it.
func (a *API) documentDeleteFolder(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var keys []string
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := getDocumentFolder(ctx, tx, id)
		if err != nil {
			return err
		}
		var count struct {
			Folders   int `json:"folders"`
			Documents int `json:"documents"`
		}
		if err := tx.QueryRowContext(ctx, documentBelow+`SELECT (SELECT count(*) - 1 FROM below), (SELECT count(*) FROM documents WHERE folder_id IN (SELECT id FROM below))`, id).Scan(&count.Folders, &count.Documents); err != nil {
			return err
		}
		if count.Folders+count.Documents > 0 && r.URL.Query().Get("contents") != "delete" {
			return &httpx.Error{Status: 409, Code: "folder_not_empty", Message: "The folder is not empty", Details: count}
		}
		if keys, err = documentKeys(ctx, tx, `d.folder_id IN (`+documentBelow+`SELECT id FROM below)`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM document_folders WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "document_folder", id, memberOf(old.MemberID), old.Name, map[string]any{"name": old.Name, "folders": count.Folders, "documents": count.Documents}, nil)
	})
	if err != nil {
		return err
	}
	a.documentRemove(keys)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
