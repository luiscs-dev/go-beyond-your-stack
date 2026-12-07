package planner_test

import (
	"testing"
	"time"

	"pathfinder/internal/gap"
	"pathfinder/internal/planner"
	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
)

type fakeClock struct {
	now time.Time
}

func (c fakeClock) Now() time.Time {
	return c.now
}

func TestReplan(t *testing.T) {
	g := loadTestGraph(t)
	o, err := planner.LoadOverlay(g)
	if err != nil {
		t.Fatalf("LoadOverlay() unexpected error: %v", err)
	}
	b := planner.NewBuilder(g, o)

	goID := mustResolveSkill(t, g, "Golang")
	sqlID := mustResolveSkill(t, g, "SQL")
	day1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	baseGaps := []gap.Gap{{SkillID: goID, Name: "Golang"}}
	baseProf := profile.Profile{ID: "dev-1", Goal: "go-backend"}
	basePath := b.Build(baseGaps, baseProf)
	baseState := planner.ToPlanState(baseProf, basePath, day1)
	baseState.Steps[0].Done = true
	doneAt := day1.Add(30 * time.Minute)
	baseState.Steps[0].DoneAt = &doneAt

	tests := []struct {
		name               string
		prof               profile.Profile
		gaps               []gap.Gap
		clock              planner.Clock
		wantRebuilt        bool
		wantReviewInserted bool
		wantFirstPendingID string
		wantDonePreserved  bool
		wantAllDone        bool
	}{
		{
			name: "missed day inserts short review step and pushes remaining back",
			prof: profile.Profile{
				ID:   "dev-1",
				Goal: "go-backend",
				Plan: &baseState,
			},
			gaps:               baseGaps,
			clock:              fakeClock{now: day1.Add(48 * time.Hour)},
			wantRebuilt:        false,
			wantReviewInserted: true,
			wantFirstPendingID: "review-go-types",
			wantDonePreserved:  true,
		},
		{
			name: "next day without gap does not insert review",
			prof: profile.Profile{
				ID:   "dev-1",
				Goal: "go-backend",
				Plan: &baseState,
			},
			gaps:               baseGaps,
			clock:              fakeClock{now: day1.Add(24 * time.Hour)},
			wantRebuilt:        false,
			wantReviewInserted: false,
			wantFirstPendingID: "go-errors",
			wantDonePreserved:  true,
		},
		{
			name: "goal or target change rebuilds path and keeps completed steps done",
			prof: profile.Profile{
				ID:    "dev-1",
				Goal:  "go-backend",
				Added: []skills.ID{sqlID},
				Plan:  &baseState,
			},
			gaps: []gap.Gap{
				{SkillID: goID, Name: "Golang"},
				{SkillID: sqlID, Name: "SQL"},
			},
			clock:              fakeClock{now: day1.Add(12 * time.Hour)},
			wantRebuilt:        true,
			wantReviewInserted: false,
			wantFirstPendingID: "go-errors",
			wantDonePreserved:  true,
		},
		{
			name: "all steps done produces no next step and no review on missed day",
			prof: func() profile.Profile {
				allDone := baseState
				steps := make([]profile.PlannedStep, len(baseState.Steps))
				copy(steps, baseState.Steps)
				for i := range steps {
					steps[i].Done = true
					steps[i].DoneAt = &doneAt
				}
				allDone.Steps = steps
				return profile.Profile{
					ID:   "dev-1",
					Goal: "go-backend",
					Plan: &allDone,
				}
			}(),
			gaps:               baseGaps,
			clock:              fakeClock{now: day1.Add(72 * time.Hour)},
			wantRebuilt:        false,
			wantReviewInserted: false,
			wantDonePreserved:  true,
			wantAllDone:        true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := b.Replan(tc.gaps, tc.prof, tc.clock.Now())
			if res.Rebuilt != tc.wantRebuilt {
				t.Errorf("Rebuilt = %v, want %v", res.Rebuilt, tc.wantRebuilt)
			}
			if res.ReviewInserted != tc.wantReviewInserted {
				t.Errorf("ReviewInserted = %v, want %v", res.ReviewInserted, tc.wantReviewInserted)
			}
			if tc.wantDonePreserved {
				if len(res.Plan.Steps) == 0 || !res.Plan.Steps[0].Done {
					t.Errorf("expected first step (%s) to remain Done", res.Plan.Steps[0].ID)
				}
			}

			next, remaining, ok := planner.NextStep(&res.Plan)
			if tc.wantAllDone {
				if ok || remaining != 0 {
					t.Fatalf("NextStep() = (%+v, %d, %v), want all done", next, remaining, ok)
				}
				return
			}
			if !ok {
				t.Fatalf("NextStep() ok = false, want true")
			}
			if next.ID != tc.wantFirstPendingID {
				t.Errorf("NextStep().ID = %q, want %q", next.ID, tc.wantFirstPendingID)
			}
		})
	}
}
