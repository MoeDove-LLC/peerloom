// Package httpx holds the JSON conventions shared by every handler.
package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
)

const maxBody = 1 << 20

// Error is a failure that is safe to show. Code is stable for translation in
// the UI; Fields maps form field names to codes for inline display.
type Error struct {
	Status  int               `json:"-"`
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
	Details any               `json:"details,omitempty"` // for example, what blocks a deletion
}

func (e *Error) Error() string { return e.Message }

func NotFound(what string) *Error {
	return &Error{Status: 404, Code: "not_found", Message: what + " not found"}
}
func Invalid(fields map[string]string) *Error {
	return &Error{Status: 422, Code: "invalid", Message: "Some fields need attention", Fields: fields}
}

type Handler func(w http.ResponseWriter, r *http.Request) error

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h(w, r); err != nil {
		Fail(w, r, err)
	}
}

func Fail(w http.ResponseWriter, r *http.Request, err error) {
	var e *Error
	var full interface{ Busy() bool } // from internal/db: writers queued for too long
	switch {
	case errors.As(err, &e):
	case errors.As(err, &full) && full.Busy():
		slog.WarnContext(r.Context(), "request turned away", "method", r.Method, "path", r.URL.Path, "err", err)
		w.Header().Set("Retry-After", "5")
		e = &Error{Status: 503, Code: "busy", Message: "The server is busy with other changes and saved nothing. Try again in a moment"}
	default:
		slog.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		e = &Error{Status: 500, Code: "internal", Message: "Something went wrong on the server"}
	}
	JSON(w, e.Status, map[string]any{"error": e})
}

func JSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

// Decode reads one JSON object and rejects unknown fields, so a misspelt
// field is reported instead of silently ignored.
func Decode(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return &Error{Status: 413, Code: "too_large", Message: "Request body is too large"}
		}
		return &Error{Status: 400, Code: "bad_json", Message: "Invalid request body: " + err.Error()}
	}
	if err := d.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return &Error{Status: 400, Code: "bad_json", Message: "Request body must hold a single JSON object"}
	}
	return nil
}

// SameHost is the CheckRedirect of programs that send an API key: a redirect
// leads to the same host only, and never from https back to http. Any other one
// is the answer, so whoever started the program sees that the address is wrong.
func SameHost(next *http.Request, before []*http.Request) error {
	from := before[len(before)-1].URL
	if len(before) > 3 || next.URL.Host != from.Host || from.Scheme == "https" && next.URL.Scheme != "https" {
		return http.ErrUseLastResponse
	}
	return nil
}
