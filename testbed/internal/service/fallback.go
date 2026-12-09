package service

import (
	"net/http"

	"github.com/google/uuid"
)

// ServeHTTP answers unknown routes and wrong methods with the JSON error body; they are not logged or measured.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h, pattern := s.mux.Handler(r)
	if pattern != "" {
		s.mux.ServeHTTP(w, r)
		return
	}
	// The mux's own fallback tells 404 from 405 and computes Allow, so it is run into a discarding writer.
	p := &probe{header: http.Header{}, status: http.StatusNotFound}
	h.ServeHTTP(p, r)

	rid := r.Header.Get("X-Request-ID")
	if rid == "" {
		rid = uuid.Must(uuid.NewV7()).String()
	}
	w.Header().Set("X-Request-ID", rid)
	status, code, msg := http.StatusNotFound, "not_found", "route not found"
	if p.status == http.StatusMethodNotAllowed {
		w.Header().Set("Allow", p.header.Get("Allow"))
		status, code, msg = http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"
	}
	WriteJSON(w, status, ErrorBody{Error: ErrorDetail{Code: code, Message: msg, RequestID: rid}})
}

type probe struct {
	header http.Header
	status int
}

func (p *probe) Header() http.Header         { return p.header }
func (p *probe) Write(b []byte) (int, error) { return len(b), nil }
func (p *probe) WriteHeader(code int)        { p.status = code }
