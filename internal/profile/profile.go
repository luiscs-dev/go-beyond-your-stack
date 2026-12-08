package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"pathfinder/internal/skills"
)

// ErrNotFound is returned when a requested profile does not exist in the store.
var ErrNotFound = errors.New("profile not found")

// ErrValidation is returned when a profile fails domain validation.
var ErrValidation = errors.New("invalid profile")

// Level represents a developer's proficiency in a skill.
type Level string

const (
	// LevelUsed indicates practical familiarity with a skill.
	LevelUsed Level = "used"
	// LevelComfortable indicates solid, independent working proficiency.
	LevelComfortable Level = "comfortable"
	// LevelExpert indicates deep expertise in a skill.
	LevelExpert Level = "expert"
)

// Valid reports whether l is a recognized proficiency level.
func (l Level) Valid() bool {
	switch l {
	case LevelUsed, LevelComfortable, LevelExpert:
		return true
	default:
		return false
	}
}

// SkillEntry records a developer's proficiency and experience for a single skill.
type SkillEntry struct {
	SkillID skills.ID `json:"skill_id"`
	Level   Level     `json:"level"`
	Years   float64   `json:"years"`
}

// UnmarshalJSON accepts either "skill_id" (canonical) or "skill" for SkillID.
func (s *SkillEntry) UnmarshalJSON(data []byte) error {
	type alias SkillEntry
	var aux struct {
		alias
		Skill *skills.ID `json:"skill"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return fmt.Errorf("unmarshal skill entry: %w", err)
	}
	*s = SkillEntry(aux.alias)
	if s.SkillID == 0 && aux.Skill != nil {
		s.SkillID = *aux.Skill
	}
	return nil
}

// PlannedStep is a persisted step in a developer's active learning path.
type PlannedStep struct {
	ID          string     `json:"id"`
	SkillID     skills.ID  `json:"skill_id"`
	Title       string     `json:"title"`
	Minutes     int        `json:"minutes"`
	Requires    []string   `json:"requires,omitempty"`
	Note        string     `json:"note,omitempty"`
	Explanation string     `json:"explanation,omitempty"`
	Done        bool       `json:"done,omitempty"`
	DoneAt      *time.Time `json:"done_at,omitempty"`
}

// PlanState records the active learning plan and progress for a profile.
type PlanState struct {
	Goal           string        `json:"goal,omitempty"`
	Added          []skills.ID   `json:"added,omitempty"`
	Removed        []skills.ID   `json:"removed,omitempty"`
	Steps          []PlannedStep `json:"steps,omitempty"`
	LastActivityAt *time.Time    `json:"last_activity_at,omitempty"`
}

// Profile holds a developer's current skills, learning goal, and manual target overrides.
// Profile is passed and returned as a value because its fields are small and its slices
// are explicitly replaced on save rather than mutated in place across callers.
type Profile struct {
	ID      string       `json:"id"`
	Skills  []SkillEntry `json:"skills"`
	Goal    string       `json:"goal"`
	Added   []skills.ID  `json:"added,omitempty"`
	Removed []skills.ID  `json:"removed,omitempty"`
	Plan    *PlanState   `json:"plan,omitempty"`
}

// Store persists and retrieves developer profiles.
// Defined in profile (where it is used) so callers depend on a small interface
// rather than a concrete storage implementation.
type Store interface {
	Get(ctx context.Context, id string) (Profile, error)
	Save(ctx context.Context, p Profile) error
}

// Service validates and manages developer profiles against a skill graph.
// NewService returns *Service so callers share a single configured service instance.
type Service struct {
	store Store
	graph *skills.Graph
}

// NewService creates a profile Service backed by store and validated against graph.
func NewService(store Store, graph *skills.Graph) *Service {
	return &Service{
		store: store,
		graph: graph,
	}
}

// Get retrieves a profile by id from the underlying store.
func (s *Service) Get(ctx context.Context, id string) (Profile, error) {
	if err := ctx.Err(); err != nil {
		return Profile{}, fmt.Errorf("get profile: %w", err)
	}
	if strings.TrimSpace(id) == "" {
		return Profile{}, fmt.Errorf("get profile: empty profile id")
	}
	p, err := s.store.Get(ctx, id)
	if err != nil {
		return Profile{}, fmt.Errorf("get profile %q: %w", id, err)
	}
	return p, nil
}

// Save validates p against the skill graph and persists it via the store.
func (s *Service) Save(ctx context.Context, p Profile) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("save profile: %w", err)
	}
	if err := s.Validate(p); err != nil {
		return fmt.Errorf("%w: %w", ErrValidation, err)
	}
	if err := s.store.Save(ctx, p); err != nil {
		return fmt.Errorf("save profile %q: %w", p.ID, err)
	}
	return nil
}

// Validate checks that p has a non-empty ID, known skill IDs, valid levels,
// non-negative finite years, and no duplicate skill entries.
func (s *Service) Validate(p Profile) error {
	if strings.TrimSpace(p.ID) == "" {
		return errors.New("profile id is required")
	}
	if s.graph == nil {
		return errors.New("skill graph is not configured")
	}

	seen := make(map[skills.ID]struct{}, len(p.Skills))
	for _, entry := range p.Skills {
		if _, ok := s.graph.Skill(entry.SkillID); !ok {
			return fmt.Errorf("unknown skill id %d", entry.SkillID)
		}
		if _, dup := seen[entry.SkillID]; dup {
			return fmt.Errorf("duplicate skill id %d", entry.SkillID)
		}
		seen[entry.SkillID] = struct{}{}

		if !entry.Level.Valid() {
			return fmt.Errorf("invalid level %q for skill %d", entry.Level, entry.SkillID)
		}
		if math.IsNaN(entry.Years) || math.IsInf(entry.Years, 0) || entry.Years < 0 {
			return fmt.Errorf("invalid years %v for skill %d: must be >= 0", entry.Years, entry.SkillID)
		}
	}

	for _, id := range p.Added {
		if _, ok := s.graph.Skill(id); !ok {
			return fmt.Errorf("unknown added skill id %d", id)
		}
	}
	for _, id := range p.Removed {
		if _, ok := s.graph.Skill(id); !ok {
			return fmt.Errorf("unknown removed skill id %d", id)
		}
	}

	return nil
}
