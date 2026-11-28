// Package httpkit provides shared HTTP plumbing for the adapter layer and the
// cmd binaries. It imports only the standard library (net/http and friends) so
// it stays a neutral lower-layer package with no internal imports (keeps the
// onion layering clean).
package httpkit

import "net/http"

// ResponseRecorder wraps an http.ResponseWriter and records the response
// status code, implementing http.Flusher and http.ResponseWriter.Unwrap for
// SSE and streaming compatibility. Status defaults to http.StatusOK; it is
// set to the first WriteHeader code observed (or http.StatusOK on the first
// Write) and then sticky.
type ResponseRecorder struct {
	http.ResponseWriter
	// Status is the effective response status code after the handler ran.
	Status  int
	written bool
}

// NewResponseRecorder returns a ResponseRecorder wrapping w with Status set
// to http.StatusOK (the implicit status when a handler writes a body without
// an explicit WriteHeader).
func NewResponseRecorder(w http.ResponseWriter) *ResponseRecorder {
	return &ResponseRecorder{ResponseWriter: w, Status: http.StatusOK}
}

// WriteHeader records the response status code and forwards to the wrapped
// writer. The first call wins: a later WriteHeader does not overwrite Status.
func (r *ResponseRecorder) WriteHeader(code int) {
	if !r.written {
		r.Status = code
		r.written = true
	}
	r.ResponseWriter.WriteHeader(code)
}

// Write records an implicit http.StatusOK on first write and forwards to the
// wrapped writer.
func (r *ResponseRecorder) Write(b []byte) (int, error) {
	if !r.written {
		r.written = true
		r.Status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// Flush forwards to the wrapped writer when it supports streaming, so SSE
// handlers can assert http.Flusher on this wrapper.
func (r *ResponseRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap returns the wrapped writer so middlewares and handlers can recover
// the underlying http.ResponseWriter.
func (r *ResponseRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}
