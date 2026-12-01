package api

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
)

var errNotFound = errors.New("not found")

// problem is an RFC7807-style error body.
type problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, problem{Code: code, Message: msg})
}

func writeErrDetail(w http.ResponseWriter, status int, code, msg, detail string) {
	writeJSON(w, status, problem{Code: code, Message: msg, Detail: detail})
}

// internalErr logs the real cause and answers with a generic 500, so SQL or
// filesystem details never reach the client.
func internalErr(w http.ResponseWriter, what string, err error) {
	log.Printf("api: %s: %v", what, err)
	writeErr(w, http.StatusInternalServerError, "internal", "internal error: "+what)
}

// Request body limits. Everything the panel sends is small; the one larger
// payload is a pasted share link or subscription URL.
const (
	bodyLimit      = 64 << 10
	loginBodyLimit = 4 << 10
)

// decodeJSON reads one JSON value from the request body into dst, rejecting
// unknown fields, oversized bodies and trailing data.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	return decodeJSONLimit(w, r, dst, bodyLimit)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected data after the JSON value")
	}
	return nil
}

// orEmpty turns a nil slice into an empty one so it encodes as [] not null.
func orEmpty[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
