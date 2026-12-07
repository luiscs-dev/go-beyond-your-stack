package planner

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"pathfinder/internal/skills"
)

//go:embed equivalents.json
var equivalentsJSON []byte

// Level represents a proficiency threshold in overlay skip rules.
// Ordering is: "used" < "comfortable" < "expert".
type Level string

const (
	// LevelUsed indicates practical familiarity with a skill.
	LevelUsed Level = "used"
	// LevelComfortable indicates independent working proficiency.
	LevelComfortable Level = "comfortable"
	// LevelExpert indicates deep expertise in a skill.
	LevelExpert Level = "expert"
)

// Rank returns the ordinal strength of l (1 for used, 2 for comfortable,
// 3 for expert, and 0 for an unrecognized level).
func (l Level) Rank() int {
	switch l {
	case LevelUsed:
		return 1
	case LevelComfortable:
		return 2
	case LevelExpert:
		return 3
	default:
		return 0
	}
}

// SkipRule describes when a lesson can be shortened or skipped based on an
// existing skill. ShrinkToMinutes == 0 means skip the lesson fully.
type SkipRule struct {
	Skill           skills.ID `json:"skill"`
	MinLevel        Level     `json:"min_level"`
	Reason          string    `json:"reason"`
	ShrinkToMinutes int       `json:"shrink_to_minutes"`
}

// Lesson defines a single learning unit in the planner overlay.
type Lesson struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Minutes  int        `json:"minutes"`
	Requires []string   `json:"requires"`
	SkipIf   []SkipRule `json:"skip_if"`
}

// Goal defines a named learning goal and its target skill IDs.
type Goal struct {
	Name    string      `json:"name"`
	Targets []skills.ID `json:"targets"`
}

// Overlay holds the validated planner overlay data indexed from equivalents.json.
// Fields are unexported so callers cannot mutate the parsed index and so
// Overlay can expose the Aliases() accessor without a field/method name clash.
type Overlay struct {
	aliases    map[skills.ID][]string
	aliasIndex map[string]skills.ID
	goals      map[string]Goal
	lessons    map[skills.ID][]Lesson
}

type rawOverlay struct {
	Aliases map[string][]string `json:"aliases"`
	Goals   map[string]Goal     `json:"goals"`
	Lessons map[string][]Lesson `json:"lessons"`
}

// LoadOverlay parses the embedded equivalents.json against g.
func LoadOverlay(g *skills.Graph) (*Overlay, error) {
	o, err := ParseOverlay(g, equivalentsJSON)
	if err != nil {
		return nil, fmt.Errorf("load embedded overlay: %w", err)
	}
	return o, nil
}

// ParseOverlay decodes and validates overlay JSON against the skill graph g.
// Returns *Overlay so callers share a single immutable index without copying maps.
func ParseOverlay(g *skills.Graph, data []byte) (*Overlay, error) {
	if g == nil {
		return nil, errors.New("parse overlay: skill graph is nil")
	}

	var raw rawOverlay
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse overlay json: %w", err)
	}

	aliases, aliasIndex, err := parseAliases(g, raw.Aliases)
	if err != nil {
		return nil, err
	}

	goals, err := parseGoals(g, raw.Goals)
	if err != nil {
		return nil, err
	}

	lessons, err := parseLessons(g, raw.Lessons)
	if err != nil {
		return nil, err
	}

	return &Overlay{
		aliases:    aliases,
		aliasIndex: aliasIndex,
		goals:      goals,
		lessons:    lessons,
	}, nil
}

func parseSkillKey(g *skills.Graph, section, key string) (skills.ID, error) {
	n, err := strconv.Atoi(key)
	if err != nil {
		return 0, fmt.Errorf("%s key %q is not a valid skill id: %w", section, key, err)
	}
	id := skills.ID(n)
	if _, ok := g.Skill(id); !ok {
		return 0, fmt.Errorf("%s references unknown skill id %d", section, id)
	}
	return id, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func parseAliases(g *skills.Graph, raw map[string][]string) (map[skills.ID][]string, map[string]skills.ID, error) {
	aliases := make(map[skills.ID][]string, len(raw))
	aliasIndex := make(map[string]skills.ID)

	// Sort keys for deterministic error reporting.
	for _, k := range sortedKeys(raw) {
		id, err := parseSkillKey(g, "aliases", k)
		if err != nil {
			return nil, nil, err
		}
		list := raw[k]
		aliases[id] = slices.Clone(list)
		for _, text := range list {
			norm := strings.ToLower(strings.TrimSpace(text))
			if norm == "" {
				return nil, nil, fmt.Errorf("aliases for skill %d contain empty alias", id)
			}
			if prev, exists := aliasIndex[norm]; exists && prev != id {
				return nil, nil, fmt.Errorf("alias %q maps to multiple skills (%d and %d)", text, prev, id)
			}
			aliasIndex[norm] = id
		}
	}
	return aliases, aliasIndex, nil
}

func parseGoals(g *skills.Graph, raw map[string]Goal) (map[string]Goal, error) {
	goals := make(map[string]Goal, len(raw))
	for _, k := range sortedKeys(raw) {
		goal := raw[k]
		if len(goal.Targets) == 0 {
			return nil, fmt.Errorf("goal %q has no targets", k)
		}
		for _, target := range goal.Targets {
			if _, ok := g.Skill(target); !ok {
				return nil, fmt.Errorf("goal %q references unknown target skill id %d", k, target)
			}
		}
		goals[k] = Goal{
			Name:    goal.Name,
			Targets: slices.Clone(goal.Targets),
		}
	}
	return goals, nil
}

func parseLessons(g *skills.Graph, raw map[string][]Lesson) (map[skills.ID][]Lesson, error) {
	lessons := make(map[skills.ID][]Lesson, len(raw))
	byLessonID := make(map[string]Lesson)

	for _, k := range sortedKeys(raw) {
		skillID, err := parseSkillKey(g, "lessons", k)
		if err != nil {
			return nil, err
		}
		list := raw[k]
		cloned := make([]Lesson, 0, len(list))
		for _, l := range list {
			if strings.TrimSpace(l.ID) == "" {
				return nil, fmt.Errorf("lesson under skill %d has empty id", skillID)
			}
			if _, dup := byLessonID[l.ID]; dup {
				return nil, fmt.Errorf("duplicate lesson id %q", l.ID)
			}
			if l.Minutes <= 0 {
				return nil, fmt.Errorf("lesson %q has invalid minutes %d: must be > 0", l.ID, l.Minutes)
			}
			for _, rule := range l.SkipIf {
				if _, ok := g.Skill(rule.Skill); !ok {
					return nil, fmt.Errorf("lesson %q skip_if references unknown skill id %d", l.ID, rule.Skill)
				}
				if rule.MinLevel.Rank() == 0 {
					return nil, fmt.Errorf("lesson %q skip_if has invalid min_level %q", l.ID, rule.MinLevel)
				}
				if rule.ShrinkToMinutes < 0 || rule.ShrinkToMinutes >= l.Minutes {
					return nil, fmt.Errorf("lesson %q skip_if has invalid shrink_to_minutes %d (lesson minutes=%d)", l.ID, rule.ShrinkToMinutes, l.Minutes)
				}
				if strings.TrimSpace(rule.Reason) == "" {
					return nil, fmt.Errorf("lesson %q skip_if for skill %d has empty reason", l.ID, rule.Skill)
				}
			}

			lCopy := Lesson{
				ID:       l.ID,
				Title:    l.Title,
				Minutes:  l.Minutes,
				Requires: slices.Clone(l.Requires),
				SkipIf:   slices.Clone(l.SkipIf),
			}
			byLessonID[l.ID] = lCopy
			cloned = append(cloned, lCopy)
		}
		lessons[skillID] = cloned
	}

	// Validate all requires references exist before checking cycles.
	lessonIDs := sortedKeys(byLessonID)
	for _, id := range lessonIDs {
		l := byLessonID[id]
		for _, req := range l.Requires {
			if _, ok := byLessonID[req]; !ok {
				return nil, fmt.Errorf("lesson %q requires unknown lesson %q", l.ID, req)
			}
		}
	}

	if err := detectLessonCycles(lessonIDs, byLessonID); err != nil {
		return nil, err
	}

	return lessons, nil
}

func detectLessonCycles(lessonIDs []string, byID map[string]Lesson) error {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(byID))
	var stack []string

	var dfs func(id string) error
	dfs = func(id string) error {
		state[id] = visiting
		stack = append(stack, id)

		for _, req := range byID[id].Requires {
			switch state[req] {
			case visiting:
				idx := slices.Index(stack, req)
				cycle := append(slices.Clone(stack[idx:]), req)
				return fmt.Errorf("requires cycle detected: %s", strings.Join(cycle, " -> "))
			case unvisited:
				if err := dfs(req); err != nil {
					return err
				}
			}
		}

		stack = stack[:len(stack)-1]
		state[id] = visited
		return nil
	}

	for _, id := range lessonIDs {
		if state[id] == unvisited {
			if err := dfs(id); err != nil {
				return err
			}
		}
	}
	return nil
}

// LessonsFor returns a copy of the lessons defined for skill id.
func (o *Overlay) LessonsFor(id skills.ID) []Lesson {
	list := o.lessons[id]
	if len(list) == 0 {
		return nil
	}
	out := make([]Lesson, len(list))
	for i, l := range list {
		out[i] = Lesson{
			ID:       l.ID,
			Title:    l.Title,
			Minutes:  l.Minutes,
			Requires: slices.Clone(l.Requires),
			SkipIf:   slices.Clone(l.SkipIf),
		}
	}
	return out
}

// Goal returns the named goal for key and whether it exists.
func (o *Overlay) Goal(key string) (Goal, bool) {
	g, ok := o.goals[key]
	if !ok {
		return Goal{}, false
	}
	g.Targets = slices.Clone(g.Targets)
	return g, true
}

// Aliases returns a copy of the lowercased alias-to-skill-ID map.
func (o *Overlay) Aliases() map[string]skills.ID {
	return maps.Clone(o.aliasIndex)
}
