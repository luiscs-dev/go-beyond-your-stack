package httpapi

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pathfinder/internal/advisor"
	"pathfinder/internal/gap"
	"pathfinder/internal/planner"
	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
)

const defaultMaxBodyBytes = 1 << 20 // 1 MiB

//go:embed index.html
var indexHTML []byte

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
	Replan(gaps []gap.Gap, p profile.Profile, now time.Time) planner.ReplanResult
}

// Clock provides the current time for progress timestamps and replanning.
type Clock interface {
	Now() time.Time
}

// Advisor interprets goals and optionally provides step explanations.
// Defined in httpapi where it is consumed.
type Advisor interface {
	InterpretGoal(ctx context.Context, text string) (advisor.Result, error)
	ExplainSteps(ctx context.Context, steps []planner.Step, p profile.Profile) map[string]string
}

// handler holds dependencies for the HTTP API routes.
// Methods take *handler as a pointer receiver so the struct is not copied per request.
type handler struct {
	profiles ProfileService
	gaps     GapAnalyzer
	planner  PathBuilder
	clock    Clock
	advisor  Advisor
}

// NewHandler builds an http.Handler with Go 1.22 method-based routing.
func NewHandler(profiles ProfileService, gaps GapAnalyzer, pb PathBuilder, clock Clock, adv ...Advisor) http.Handler {
	if clock == nil {
		clock = planner.RealClock{}
	}
	var goalAdvisor Advisor
	if len(adv) > 0 {
		goalAdvisor = adv[0]
	}
	h := &handler{
		profiles: profiles,
		gaps:     gaps,
		planner:  pb,
		clock:    clock,
		advisor:  goalAdvisor,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.serveUI)
	mux.HandleFunc("POST /profiles", h.createProfile)
	mux.HandleFunc("GET /profiles/{id}", h.getProfile)
	mux.HandleFunc("PUT /profiles/{id}/skills", h.updateProfileSkills)
	mux.HandleFunc("GET /profiles/{id}/gaps", h.getProfileGaps)
	mux.HandleFunc("POST /profiles/{id}/targets/{skillID}", h.addProfileTarget)
	mux.HandleFunc("DELETE /profiles/{id}/targets/{skillID}", h.removeProfileTarget)
	mux.HandleFunc("POST /profiles/{id}/path", h.buildProfilePath)
	mux.HandleFunc("POST /steps/{id}/done", h.markStepDone)
	mux.HandleFunc("GET /profiles/{id}/next", h.getNextStep)
	mux.HandleFunc("POST /profiles/{id}/replan", h.replanProfile)
	mux.HandleFunc("POST /goals/interpret", h.interpretGoal)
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
	if h.advisor != nil {
		if explanations := h.advisor.ExplainSteps(r.Context(), path.Steps, p); len(explanations) > 0 {
			for i := range path.Steps {
				if exp, ok := explanations[path.Steps[i].ID]; ok && strings.TrimSpace(exp) != "" {
					path.Steps[i].Explanation = exp
				}
			}
		}
	}
	state := planner.ToPlanState(p, path, h.clock.Now())
	p.Plan = &state
	if err := h.profiles.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save learning path")
		return
	}

	writeJSON(w, http.StatusOK, pathResponse{
		ProfileID: p.ID,
		Path:      path,
	})
}

type stepDoneRequest struct {
	ProfileID string `json:"profile_id"`
}

type stepDoneResponse struct {
	ProfileID string            `json:"profile_id"`
	StepID    string            `json:"step_id"`
	Plan      profile.PlanState `json:"plan"`
}

func (h *handler) markStepDone(w http.ResponseWriter, r *http.Request) {
	stepID := strings.TrimSpace(r.PathValue("id"))
	if stepID == "" {
		writeError(w, http.StatusBadRequest, "step id is required")
		return
	}

	profileID := strings.TrimSpace(r.URL.Query().Get("profile_id"))
	if profileID == "" && r.Body != nil {
		var req stepDoneRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		profileID = strings.TrimSpace(req.ProfileID)
	}
	if profileID == "" {
		writeError(w, http.StatusBadRequest, "profile_id is required")
		return
	}

	p, err := h.profiles.Get(r.Context(), profileID)
	if err != nil {
		if errors.Is(err, profile.ErrNotFound) {
			writeError(w, http.StatusNotFound, "profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load profile")
		return
	}
	if p.Plan == nil {
		writeError(w, http.StatusNotFound, "profile has no active plan")
		return
	}

	now := h.clock.Now().UTC()
	found := false
	for i := range p.Plan.Steps {
		if p.Plan.Steps[i].ID == stepID {
			p.Plan.Steps[i].Done = true
			p.Plan.Steps[i].DoneAt = &now
			found = true
			break
		}
	}
	if !found {
		writeError(w, http.StatusNotFound, "step not found in plan")
		return
	}
	p.Plan.LastActivityAt = &now

	if err := h.profiles.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save progress")
		return
	}

	writeJSON(w, http.StatusOK, stepDoneResponse{
		ProfileID: p.ID,
		StepID:    stepID,
		Plan:      *p.Plan,
	})
}

type nextStepResponse struct {
	ProfileID string               `json:"profile_id"`
	Done      bool                 `json:"done"`
	Next      *profile.PlannedStep `json:"next,omitempty"`
	Remaining int                  `json:"remaining"`
}

func (h *handler) getNextStep(w http.ResponseWriter, r *http.Request) {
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

	next, remaining, ok := planner.NextStep(p.Plan)
	if !ok {
		writeJSON(w, http.StatusOK, nextStepResponse{
			ProfileID: p.ID,
			Done:      true,
			Remaining: 0,
		})
		return
	}
	writeJSON(w, http.StatusOK, nextStepResponse{
		ProfileID: p.ID,
		Done:      false,
		Next:      &next,
		Remaining: remaining,
	})
}

type replanResponse struct {
	ProfileID string               `json:"profile_id"`
	Result    planner.ReplanResult `json:"result"`
}

func (h *handler) replanProfile(w http.ResponseWriter, r *http.Request) {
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
	res := h.planner.Replan(gaps, p, h.clock.Now())
	planCopy := res.Plan
	p.Plan = &planCopy

	if err := h.profiles.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save replanned path")
		return
	}

	writeJSON(w, http.StatusOK, replanResponse{
		ProfileID: p.ID,
		Result:    res,
	})
}

func (h *handler) serveUI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(indexHTML)
}

type interpretGoalRequest struct {
	Goal string `json:"goal"`
}

func (h *handler) interpretGoal(w http.ResponseWriter, r *http.Request) {
	if h.advisor == nil {
		writeError(w, http.StatusInternalServerError, "advisor is not configured")
		return
	}
	var req interpretGoalRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	res, err := h.advisor.InterpretGoal(r.Context(), req.Goal)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to interpret goal")
		return
	}
	writeJSON(w, http.StatusOK, res)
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
