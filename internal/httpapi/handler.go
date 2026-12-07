package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"pathfinder/internal/gap"
	"pathfinder/internal/planner"
	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
)

const defaultMaxBodyBytes = 1 << 20 // 1 MiB

// ProfileService defines the profile operations required by the HTTP handlers.
// Defined in httpapi (where it is used) so handlers depend on a small interface
// rather than a concrete service implementation.
type ProfileService interface {
	Get(ctx context.Context, id string) (profile.Profile, error)
	Save(ctx context.Context, p profile.Profile) error
}

// GapAnalyzer computes missing target skills for a profile.
type GapAnalyzer interface {
	AnalyzeProfile(p profile.Profile) []gap.Gap
}

// PathBuilder turns skill gaps and a profile into a learning path.
type PathBuilder interface {
	Build(gaps []gap.Gap, p profile.Profile) planner.Path
}

// handler holds dependencies for the HTTP API routes.
// Methods take *handler as a pointer receiver so the struct is not copied per request.
type handler struct {
	profiles ProfileService
	gaps     GapAnalyzer
	planner  PathBuilder
}

// NewHandler builds an http.Handler with Go 1.22 method-based routing.
func NewHandler(profiles ProfileService, gaps GapAnalyzer, pb PathBuilder) http.Handler {
	h := &handler{
		profiles: profiles,
		gaps:     gaps,
		planner:  pb,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /profiles", h.createProfile)
	mux.HandleFunc("GET /profiles/{id}", h.getProfile)
	mux.HandleFunc("PUT /profiles/{id}/skills", h.updateProfileSkills)
	mux.HandleFunc("GET /profiles/{id}/gaps", h.getProfileGaps)
	mux.HandleFunc("POST /profiles/{id}/targets/{skillID}", h.addProfileTarget)
	mux.HandleFunc("DELETE /profiles/{id}/targets/{skillID}", h.removeProfileTarget)
	mux.HandleFunc("POST /profiles/{id}/path", h.buildProfilePath)
	return LimitRequestBody(defaultMaxBodyBytes, mux)
}

// LimitRequestBody wraps next to cap incoming request bodies at maxBytes.
func LimitRequestBody(maxBytes int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if maxBytes > 0 && r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
		}
		next.ServeHTTP(w, r)
	})
}

type errorResponse struct {
	Error string `json:"error"`
}

type updateSkillsRequest struct {
	Skills []profile.SkillEntry `json:"skills"`
}

func (h *handler) createProfile(w http.ResponseWriter, r *http.Request) {
	var p profile.Profile
	if !decodeJSON(w, r, &p) {
		return
	}

	if err := h.profiles.Save(r.Context(), p); err != nil {
		if errors.Is(err, profile.ErrValidation) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to save profile")
		return
	}

	writeJSON(w, http.StatusCreated, p)
}

func (h *handler) getProfile(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "profile id is required")
		return
	}

	p, err := h.profiles.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, profile.ErrNotFound) {
			writeError(w, http.StatusNotFound, "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load profile")
		return
	}

	writeJSON(w, http.StatusOK, p)
}

func (h *handler) updateProfileSkills(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "profile id is required")
		return
	}

	var req updateSkillsRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	p, err := h.profiles.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, profile.ErrNotFound) {
			writeError(w, http.StatusNotFound, "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load profile")
		return
	}

	p.Skills = req.Skills
	if err := h.profiles.Save(r.Context(), p); err != nil {
		if errors.Is(err, profile.ErrValidation) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to save profile")
		return
	}

	writeJSON(w, http.StatusOK, p)
}

type gapsResponse struct {
	ProfileID string    `json:"profile_id"`
	Gaps      []gap.Gap `json:"gaps"`
}

func (h *handler) getProfileGaps(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "profile id is required")
		return
	}
	if h.gaps == nil {
		writeError(w, http.StatusInternalServerError, "gap analyzer is not configured")
		return
	}

	p, err := h.profiles.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, profile.ErrNotFound) {
			writeError(w, http.StatusNotFound, "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load profile")
		return
	}

	gaps := h.gaps.AnalyzeProfile(p)
	if gaps == nil {
		gaps = []gap.Gap{}
	}
	writeJSON(w, http.StatusOK, gapsResponse{
		ProfileID: p.ID,
		Gaps:      gaps,
	})
}

func (h *handler) addProfileTarget(w http.ResponseWriter, r *http.Request) {
	h.updateProfileTarget(w, r, true)
}

func (h *handler) removeProfileTarget(w http.ResponseWriter, r *http.Request) {
	h.updateProfileTarget(w, r, false)
}

func (h *handler) updateProfileTarget(w http.ResponseWriter, r *http.Request, add bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "profile id is required")
		return
	}

	rawSkillID := strings.TrimSpace(r.PathValue("skillID"))
	parsed, err := strconv.Atoi(rawSkillID)
	if err != nil || parsed <= 0 {
		writeError(w, http.StatusBadRequest, "invalid skill id")
		return
	}
	skillID := skills.ID(parsed)

	p, err := h.profiles.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, profile.ErrNotFound) {
			writeError(w, http.StatusNotFound, "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load profile")
		return
	}

	if add {
		p.Removed = removeSkillID(p.Removed, skillID)
		p.Added = appendUniqueSkillID(p.Added, skillID)
	} else {
		p.Added = removeSkillID(p.Added, skillID)
		p.Removed = appendUniqueSkillID(p.Removed, skillID)
	}

	if err := h.profiles.Save(r.Context(), p); err != nil {
		if errors.Is(err, profile.ErrValidation) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to save profile")
		return
	}

	writeJSON(w, http.StatusOK, p)
}

type pathResponse struct {
	ProfileID string       `json:"profile_id"`
	Path      planner.Path `json:"path"`
}

func (h *handler) buildProfilePath(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "profile id is required")
		return
	}
	if h.gaps == nil || h.planner == nil {
		writeError(w, http.StatusInternalServerError, "path builder is not configured")
		return
	}

	p, err := h.profiles.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, profile.ErrNotFound) {
			writeError(w, http.StatusNotFound, "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load profile")
		return
	}

	gaps := h.gaps.AnalyzeProfile(p)
	path := h.planner.Build(gaps, p)
	writeJSON(w, http.StatusOK, pathResponse{
		ProfileID: p.ID,
		Path:      path,
	})
}

func appendUniqueSkillID(ids []skills.ID, target skills.ID) []skills.ID {
	for _, id := range ids {
		if id == target {
			return ids
		}
	}
	return append(ids, target)
}

func removeSkillID(ids []skills.ID, target skills.ID) []skills.ID {
	out := make([]skills.ID, 0, len(ids))
	for _, id := range ids {
		if id != target {
			out = append(out, id)
		}
	}
	return out
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorResponse{Error: msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
