package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// PatchFileLimit is the largest upload in bytes.
const PatchFileLimit = 25 << 20

type PatchFile struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"` // detected from the content, not taken from the sender
	Size       int64  `json:"size"`
	Private    bool   `json:"private"`
	UploadedBy string `json:"uploadedBy,omitempty"`
	UploadedAt string `json:"uploadedAt"`

	key     string
	port    *int64
	history *int64
	member  *int64 // of the assignment the file belongs to, past or present
	sum     string
}

func (a *API) patchFileRoutes(operator, viewer chi.Router) {
	handle(operator, "POST", "/patch/ports/{id}/files", a.uploadPatchFile)
	handle(operator, "PATCH", "/patch/files/{id}", a.sharePatchFile)
	handle(operator, "DELETE", "/patch/files/{id}", a.deletePatchFile)
	handle(viewer, "GET", "/patch/files/{id}", a.downloadPatchFile)
}

// patchPath keeps uploads two levels deep, away from everything served.
func (a *API) patchPath(key string) string {
	return filepath.Join(a.FilesDir, "patch", key[:min(2, len(key))], key)
}

const patchFileSelect = `SELECT f.id, f.name, f.media_type, f.size, f.private, coalesce(f.uploaded_by,''), f.uploaded_at, coalesce(f.storage_key,''), f.patch_port_id, f.history_id, coalesce(p.member_id, h.member_id), f.sha256
	FROM patch_files f LEFT JOIN patch_ports p ON p.id = f.patch_port_id LEFT JOIN patch_history h ON h.id = f.history_id WHERE `

func (f *PatchFile) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&f.ID, &f.Name, &f.Type, &f.Size, &f.Private, &f.UploadedBy, &f.UploadedAt, &f.key, &f.port, &f.history, &f.member, &f.sum)
}

func patchFilesOf(ctx context.Context, q patchQuerier, where string, args ...any) ([]PatchFile, error) {
	rs, err := q.QueryContext(ctx, patchFileSelect+where+` ORDER BY f.id`, args...)
	return collect(rs, err, func(rs *sql.Rows, f *PatchFile) error { return f.scan(rs) })
}

func getPatchFile(ctx context.Context, q patchQuerier, id int64) (f PatchFile, err error) {
	err = f.scan(q.QueryRowContext(ctx, patchFileSelect+`f.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("File")
	}
	return f, err
}

// patchFileKeys finds stored files of the ports (alias p) that match, both
// current and archived.
func patchFileKeys(ctx context.Context, q patchQuerier, where string, arg any) ([]string, error) {
	rs, err := q.QueryContext(ctx, `SELECT f.storage_key FROM patch_files f LEFT JOIN patch_history h ON h.id = f.history_id JOIN patch_ports p ON p.id = coalesce(f.patch_port_id, h.patch_port_id) WHERE f.storage_key IS NOT NULL AND `+where, arg)
	return collect(rs, err, func(rs *sql.Rows, k *string) error { return rs.Scan(k) })
}

func patchFileName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, "")))
	if rs := []rune(name); len(rs) > 200 { // keep the end, where the extension is
		name = string(rs[:180]) + "…" + string(rs[len(rs)-19:])
	}
	if strings.Trim(name, ". ") == "" {
		return ""
	}
	return name
}

// uploadPatchFile takes one file as multipart form data. A file belongs to a
// connection, so a free port cannot have any, and it is private unless the
// form says private=false.
func (a *API) uploadPatchFile(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	p, err := getPatchPort(ctx, a.DB, id)
	if err != nil {
		return err
	}
	if !patchInUse(p.State) {
		return patchConflict("not_allocated", "Files belong to a connection, and this port has none", nil)
	}
	r.Body = http.MaxBytesReader(w, r.Body, PatchFileLimit+1<<20)
	form, err := r.MultipartReader()
	if err != nil {
		return &httpx.Error{Status: 400, Code: "bad_form", Message: "Send the file as multipart/form-data"}
	}
	f := PatchFile{Private: true}
	saved := false
	defer func() {
		if !saved && f.key != "" {
			os.Remove(a.patchPath(f.key))
		}
	}()
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return patchUploadError(err)
		}
		switch part.FormName() {
		case "private":
			b, err := io.ReadAll(io.LimitReader(part, 16))
			if err != nil {
				return patchUploadError(err)
			}
			f.Private = string(b) != "false"
		case "file":
			if f.key != "" {
				return httpx.Invalid(map[string]string{"file": "one_file"})
			}
			// FileName drops directories itself, and only for the local system.
			if f.Name = patchFileName(part.FileName()); f.Name == "" {
				return httpx.Invalid(map[string]string{"file": "name"})
			}
			if err := a.storePatchFile(part, &f); err != nil {
				return patchUploadError(err)
			}
		}
	}
	if f.key == "" || f.Size == 0 {
		return httpx.Invalid(map[string]string{"file": "required"})
	}
	who := identity.From(ctx)
	f.UploadedBy, f.UploadedAt = who.Username, patchStamp()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		// The connection may have ended or moved while the file was arriving.
		now, err := getPatchPort(ctx, tx, p.ID)
		if err != nil {
			return err
		}
		if !patchInUse(now.State) || !patchSame(now.MemberID, p.MemberID) || !patchSame(now.AssignedOn, p.AssignedOn) {
			return patchConflict("not_allocated", "Files belong to a connection, and this port has none", nil)
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO patch_files (patch_port_id, name, media_type, size, sha256, private, uploaded_by, uploaded_at, storage_key) VALUES (?,?,?,?,?,?,?,?,?) RETURNING id`,
			p.ID, f.Name, f.Type, f.Size, f.sum, f.Private, f.UploadedBy, f.UploadedAt, f.key).Scan(&f.ID); err != nil {
			return err
		}
		return audit(ctx, tx, "add_file", "patch_port", p.ID, patchOwner(p), patchReference(p.ID)+" "+f.Name, nil, map[string]any{"file": f.Name, "private": f.Private})
	})
	if err != nil {
		return err
	}
	saved = true
	return httpx.JSON(w, 201, f)
}

func patchUploadError(err error) error {
	var big *http.MaxBytesError
	if errors.As(err, &big) || errors.Is(err, errPatchFileSize) {
		return &httpx.Error{Status: 413, Code: "file_too_large", Message: "The file is too large", Details: map[string]int{"limit": PatchFileLimit}}
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return &httpx.Error{Status: 400, Code: "bad_form", Message: "The upload was cut short"}
	}
	return err
}

var errPatchFileSize = errors.New("file too large")

// storePatchFile writes the content under a random name.
func (a *API) storePatchFile(src io.Reader, f *PatchFile) (err error) {
	var b [16]byte
	rand.Read(b[:])
	key := hex.EncodeToString(b[:])
	path := a.patchPath(key)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	f.key = key
	defer func() { err = errors.Join(err, out.Close()) }()
	head := make([]byte, 512)
	n, err := io.ReadFull(src, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	head = head[:n] // a short read is a small file, or an upload that Copy reports as cut off
	f.Type = http.DetectContentType(head)
	sum := sha256.New()
	to := io.MultiWriter(out, sum)
	if _, err := to.Write(head); err != nil {
		return err
	}
	rest, err := io.Copy(to, io.LimitReader(src, PatchFileLimit+1-int64(n)))
	if err != nil {
		return err
	}
	if f.Size = int64(n) + rest; f.Size > PatchFileLimit {
		return errPatchFileSize
	}
	f.sum = hex.EncodeToString(sum.Sum(nil))
	return out.Sync()
}

// openPatchFile opens a stored file, or explains that it is gone.
func (a *API) openPatchFile(f PatchFile) (*os.File, error) {
	gone := &httpx.Error{Status: 410, Code: "file_gone", Message: "The stored file is missing"}
	if f.key == "" {
		return nil, gone
	}
	file, err := os.Open(a.patchPath(f.key))
	if errors.Is(err, os.ErrNotExist) {
		slog.Error("stored file is missing", "file", f.ID, "path", a.patchPath(f.key))
		return nil, gone
	}
	return file, err
}

// downloadPatchFile always answers with a download. An uploaded page or image
// must never open inside this site, where it could act as the reader.
func (a *API) downloadPatchFile(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	f, err := getPatchFile(r.Context(), a.DB, id)
	if err != nil {
		return err
	}
	who := identity.From(r.Context())
	if who.Role != identity.Operator && (f.Private || f.member == nil || !who.CanSee(*f.member)) {
		slog.Warn("cross-connect file refused", "file", f.ID, "user", who.UserID)
		return httpx.NotFound("File") // the same answer as for a file that never existed
	}
	file, err := a.openPatchFile(f)
	if err != nil {
		return err
	}
	defer file.Close()
	patchDownload(w, f.Name, "application/octet-stream", "attachment")
	http.ServeContent(w, r, "", time.Time{}, file)
	return nil
}

func patchDownload(w http.ResponseWriter, name, media, how string) {
	h := w.Header()
	h.Set("Content-Type", media)
	h.Set("Content-Disposition", mime.FormatMediaType(how, map[string]string{"filename": name}))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	if how == "attachment" {
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	}
}

func (a *API) sharePatchFile(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Private *bool `json:"private"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Private == nil {
		return httpx.Invalid(map[string]string{"private": "required"})
	}
	ctx := r.Context()
	var f PatchFile
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if f, err = getPatchFile(ctx, tx, id); err != nil || f.Private == *in.Private {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE patch_files SET private = ? WHERE id = ?`, *in.Private, id); err != nil {
			return err
		}
		f.Private = *in.Private
		action := "share_file"
		if f.Private {
			action = "hide_file"
		}
		return auditPatchFile(ctx, tx, action, f, map[string]any{"file": f.Name, "private": !f.Private}, map[string]any{"file": f.Name, "private": f.Private})
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, f)
}

func (a *API) deletePatchFile(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var f PatchFile
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if f, err = getPatchFile(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM patch_files WHERE id = ?`, id); err != nil {
			return err
		}
		return auditPatchFile(ctx, tx, "delete_file", f, map[string]any{"file": f.Name, "private": f.Private}, nil)
	})
	if err != nil {
		return err
	}
	if f.key == "" {
		return a.patchGone(w, nil)
	}
	return a.patchGone(w, []string{f.key})
}

func auditPatchFile(ctx context.Context, tx *sql.Tx, action string, f PatchFile, before, after any) error {
	var port, member int64
	if f.port != nil {
		port = *f.port
	} else if err := tx.QueryRowContext(ctx, `SELECT patch_port_id FROM patch_history WHERE id = ?`, f.history).Scan(&port); err != nil {
		return err
	}
	if f.member != nil {
		member = *f.member
	}
	return audit(ctx, tx, action, "patch_port", port, member, patchReference(port)+" "+f.Name, before, after)
}

var patchStored = regexp.MustCompile(`^[0-9a-f]{32}$`)

// PatchOrphans finds stored files that no record mentions, such as those left
// when the disk failed during a deletion, and deletes them unless dry is set.
// Files younger than an hour may belong to an upload that is still running.
func (a *API) PatchOrphans(ctx context.Context, dry bool) (found []string, err error) {
	root := filepath.Join(a.FilesDir, "patch")
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		name := d.Name()
		if !d.Type().IsRegular() || !patchStored.MatchString(name) || filepath.Base(filepath.Dir(path)) != name[:2] {
			return nil // not one of ours
		}
		info, err := d.Info()
		if err != nil || time.Since(info.ModTime()) < time.Hour {
			return err
		}
		var used bool
		if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM patch_files WHERE storage_key = ?)`, name).Scan(&used); err != nil || used {
			return err
		}
		if !dry {
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("delete %s: %w", path, err)
			}
		}
		found = append(found, path)
		return nil
	})
	return found, err
}
