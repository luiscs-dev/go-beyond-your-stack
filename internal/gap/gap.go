package gap

import (
	"fmt"
	"strings"

	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
)

// Gap represents a target skill missing from a developer's profile.
type Gap struct {
	SkillID skills.ID `json:"skill_id"`
	Name    string    `json:"name"`
	Reason  string    `json:"reason"`
}

// Analyzer adapts a *skills.Graph for computing gaps from a profile's goal.
// Returned as *Analyzer so callers share a single immutable graph reference.
type Analyzer struct {
	graph *skills.Graph
}

// NewAnalyzer constructs an Analyzer backed by g.
func NewAnalyzer(g *skills.Graph) *Analyzer {
	return &Analyzer{graph: g}
}

// AnalyzeProfile extracts target skills from p.Goal and computes the resulting gaps.
func (a *Analyzer) AnalyzeProfile(p profile.Profile) []Gap {
	targets := GoalTargets(a.graph, p.Goal)
	return Analyze(a.graph, p, targets)
}

// GoalTargets resolves skill names or aliases mentioned in a free-text goal.
func GoalTargets(g *skills.Graph, goal string) []skills.ID {
	if g == nil {
		return nil
	}
	trimmed := strings.TrimSpace(goal)
	if trimmed == "" {
		return nil
	}
	if id, ok := g.Resolve(trimmed); ok {
		return []skills.ID{id}
	}

	var out []skills.ID
	seen := make(map[skills.ID]struct{})
	for _, field := range strings.Fields(trimmed) {
		token := strings.Trim(field, ",;:!?()[]{}\"'")
		if token == "" {
			continue
		}
		if id, ok := g.Resolve(token); ok {
			if _, exists := seen[id]; !exists {
				seen[id] = struct{}{}
				out = append(out, id)
			}
		}
	}
	return out
}

// Analyze computes the missing target skills for p against g.
// A skill is considered known if p lists it directly or lists any of its
// descendants (for example, knowing Pandas implies knowing Python).
// It applies p.Added and p.Removed target adjustments and returns Gaps by value.
func Analyze(g *skills.Graph, p profile.Profile, targets []skills.ID) []Gap {
	if g == nil {
		return []Gap{}
	}

	known := make(map[skills.ID]bool, len(p.Skills)*2)
	for _, entry := range p.Skills {
		known[entry.SkillID] = true
		for _, anc := range g.Ancestors(entry.SkillID) {
			known[anc.ID] = true
		}
	}

	removed := make(map[skills.ID]struct{}, len(p.Removed))
	for _, id := range p.Removed {
		removed[id] = struct{}{}
	}

	type targetSource struct {
		id     skills.ID
		reason string
	}

	var combined []targetSource
	seen := make(map[skills.ID]struct{}, len(targets)+len(p.Added))

	for _, id := range targets {
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		combined = append(combined, targetSource{
			id:     id,
			reason: "required for target goal",
		})
	}
	for _, id := range p.Added {
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		combined = append(combined, targetSource{
			id:     id,
			reason: "added target missing from profile",
		})
	}

	gaps := make([]Gap, 0)
	for _, t := range combined {
		if _, isRemoved := removed[t.id]; isRemoved {
			continue
		}
		if known[t.id] {
			continue
		}
		s, ok := g.Skill(t.id)
		if !ok {
			continue
		}
		gaps = append(gaps, Gap{
			SkillID: t.id,
			Name:    s.Name,
			Reason:  fmt.Sprintf("%s: %s", s.Name, t.reason),
		})
	}

	return gaps
}
