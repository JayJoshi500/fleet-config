// Package api is the HTTP layer of the Config API.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/example/fleet-config/internal/store"
	"github.com/example/fleet-config/internal/validate"
)

type Server struct {
	store      *store.Store
	hub        *Hub
	log        *slog.Logger
	agentToken string
	ready      atomic.Bool
}

// New builds the server. agentToken, if non-empty, is required (as a Bearer
// token) on the agent read path only.
func New(st *store.Store, log *slog.Logger, agentToken string) *Server {
	s := &Server{store: st, hub: NewHub(), log: log, agentToken: agentToken}
	s.ready.Store(true)
	return s
}

// SetReady flips /readyz; used at the start of graceful shutdown.
func (s *Server) SetReady(v bool) { s.ready.Store(v) }

// Close releases long-poll waiters. Call before http.Server.Shutdown.
func (s *Server) Close() { s.hub.Close() }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", s.readyz)

	mux.HandleFunc("GET /api/sites", s.listSites)
	mux.HandleFunc("POST /api/sites", s.createSite)
	mux.HandleFunc("GET /api/sites/{id}", s.getSite)
	mux.HandleFunc("PUT /api/sites/{id}", s.updateSite)
	mux.HandleFunc("DELETE /api/sites/{id}", s.deleteSite)
	mux.HandleFunc("GET /api/sites/{id}/devices", s.listSiteDevices)
	mux.HandleFunc("POST /api/sites/{id}/devices", s.createDevice)

	mux.HandleFunc("GET /api/devices", s.listDevices)
	mux.HandleFunc("GET /api/devices/{id}", s.getDevice)
	mux.HandleFunc("PUT /api/devices/{id}", s.updateDevice)
	mux.HandleFunc("DELETE /api/devices/{id}", s.deleteDevice)

	mux.HandleFunc("GET /api/devices/{id}/config", s.getConfig) // agent read path
	mux.HandleFunc("PUT /api/devices/{id}/config", s.putConfig)
	mux.HandleFunc("GET /api/devices/{id}/versions", s.listVersions)
	mux.HandleFunc("GET /api/devices/{id}/versions/{version}", s.getVersion)
	mux.HandleFunc("POST /api/devices/{id}/rollback", s.rollback)

	return s.recoverer(s.logging(s.requireAuthor(mux)))
}

// ---- middleware ----

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (s *Server) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		lvl := slog.LevelInfo
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			lvl = slog.LevelDebug
		}
		s.log.Log(r.Context(), lvl, "request",
			"method", r.Method, "path", r.URL.Path, "status", sw.status,
			"duration_ms", time.Since(start).Milliseconds(), "author", r.Header.Get("X-User"))
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic in handler", "panic", fmt.Sprint(rec), "path", r.URL.Path)
				writeError(w, http.StatusInternalServerError, "internal", "internal error", nil)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// requireAuthor enforces the "every write records an author" rule. There is no
// authentication: X-User is trusted, as the brief allows.
func (s *Server) requireAuthor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Method != http.MethodGet && r.Method != http.MethodHead {
			a := strings.TrimSpace(r.Header.Get("X-User"))
			if a == "" || len(a) > 100 {
				writeError(w, http.StatusBadRequest, "author_required", "writes need an X-User header (1-100 characters)", nil)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ---- helpers ----

type errorDetail struct {
	Code    string                `json:"code"`
	Message string                `json:"message"`
	Fields  []validate.FieldError `json:"fields,omitempty"`
}

type errorBody struct {
	Error   errorDetail          `json:"error"`
	Current *store.ConfigVersion `json:"current,omitempty"` // set on 409 version_conflict
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string, fields []validate.FieldError) {
	writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: msg, Fields: fields}})
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body is not valid for this endpoint: "+err.Error(), nil)
		return false
	}
	return true
}

func pathInt(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || n < 1 {
		writeError(w, http.StatusBadRequest, "invalid_id", name+" must be a positive integer", nil)
		return 0, false
	}
	return n, true
}

func author(r *http.Request) string { return strings.TrimSpace(r.Header.Get("X-User")) }

func etag(v int) string { return `"` + strconv.Itoa(v) + `"` }

func etagMatches(header, tag string) bool {
	if header == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if part == "*" || part == tag {
			return true
		}
	}
	return false
}

func (s *Server) storeErr(w http.ResponseWriter, r *http.Request, err error) {
	var ce *store.ConflictError
	switch {
	case errorsIs(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "resource not found", nil)
	case errorsIs(err, store.ErrDuplicate):
		writeError(w, http.StatusConflict, "duplicate", "a resource with that name already exists", nil)
	case errorsIs(err, store.ErrInUse):
		writeError(w, http.StatusConflict, "in_use", "resource is still referenced (delete its devices first)", nil)
	case asConflict(err, &ce):
		cur := ce.Current
		w.Header().Set("ETag", etag(cur.Version))
		writeJSON(w, http.StatusConflict, errorBody{
			Error: errorDetail{Code: "version_conflict", Message: fmt.Sprintf(
				"the configuration was changed by %s and is now version %d; your edit was based on an older version", cur.Author, cur.Version)},
			Current: &cur,
		})
	case r.Context().Err() != nil:
		// client went away; nothing useful to send
	default:
		s.log.Error("store error", "err", err, "path", r.URL.Path)
		writeError(w, http.StatusInternalServerError, "internal", "internal error", nil)
	}
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if !s.ready.Load() {
		writeError(w, http.StatusServiceUnavailable, "shutting_down", "shutting down", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "db_unavailable", "database not reachable", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) agentAuthorized(r *http.Request) bool {
	if s.agentToken == "" {
		return true
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.agentToken)) == 1
}
