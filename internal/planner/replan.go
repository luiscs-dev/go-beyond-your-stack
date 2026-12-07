package planner

import (
	"fmt"
	"slices"
	"time"

	"pathfinder/internal/gap"
	"pathfinder/internal/profile"
)

const reviewStepMinutes = 8

// Clock provides the current time so progress tracking and replanning can be
// tested deterministically without calling time.Now directly.
type Clock interface {
	Now() time.Time
}

// RealClock implements Clock using the system clock.
type RealClock struct{}

// Now returns the current local time.
func (RealClock) Now() time.Time {
	return time.Now()
}

// ReplanResult describes the updated plan state and what adjustment occurred.
type ReplanResult struct {
	Plan           profile.PlanState `json:"plan"`
	Rebuilt        bool              `json:"rebuilt"`
	ReviewInserted bool              `json:"review_inserted"`
	Skipped        []SkippedItem     `json:"skipped,omitempty"`
}

// ToPlanState converts a built Path into a persistent profile.PlanState.
func ToPlanState(p profile.Profile, path Path, now time.Time) profile.PlanState {
	steps := make([]profile.PlannedStep, 0, len(path.Steps))
	for _, s := range path.Steps {
		steps = append(steps, profile.PlannedStep{
			ID:          s.ID,
			SkillID:     s.SkillID,
			Title:       s.Title,
			Minutes:     s.Minutes,
			Requires:    slices.Clone(s.Requires),
			Note:        s.Note,
			Explanation: s.Explanation,
		})
	}
	t := now.UTC()
	return profile.PlanState{
		Goal:           p.Goal,
		Added:          slices.Clone(p.Added),
		Removed:        slices.Clone(p.Removed),
		Steps:          steps,
		LastActivityAt: &t,
	}
}

// NextStep returns the next incomplete step whose prerequisites are satisfied,
// the total number of remaining incomplete steps, and whether a next step exists.
func NextStep(plan *profile.PlanState) (profile.PlannedStep, int, bool) {
	if plan == nil || len(plan.Steps) == 0 {
		return profile.PlannedStep{}, 0, false
	}

	doneSet := make(map[string]bool, len(plan.Steps))
	remaining := 0
	for _, s := range plan.Steps {
		if s.Done {
			doneSet[s.ID] = true
		} else {
			remaining++
		}
	}
	if remaining == 0 {
		return profile.PlannedStep{}, 0, false
	}

	for _, s := range plan.Steps {
		if s.Done {
			continue
		}
		ready := true
		for _, req := range s.Requires {
			if !doneSet[req] {
				ready = false
				break
			}
		}
		if ready {
			return s, remaining, true
		}
	}

	// Fallback to the first incomplete step if dependencies are external.
	for _, s := range plan.Steps {
		if !s.Done {
			return s, remaining, true
		}
	}
	return profile.PlannedStep{}, 0, false
}

// Replan updates p's active plan according to two rules:
//  1. If the goal or target overrides changed (or no plan exists), rebuild the path
//     while keeping previously completed steps marked done.
//  2. If a calendar day was missed since the last activity, insert one short
//     review step for the last completed lesson and push remaining steps back
//     without reporting a backlog.
func (b *Builder) Replan(gaps []gap.Gap, p profile.Profile, now time.Time) ReplanResult {
	var res ReplanResult
	nowUTC := now.UTC()

	if goalOrTargetsChanged(p) {
		path := b.Build(gaps, p)
		state := ToPlanState(p, path, nowUTC)
		preserveDone(&state, p.Plan)
		res.Plan = state
		res.Rebuilt = true
		res.Skipped = path.Skipped
		return res
	}

	// Clone existing plan state before mutating.
	state := clonePlanState(*p.Plan)
	if missedDay(state.LastActivityAt, nowUTC) {
		if insertReviewStep(&state) {
			res.ReviewInserted = true
		}
	}
	state.LastActivityAt = &nowUTC
	res.Plan = state
	return res
}

func goalOrTargetsChanged(p profile.Profile) bool {
	if p.Plan == nil {
		return true
	}
	if p.Goal != p.Plan.Goal {
		return true
	}
	if !slices.Equal(p.Added, p.Plan.Added) {
		return true
	}
	if !slices.Equal(p.Removed, p.Plan.Removed) {
		return true
	}
	return false
}

func preserveDone(dst *profile.PlanState, prev *profile.PlanState) {
	if prev == nil {
		return
	}
	doneByID := make(map[string]profile.PlannedStep, len(prev.Steps))
	for _, s := range prev.Steps {
		if s.Done {
			doneByID[s.ID] = s
		}
	}
	for i := range dst.Steps {
		if old, ok := doneByID[dst.Steps[i].ID]; ok {
			dst.Steps[i].Done = true
			dst.Steps[i].DoneAt = old.DoneAt
		}
	}
}

func clonePlanState(src profile.PlanState) profile.PlanState {
	out := profile.PlanState{
		Goal:    src.Goal,
		Added:   slices.Clone(src.Added),
		Removed: slices.Clone(src.Removed),
		Steps:   make([]profile.PlannedStep, len(src.Steps)),
	}
	if src.LastActivityAt != nil {
		t := *src.LastActivityAt
		out.LastActivityAt = &t
	}
	for i, s := range src.Steps {
		out.Steps[i] = s
		out.Steps[i].Requires = slices.Clone(s.Requires)
	}
	return out
}

func missedDay(last *time.Time, now time.Time) bool {
	if last == nil {
		return false
	}
	lastDate := time.Date(last.UTC().Year(), last.UTC().Month(), last.UTC().Day(), 0, 0, 0, 0, time.UTC)
	nowDate := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	return nowDate.Sub(lastDate) >= 48*time.Hour
}

func insertReviewStep(state *profile.PlanState) bool {
	var lastDone *profile.PlannedStep
	firstPendingIdx := -1

	for i := range state.Steps {
		s := &state.Steps[i]
		if s.Done {
			if lastDone == nil {
				lastDone = s
			} else if s.DoneAt != nil && (lastDone.DoneAt == nil || s.DoneAt.After(*lastDone.DoneAt)) {
				lastDone = s
			} else if s.DoneAt == nil && lastDone.DoneAt == nil {
				lastDone = s
			}
		} else if firstPendingIdx == -1 {
			firstPendingIdx = i
		}
	}

	// Only insert a review if there was a completed lesson and there are remaining steps.
	if lastDone == nil || firstPendingIdx == -1 {
		return false
	}

	reviewID := fmt.Sprintf("review-%s", lastDone.ID)
	if state.Steps[firstPendingIdx].ID == reviewID {
		return false
	}

	review := profile.PlannedStep{
		ID:      reviewID,
		SkillID: lastDone.SkillID,
		Title:   fmt.Sprintf("Review: %s", lastDone.Title),
		Minutes: min(reviewStepMinutes, lastDone.Minutes),
		Note:    "short review after missed day",
	}

	updated := make([]profile.PlannedStep, 0, len(state.Steps)+1)
	updated = append(updated, state.Steps[:firstPendingIdx]...)
	updated = append(updated, review)
	updated = append(updated, state.Steps[firstPendingIdx:]...)
	state.Steps = updated
	return true
}
