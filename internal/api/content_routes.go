package api

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
)

// contentRoutes registers logos, the pages an exchange writes itself and the
// list of members for its website.
func (a *API) contentRoutes(operator, viewer, public chi.Router) {
	own := viewer.With(a.needs(fnLogos))
	handle(own, "GET", "/members/{id}/logo", a.logoGet)
	handle(own, "POST", "/members/{id}/logo", a.logoUpload)
	handle(own, "DELETE", "/members/{id}/logo", a.logoDelete)
	handle(operator, "GET", "/members/logos", a.logoGallery)

	handle(operator, "GET", "/settings/logo", a.siteLogoGet)
	handle(operator, "POST", "/settings/logo", a.siteLogoUpload)
	handle(operator, "DELETE", "/settings/logo", a.siteLogoDelete)

	handle(public, "GET", "/pages", a.pageMenu)
	handle(public, "GET", "/pages/{slug}", a.pageRead)
	handle(public, "GET", "/pages/{slug}/files/{name}", a.pageFile)
	handle(operator, "GET", "/own-pages", a.pageList)
	handle(operator, "POST", "/own-pages", func(w http.ResponseWriter, r *http.Request) error { return a.pageSave(w, r, 0) })
	handle(operator, "GET", "/own-pages/{id}", a.pageOne)
	handle(operator, "PUT", "/own-pages/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.pageSave(w, r, id)
	})
	handle(operator, "DELETE", "/own-pages/{id}", a.pageDelete)
	handle(operator, "POST", "/own-pages/{id}/move", a.pageMove)
	handle(operator, "POST", "/own-pages/{id}/files", a.pageAddFile)
	handle(operator, "DELETE", "/own-pages/{id}/files/{file}", a.pageDeleteFile)

	handle(public, "GET", "/v4/public/content/members/0/list.json", a.websiteMembers)
}

// ContentLinks registers addresses at the root of the site that websites and
// bookmarks point at.
func (a *API) ContentLinks(r chi.Router) {
	handle(r, "GET", "/logos/{a}/{b}/{file}", a.logoFile)
	handle(r, "GET", "/logos/exchange/{file}", a.siteLogoFile)
	handle(r, "GET", "/content/members/0/list.json", a.websiteMembers)
}

// contentReceive reads the one file of a form into memory. Only for small ones.
func contentReceive(w http.ResponseWriter, r *http.Request, limit int64) (name string, data []byte, err error) {
	broken := &httpx.Error{Status: 400, Code: "bad_form", Message: "Send one file as multipart/form-data"}
	r.Body = http.MaxBytesReader(w, r.Body, limit+64<<10) // the form around the file
	form, err := r.MultipartReader()
	if err != nil {
		return "", nil, broken
	}
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		var tooBig *http.MaxBytesError
		if err == nil && part.FormName() == "file" && data == nil {
			name = patchFileName(part.FileName())
			data, err = io.ReadAll(part)
		} else if err == nil {
			return "", nil, broken
		}
		if errors.As(err, &tooBig) || int64(len(data)) > limit {
			return "", nil, &httpx.Error{Status: 413, Code: "too_large", Message: "The file is larger than allowed", Details: map[string]int64{"bytes": limit}}
		}
		if err != nil {
			return "", nil, broken
		}
	}
	if len(data) == 0 {
		return "", nil, httpx.Invalid(map[string]string{"file": "required"})
	}
	return name, data, nil
}

// contentStore leaves either the whole file or nothing under the name.
func contentStore(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "new-")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		err = errors.Join(err, os.Remove(f.Name()))
	}
	return err
}

// contentPicture answers with a picture somebody uploaded. Opened by itself it
// must not act as a part of this site.
func contentPicture(w http.ResponseWriter, media, cache string) {
	h := w.Header()
	h.Set("Content-Type", media)
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	h.Set("Cache-Control", cache)
}

// The address of a logo changes with its content.
const contentForGood = "public, max-age=31536000, immutable"
