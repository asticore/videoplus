// Package httpx holds the small helpers every API handler uses.
package httpx

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
)

// Access is who may call a route.
type Access int

const (
	Public Access = iota // no sign-in
	User                 // any signed-in user
	Admin                // admins only
)

// Route is one API endpoint. The API reference is generated from these fields,
// so Summary, Req and Resp are required reading for anyone using the API.
type Route struct {
	Method  string
	Path    string // net/http pattern without the method, such as /api/items/{id}
	Access  Access
	Summary string
	Req     any // zero value of the JSON body, or nil
	Resp    any // zero value of the JSON response, or nil
	Handle  func(w http.ResponseWriter, r *http.Request) error

	// Module is filled in by the server. A route of a disabled module is a 404.
	Module string
}

// Error is a problem that is safe and useful to show to the person.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"error"`
}

func (e *Error) Error() string { return e.Message }

func newErr(status int, code, format string, a ...any) error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, a...)}
}

func BadRequest(format string, a ...any) error {
	return newErr(http.StatusBadRequest, "bad_request", format, a...)
}
func Unauthorized(format string, a ...any) error {
	return newErr(http.StatusUnauthorized, "unauthorized", format, a...)
}
func Forbidden(format string, a ...any) error {
	return newErr(http.StatusForbidden, "forbidden", format, a...)
}
func NotFound(format string, a ...any) error {
	return newErr(http.StatusNotFound, "not_found", format, a...)
}
func Conflict(format string, a ...any) error {
	return newErr(http.StatusConflict, "conflict", format, a...)
}
func TooMany(format string, a ...any) error {
	return newErr(http.StatusTooManyRequests, "too_many_requests", format, a...)
}
func Unavailable(format string, a ...any) error {
	return newErr(http.StatusServiceUnavailable, "unavailable", format, a...)
}

// Adapt turns a handler that returns an error into an http.Handler. Unexpected
// errors are logged in full and shown to the caller only as a generic message.
func Adapt(log *slog.Logger, h func(http.ResponseWriter, *http.Request) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := h(w, r)
		if err == nil || r.Context().Err() != nil {
			return
		}
		var e *Error
		if !errors.As(err, &e) {
			if errors.Is(err, sql.ErrNoRows) {
				e = &Error{Status: http.StatusNotFound, Code: "not_found", Message: "That was not found."}
			} else {
				log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
				e = &Error{Status: http.StatusInternalServerError, Code: "internal", Message: "Something went wrong. The server log has the details."}
			}
		}
		write(w, e.Status, e)
	})
}

// JSON writes v with status 200.
func JSON(w http.ResponseWriter, v any) error { return write(w, http.StatusOK, v) }

// Created writes v with status 201.
func Created(w http.ResponseWriter, v any) error { return write(w, http.StatusCreated, v) }

// NoContent writes an empty 204.
func NoContent(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func write(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

// Body decodes a JSON body of at most 1 MB and rejects unknown fields.
func Body(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return BadRequest("The request body is not valid: %v", err)
	}
	return nil
}

// ID reads a numeric path value such as {id}.
func ID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id < 1 {
		return 0, NotFound("That was not found.")
	}
	return id, nil
}

// QueryInt reads an integer query value and keeps it between lo and hi.
func QueryInt(r *http.Request, name string, def, lo, hi int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil {
		n = def
	}
	return max(lo, min(n, hi))
}
