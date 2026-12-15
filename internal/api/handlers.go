package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/example/fleet-config/internal/validate"
)

var typeRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func fe(field, msg string) validate.FieldError { return validate.FieldError{Field: field, Message: msg} }

func checkName(name string) (string, []validate.FieldError) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return name, []validate.FieldError{fe("name", "must be 1-100 characters")}
	}
	return name, nil
}

func checkTZ(tz string) []validate.FieldError {
	if tz == "" || tz == "Local" {
		return []validate.FieldError{fe("timezone", `must be an IANA timezone such as "Europe/Oslo"`)}
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return []validate.FieldError{fe("timezone", `must be an IANA timezone such as "Europe/Oslo"`)}
	}
	return nil
}

func invalid(w http.ResponseWriter, fields []validate.FieldError) {
	writeError(w, http.StatusUnprocessableEntity, "validation_failed", "one or more fields are invalid", fields)
}

// ---- sites ----

type siteIn struct {
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
}

func (s *Server) listSites(w http.ResponseWriter, r *http.Request) {
	out, err := s.store.ListSites(r.Context())
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createSite(w http.ResponseWriter, r *http.Request) {
	var in siteIn
	if !decode(w, r, &in) {
		return
	}
	name, errs := checkName(in.Name)
	errs = append(errs, checkTZ(in.Timezone)...)
	if len(errs) > 0 {
		invalid(w, errs)
		return
	}
	site, err := s.store.CreateSite(r.Context(), name, in.Timezone)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	s.log.Info("site created", "id", site.ID, "author", author(r))
	w.Header().Set("Location", fmt.Sprintf("/api/sites/%d", site.ID))
	writeJSON(w, http.StatusCreated, site)
}

func (s *Server) getSite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	site, err := s.store.GetSite(r.Context(), id)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, site)
}

func (s *Server) updateSite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	var in siteIn
	if !decode(w, r, &in) {
		return
	}
	name, errs := checkName(in.Name)
	errs = append(errs, checkTZ(in.Timezone)...)
	if len(errs) > 0 {
		invalid(w, errs)
		return
	}
	site, err := s.store.UpdateSite(r.Context(), id, name, in.Timezone)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	s.log.Info("site updated", "id", id, "author", author(r))
	writeJSON(w, http.StatusOK, site)
}

func (s *Server) deleteSite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	if err := s.store.DeleteSite(r.Context(), id); err != nil {
		s.storeErr(w, r, err)
		return
	}
	s.log.Info("site deleted", "id", id, "author", author(r))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listSiteDevices(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	if _, err := s.store.GetSite(r.Context(), id); err != nil {
		s.storeErr(w, r, err)
		return
	}
	out, err := s.store.ListDevices(r.Context(), id)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- devices ----

type deviceIn struct {
	Name   string          `json:"name"`
	Type   string          `json:"type"`
	Config json.RawMessage `json:"config"` // optional, create only
}

func checkDevice(in deviceIn) (string, []validate.FieldError) {
	name, errs := checkName(in.Name)
	if !typeRe.MatchString(in.Type) {
		errs = append(errs, fe("type", `must be lowercase letters, digits, "-" or "_" (e.g. "camera", "sensor")`))
	}
	return name, errs
}

func (s *Server) createDevice(w http.ResponseWriter, r *http.Request) {
	siteID, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	var in deviceIn
	if !decode(w, r, &in) {
		return
	}
	name, errs := checkDevice(in)
	cfgRaw := []byte(validate.DefaultConfig)
	if len(in.Config) > 0 {
		cfgRaw = in.Config
	}
	cfg, cfgErrs := validate.Validate(cfgRaw)
	for _, e := range cfgErrs {
		field := "config." + e.Field
		if e.Field == "$" {
			field = "config"
		}
		errs = append(errs, fe(field, e.Message))
	}
	if len(errs) > 0 {
		invalid(w, errs)
		return
	}
	dev, cv, err := s.store.CreateDevice(r.Context(), siteID, name, in.Type, cfg, author(r))
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	s.log.Info("device created", "id", dev.ID, "site_id", siteID, "author", author(r))
	w.Header().Set("Location", fmt.Sprintf("/api/devices/%d", dev.ID))
	writeJSON(w, http.StatusCreated, deviceView{Device: dev, Current: &cv})
}

func (s *Server) listDevices(w http.ResponseWriter, r *http.Request) {
	var siteID int64
	if v := r.URL.Query().Get("site_id"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid_query", "site_id must be a positive integer", nil)
			return
		}
		siteID = n
	}
	out, err := s.store.ListDevices(r.Context(), siteID)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	dev, err := s.store.GetDevice(r.Context(), id)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	cv, err := s.store.GetVersion(r.Context(), id, dev.CurrentVersion)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, deviceView{Device: dev, Current: &cv})
}

func (s *Server) updateDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	var in deviceIn
	if !decode(w, r, &in) {
		return
	}
	name, errs := checkDevice(in)
	if len(errs) > 0 {
		invalid(w, errs)
		return
	}
	dev, err := s.store.UpdateDevice(r.Context(), id, name, in.Type)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	s.log.Info("device updated", "id", id, "author", author(r))
	writeJSON(w, http.StatusOK, dev)
}

func (s *Server) deleteDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	if err := s.store.DeleteDevice(r.Context(), id); err != nil {
		s.storeErr(w, r, err)
		return
	}
	s.hub.Notify(id)
	s.log.Info("device deleted", "id", id, "author", author(r))
	w.WriteHeader(http.StatusNoContent)
}

// ---- config ----

// getConfig is the agent read path. It is deliberately cheap: one indexed
// MAX() query for a 304. With ?wait=N (seconds, capped) and a matching
// If-None-Match it holds the request open until the config changes (long poll).
func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	if !s.agentAuthorized(r) {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid agent token", nil)
		return
	}
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	inm := r.Header.Get("If-None-Match")

	wait := time.Duration(0)
	if v, err := strconv.Atoi(r.URL.Query().Get("wait")); err == nil && v > 0 {
		wait = time.Duration(min(v, 30)) * time.Second
	}
	longPoll := inm != "" && wait > 0

	var ch <-chan struct{}
	if longPoll {
		ch = s.hub.Subscribe(id) // subscribe BEFORE reading, so no change is missed
	}
	cur, err := s.store.CurrentVersionNumber(ctx, id)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	if longPoll {
		timer := time.NewTimer(wait)
		defer timer.Stop()
	poll:
		for etagMatches(inm, etag(cur)) {
			select {
			case <-ch:
				ch = s.hub.Subscribe(id)
				if cur, err = s.store.CurrentVersionNumber(ctx, id); err != nil {
					s.storeErr(w, r, err)
					return
				}
			case <-timer.C:
				break poll
			case <-s.hub.Done():
				break poll
			case <-ctx.Done():
				return
			}
		}
	}

	tag := etag(cur)
	w.Header().Set("ETag", tag)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Config-Version", strconv.Itoa(cur))
	if etagMatches(inm, tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	cv, err := s.store.GetVersion(ctx, id, cur)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	if dev, err := s.store.GetDevice(ctx, id); err == nil {
		w.Header().Set("X-Device-Name", url.PathEscape(dev.Name))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(cv.Config)
}

// baseVersion reads the version the client based its edit on from If-Match or
// the body's base_version. Without one, a blind write could silently lose
// someone else's change, so it is refused with 428.
func baseVersion(w http.ResponseWriter, r *http.Request, body *int) (int, bool) {
	if hdr := strings.TrimSpace(r.Header.Get("If-Match")); hdr != "" {
		n, err := strconv.Atoi(strings.Trim(strings.TrimPrefix(hdr, "W/"), `"`))
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid_if_match", `If-Match must be the version number, e.g. "7"`, nil)
			return 0, false
		}
		if body != nil && *body != n {
			writeError(w, http.StatusBadRequest, "base_version_mismatch", "If-Match and base_version disagree", nil)
			return 0, false
		}
		return n, true
	}
	if body != nil {
		if *body < 1 {
			writeError(w, http.StatusBadRequest, "invalid_base_version", "base_version must be >= 1", nil)
			return 0, false
		}
		return *body, true
	}
	writeError(w, http.StatusPreconditionRequired, "base_version_required",
		"state the version your change is based on (If-Match header or base_version field)", nil)
	return 0, false
}

func checkMessage(msg string) []validate.FieldError {
	if len(msg) > 500 {
		return []validate.FieldError{fe("message", "must be at most 500 characters")}
	}
	return nil
}

func (s *Server) putConfig(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		BaseVersion *int            `json:"base_version"`
		Config      json.RawMessage `json:"config"`
		Message     string          `json:"message"`
	}
	if !decode(w, r, &in) {
		return
	}
	base, ok := baseVersion(w, r, in.BaseVersion)
	if !ok {
		return
	}
	cfg, errs := validate.Validate(in.Config)
	errs = append(errs, checkMessage(in.Message)...)
	if len(errs) > 0 {
		invalid(w, errs)
		return
	}
	cv, err := s.store.AddVersion(r.Context(), id, base, cfg, author(r), strings.TrimSpace(in.Message), nil)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	s.hub.Notify(id)
	s.log.Info("config updated", "device_id", id, "version", cv.Version, "author", cv.Author)
	w.Header().Set("ETag", etag(cv.Version))
	writeJSON(w, http.StatusOK, cv)
}

func (s *Server) rollback(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		ToVersion   int    `json:"to_version"`
		BaseVersion *int   `json:"base_version"`
		Message     string `json:"message"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.ToVersion < 1 {
		invalid(w, []validate.FieldError{fe("to_version", "must be a version number >= 1")})
		return
	}
	if errs := checkMessage(in.Message); len(errs) > 0 {
		invalid(w, errs)
		return
	}
	base, ok := baseVersion(w, r, in.BaseVersion)
	if !ok {
		return
	}
	target, err := s.store.GetVersion(r.Context(), id, in.ToVersion)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	// Rules may have tightened since that version was written; never re-activate
	// a config that would now be rejected.
	cfg, errs := validate.Validate(target.Config)
	if len(errs) > 0 {
		writeError(w, http.StatusUnprocessableEntity, "rollback_target_invalid",
			fmt.Sprintf("version %d no longer passes validation", in.ToVersion), errs)
		return
	}
	msg := strings.TrimSpace(in.Message)
	if msg == "" {
		msg = fmt.Sprintf("Rollback to version %d", in.ToVersion)
	}
	to := in.ToVersion
	cv, err := s.store.AddVersion(r.Context(), id, base, cfg, author(r), msg, &to)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	s.hub.Notify(id)
	s.log.Info("config rolled back", "device_id", id, "to", to, "version", cv.Version, "author", cv.Author)
	w.Header().Set("ETag", etag(cv.Version))
	writeJSON(w, http.StatusOK, cv)
}

func (s *Server) listVersions(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	limit, before := 20, 0
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			writeError(w, http.StatusBadRequest, "invalid_query", "limit must be between 1 and 100", nil)
			return
		}
		limit = n
	}
	if v := r.URL.Query().Get("before"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid_query", "before must be a positive version number", nil)
			return
		}
		before = n
	}
	items, next, err := s.store.ListVersions(r.Context(), id, limit, before)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	var nextBefore *int
	if next > 0 {
		nextBefore = &next
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_before": nextBefore})
}

func (s *Server) getVersion(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	v, ok := pathInt(w, r, "version")
	if !ok {
		return
	}
	cv, err := s.store.GetVersion(r.Context(), id, int(v))
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, cv)
}
