package planner

import (
	"fmt"
	"slices"
	"strings"

	"pathfinder/internal/gap"
	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
)

const (
	maxStepMinutes = 20
	minStepMinutes = 8
)

// Step represents a single actionable learning unit in a generated Path.
type Step struct {
	ID          string    `json:"id"`
	SkillID     skills.ID `json:"skill_id"`
	Title       string    `json:"title"`
	Minutes     int       `json:"minutes"`
	Requires    []string  `json:"requires,omitempty"`
	Note        string    `json:"note,omitempty"`
	Explanation string    `json:"explanation,omitempty"`
}

// SkippedItem records a lesson omitted from the path because the developer's
// profile already satisfies a skip_if rule.
type SkippedItem struct {
	LessonID string    `json:"lesson_id"`
	SkillID  skills.ID `json:"skill_id"`
	Title    string    `json:"title"`
	Reason   string    `json:"reason"`
}

// Path is the ordered learning plan produced for a profile's skill gaps.
type Path struct {
	Steps   []Step        `json:"steps"`
	Skipped []SkippedItem `json:"skipped"`
}

// Builder constructs learning paths from skill gaps using a skill graph and overlay.
// NewBuilder returns *Builder so callers share a single immutable configuration.
type Builder struct {
	graph   *skills.Graph
	overlay *Overlay
}

// NewBuilder constructs a Builder backed by g and overlay.
func NewBuilder(g *skills.Graph, overlay *Overlay) *Builder {
	return &Builder{
		graph:   g,
		overlay: overlay,
	}
}

// Build turns gaps and a developer profile into an ordered, time-boxed Path.
func (b *Builder) Build(gaps []gap.Gap, p profile.Profile) Path {
	if len(gaps) == 0 || b.graph == nil {
		return Path{Steps: []Step{}, Skipped: []SkippedItem{}}
	}

	levels := effectiveLevels(b.graph, p)
	active, skipped, skippedReqs := b.collectLessons(gaps, levels)
	resolveRequires(active, skippedReqs)
	ordered := topoSort(active)
	split := splitLongSteps(ordered)
	merged := mergeShortSteps(split)

	return Path{
		Steps:   merged,
		Skipped: skipped,
	}
}

type activeStep struct {
	step  Step
	order int
}

func effectiveLevels(g *skills.Graph, p profile.Profile) map[skills.ID]Level {
	levels := make(map[skills.ID]Level, len(p.Skills)*2)
	for _, entry := range p.Skills {
		lvl := Level(entry.Level)
		if lvl.Rank() > levels[entry.SkillID].Rank() {
			levels[entry.SkillID] = lvl
		}
		for _, anc := range g.Ancestors(entry.SkillID) {
			if lvl.Rank() > levels[anc.ID].Rank() {
				levels[anc.ID] = lvl
			}
		}
	}
	return levels
}

func (b *Builder) collectLessons(gaps []gap.Gap, levels map[skills.ID]Level) ([]activeStep, []SkippedItem, map[string][]string) {
	var active []activeStep
	skipped := make([]SkippedItem, 0)
	skippedReqs := make(map[string][]string)
	seen := make(map[string]bool)
	order := 0

	for _, gp := range gaps {
		var lessons []Lesson
		if b.overlay != nil {
			lessons = b.overlay.LessonsFor(gp.SkillID)
		}
		if len(lessons) == 0 {
			id := fmt.Sprintf("skill-%d", gp.SkillID)
			if !seen[id] {
				seen[id] = true
				active = append(active, activeStep{
					step: Step{
						ID:      id,
						SkillID: gp.SkillID,
						Title:   fmt.Sprintf("Learn %s", gp.Name),
						Minutes: maxStepMinutes,
					},
					order: order,
				})
				order++
			}
			continue
		}

		for _, l := range lessons {
			if seen[l.ID] {
				continue
			}
			seen[l.ID] = true

			if rule, ok := bestSkipRule(l.SkipIf, levels); ok {
				reason := formatSkipReason(b.graph, rule.Skill, rule.Reason)
				if rule.ShrinkToMinutes == 0 {
					skipped = append(skipped, SkippedItem{
						LessonID: l.ID,
						SkillID:  gp.SkillID,
						Title:    l.Title,
						Reason:   reason,
					})
					skippedReqs[l.ID] = l.Requires
					continue
				}
				active = append(active, activeStep{
					step: Step{
						ID:       l.ID,
						SkillID:  gp.SkillID,
						Title:    l.Title,
						Minutes:  rule.ShrinkToMinutes,
						Requires: slices.Clone(l.Requires),
						Note:     reason,
					},
					order: order,
				})
				order++
				continue
			}

			active = append(active, activeStep{
				step: Step{
					ID:       l.ID,
					SkillID:  gp.SkillID,
					Title:    l.Title,
					Minutes:  l.Minutes,
					Requires: slices.Clone(l.Requires),
				},
				order: order,
			})
			order++
		}
	}

	return active, skipped, skippedReqs
}

func bestSkipRule(rules []SkipRule, levels map[skills.ID]Level) (SkipRule, bool) {
	var best SkipRule
	found := false
	for _, r := range rules {
		if levels[r.Skill].Rank() < r.MinLevel.Rank() {
			continue
		}
		if !found || r.ShrinkToMinutes < best.ShrinkToMinutes {
			best = r
			found = true
		}
	}
	return best, found
}

func formatSkipReason(g *skills.Graph, skillID skills.ID, detail string) string {
	name := fmt.Sprintf("skill %d", skillID)
	if s, ok := g.Skill(skillID); ok {
		name = s.Name
	}
	if detail == "" {
		return fmt.Sprintf("because you know %s", name)
	}
	return fmt.Sprintf("because you know %s: %s", name, detail)
}

func resolveRequires(active []activeStep, skippedReqs map[string][]string) {
	activeSet := make(map[string]bool, len(active))
	for _, a := range active {
		activeSet[a.step.ID] = true
	}

	for i := range active {
		var expanded []string
		seenReq := make(map[string]bool)
		var visit func(id string)
		visit = func(id string) {
			if seenReq[id] {
				return
			}
			seenReq[id] = true
			if activeSet[id] {
				expanded = append(expanded, id)
				return
			}
			for _, parentReq := range skippedReqs[id] {
				visit(parentReq)
			}
		}
		for _, req := range active[i].step.Requires {
			visit(req)
		}
		active[i].step.Requires = expanded
	}
}

// topoSort orders steps by Requires using Kahn's algorithm.
// Ties among ready steps (inDegree == 0) are broken deterministically by the
// original (gap, lesson) index so unrelated steps keep their input order.
func topoSort(active []activeStep) []Step {
	if len(active) == 0 {
		return []Step{}
	}

	byID := make(map[string]activeStep, len(active))
	inDegree := make(map[string]int, len(active))
	dependents := make(map[string][]string, len(active))

	for _, a := range active {
		byID[a.step.ID] = a
		inDegree[a.step.ID] = len(a.step.Requires)
		for _, req := range a.step.Requires {
			dependents[req] = append(dependents[req], a.step.ID)
		}
	}

	var ready []activeStep
	for _, a := range active {
		if inDegree[a.step.ID] == 0 {
			ready = append(ready, a)
		}
	}

	sortReady := func() {
		slices.SortFunc(ready, func(a, b activeStep) int {
			if a.order != b.order {
				return a.order - b.order
			}
			return strings.Compare(a.step.ID, b.step.ID)
		})
	}

	out := make([]Step, 0, len(active))
	for len(ready) > 0 {
		sortReady()
		cur := ready[0]
		ready = ready[1:]
		out = append(out, cur.step)

		for _, depID := range dependents[cur.step.ID] {
			inDegree[depID]--
			if inDegree[depID] == 0 {
				ready = append(ready, byID[depID])
			}
		}
	}
	return out
}

func splitLongSteps(steps []Step) []Step {
	out := make([]Step, 0, len(steps))
	for _, s := range steps {
		if s.Minutes <= maxStepMinutes {
			out = append(out, s)
			continue
		}
		parts := (s.Minutes + maxStepMinutes - 1) / maxStepMinutes
		remaining := s.Minutes
		var prevID string
		for p := 1; p <= parts; p++ {
			mins := min(maxStepMinutes, remaining)
			remaining -= mins
			partID := fmt.Sprintf("%s-part-%d", s.ID, p)
			reqs := s.Requires
			if p > 1 {
				reqs = []string{prevID}
			}
			out = append(out, Step{
				ID:       partID,
				SkillID:  s.SkillID,
				Title:    fmt.Sprintf("%s (part %d/%d)", s.Title, p, parts),
				Minutes:  mins,
				Requires: slices.Clone(reqs),
				Note:     s.Note,
			})
			prevID = partID
		}
	}
	return out
}

func mergeShortSteps(steps []Step) []Step {
	if len(steps) <= 1 {
		return steps
	}

	out := make([]Step, 0, len(steps))
	i := 0
	for i < len(steps) {
		cur := steps[i]
		for cur.Minutes < minStepMinutes && i+1 < len(steps) && cur.Minutes+steps[i+1].Minutes <= maxStepMinutes {
			i++
			cur = combineSteps(cur, steps[i])
		}
		if cur.Minutes < minStepMinutes && len(out) > 0 && out[len(out)-1].Minutes+cur.Minutes <= maxStepMinutes {
			out[len(out)-1] = combineSteps(out[len(out)-1], cur)
		} else {
			out = append(out, cur)
		}
		i++
	}
	return out
}

func combineSteps(a, b Step) Step {
	reqs := slices.Clone(a.Requires)
	for _, r := range b.Requires {
		if r == a.ID || slices.Contains(reqs, r) {
			continue
		}
		reqs = append(reqs, r)
	}
	note := a.Note
	if b.Note != "" {
		if note != "" {
			note += "; " + b.Note
		} else {
			note = b.Note
		}
	}
	return Step{
		ID:       a.ID + "+" + b.ID,
		SkillID:  a.SkillID,
		Title:    a.Title + " + " + b.Title,
		Minutes:  a.Minutes + b.Minutes,
		Requires: reqs,
		Note:     note,
	}
}
