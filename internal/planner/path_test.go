package planner_test

import (
	"strings"
	"testing"

	"pathfinder/internal/gap"
	"pathfinder/internal/planner"
	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
)

func mustResolveSkill(t *testing.T, g *skills.Graph, name string) skills.ID {
	t.Helper()
	id, ok := g.Resolve(name)
	if !ok {
		t.Fatalf("Resolve(%q) = false", name)
	}
	return id
}

func totalMinutes(p planner.Path) int {
	total := 0
	for _, s := range p.Steps {
		total += s.Minutes
	}
	return total
}

func TestBuildContrastingProfiles(t *testing.T) {
	g := loadTestGraph(t)
	o, err := planner.LoadOverlay(g)
	if err != nil {
		t.Fatalf("LoadOverlay() unexpected error: %v", err)
	}
	b := planner.NewBuilder(g, o)

	pandasID := mustResolveSkill(t, g, "Pandas")
	sqlID := mustResolveSkill(t, g, "SQL")
	javaID := mustResolveSkill(t, g, "Java")
	goID := mustResolveSkill(t, g, "Golang")

	goGap := []gap.Gap{{SkillID: goID, Name: "Golang", Reason: "Golang: required for target goal"}}

	tests := []struct {
		name            string
		prof            profile.Profile
		wantTotalMins   int
		wantShrunkCount int
	}{
		{
			name: "Pandas and SQL profile shrinks Python-equivalent Go lessons",
			prof: profile.Profile{
				ID:   "data-eng",
				Goal: "go-backend",
				Skills: []profile.SkillEntry{
					{SkillID: pandasID, Level: profile.LevelExpert, Years: 3},
					{SkillID: sqlID, Level: profile.LevelComfortable, Years: 4},
				},
			},
			wantTotalMins:   38, // 20 (go-types) + 10 (go-errors) + 8 (go-testing)
			wantShrunkCount: 2,
		},
		{
			name: "Java profile takes full Go lessons",
			prof: profile.Profile{
				ID:   "java-dev",
				Goal: "go-backend",
				Skills: []profile.SkillEntry{
					{SkillID: javaID, Level: profile.LevelExpert, Years: 5},
				},
			},
			wantTotalMins:   60, // 20 + 20 + 20
			wantShrunkCount: 0,
		},
	}

	paths := make(map[string]planner.Path, len(tests))
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := b.Build(goGap, tc.prof)
			paths[tc.name] = got

			if len(got.Steps) != 3 {
				t.Fatalf("Steps len = %d, want 3 (%+v)", len(got.Steps), got.Steps)
			}
			if got.Steps[0].ID != "go-types" {
				t.Errorf("first step = %q, want go-types", got.Steps[0].ID)
			}
			if mins := totalMinutes(got); mins != tc.wantTotalMins {
				t.Errorf("total minutes = %d, want %d", mins, tc.wantTotalMins)
			}
			shrunk := 0
			for _, s := range got.Steps {
				if s.Note != "" {
					shrunk++
					if !strings.Contains(s.Note, "because you know Python") {
						t.Errorf("expected 'because you know Python' note, got %q", s.Note)
					}
				}
			}
			if shrunk != tc.wantShrunkCount {
				t.Errorf("shrunk steps = %d, want %d", shrunk, tc.wantShrunkCount)
			}
		})
	}

	p1 := paths[tests[0].name]
	p2 := paths[tests[1].name]
	if totalMinutes(p1) == totalMinutes(p2) {
		t.Errorf("expected contrasting profiles to produce different total minutes (%d vs %d)", totalMinutes(p1), totalMinutes(p2))
	}
}

func TestBuildPipelineTransformations(t *testing.T) {
	g := loadTestGraph(t)
	javaID := mustResolveSkill(t, g, "Java")
	goID := mustResolveSkill(t, g, "Golang")

	tests := []struct {
		name        string
		overlayJSON string
		prof        profile.Profile
		gaps        []gap.Gap
		check       func(*testing.T, planner.Path)
	}{
		{
			name: "full skip records Skipped reason and preserves transitive requires",
			overlayJSON: `{
				"lessons": {
					"52": [
						{"id": "intro", "title": "Intro", "minutes": 15, "requires": []},
						{"id": "oop", "title": "Interfaces", "minutes": 20, "requires": ["intro"], "skip_if": [{"skill": 56, "min_level": "comfortable", "reason": "Java interfaces are similar", "shrink_to_minutes": 0}]},
						{"id": "concurrency", "title": "Goroutines", "minutes": 20, "requires": ["oop"]}
					]
				}
			}`,
			prof: profile.Profile{
				ID:     "dev-1",
				Skills: []profile.SkillEntry{{SkillID: javaID, Level: profile.LevelExpert, Years: 4}},
			},
			gaps: []gap.Gap{{SkillID: goID, Name: "Golang"}},
			check: func(t *testing.T, p planner.Path) {
				if len(p.Skipped) != 1 {
					t.Fatalf("Skipped len = %d, want 1", len(p.Skipped))
				}
				if !strings.HasPrefix(p.Skipped[0].Reason, "because you know Java:") {
					t.Errorf("unexpected skip reason: %q", p.Skipped[0].Reason)
				}
				if len(p.Steps) != 2 || p.Steps[0].ID != "intro" || p.Steps[1].ID != "concurrency" {
					t.Fatalf("unexpected steps: %+v", p.Steps)
				}
				if len(p.Steps[1].Requires) != 1 || p.Steps[1].Requires[0] != "intro" {
					t.Errorf("expected concurrency to inherit requires=[intro], got %v", p.Steps[1].Requires)
				}
			},
		},
		{
			name: "splits steps over 20 minutes into parts",
			overlayJSON: `{
				"lessons": {
					"52": [
						{"id": "deep-dive", "title": "Deep Dive", "minutes": 50, "requires": []}
					]
				}
			}`,
			prof: profile.Profile{ID: "dev-2"},
			gaps: []gap.Gap{{SkillID: goID, Name: "Golang"}},
			check: func(t *testing.T, p planner.Path) {
				if len(p.Steps) != 3 {
					t.Fatalf("Steps len = %d, want 3 (%+v)", len(p.Steps), p.Steps)
				}
				wantMins := []int{20, 20, 10}
				for i, w := range wantMins {
					if p.Steps[i].Minutes != w {
						t.Errorf("part %d minutes = %d, want %d", i, p.Steps[i].Minutes, w)
					}
				}
				if len(p.Steps[1].Requires) != 1 || p.Steps[1].Requires[0] != p.Steps[0].ID {
					t.Errorf("part 2 requires = %v, want [%s]", p.Steps[1].Requires, p.Steps[0].ID)
				}
			},
		},
		{
			name: "merges adjacent steps under 8 minutes",
			overlayJSON: `{
				"lessons": {
					"52": [
						{"id": "a", "title": "Part A", "minutes": 5, "requires": []},
						{"id": "b", "title": "Part B", "minutes": 6, "requires": []}
					]
				}
			}`,
			prof: profile.Profile{ID: "dev-3"},
			gaps: []gap.Gap{{SkillID: goID, Name: "Golang"}},
			check: func(t *testing.T, p planner.Path) {
				if len(p.Steps) != 1 {
					t.Fatalf("Steps len = %d, want 1 (%+v)", len(p.Steps), p.Steps)
				}
				if p.Steps[0].ID != "a+b" || p.Steps[0].Minutes != 11 {
					t.Errorf("unexpected merged step: %+v", p.Steps[0])
				}
			},
		},
		{
			name: "topological sort is deterministic and preserves tie order",
			overlayJSON: `{
				"lessons": {
					"52": [
						{"id": "last-by-dep", "title": "Last", "minutes": 10, "requires": ["first-by-dep"]},
						{"id": "tie-1", "title": "Tie 1", "minutes": 10, "requires": []},
						{"id": "first-by-dep", "title": "First", "minutes": 10, "requires": []},
						{"id": "tie-2", "title": "Tie 2", "minutes": 10, "requires": []}
					]
				}
			}`,
			prof: profile.Profile{ID: "dev-4"},
			gaps: []gap.Gap{{SkillID: goID, Name: "Golang"}},
			check: func(t *testing.T, p planner.Path) {
				wantOrder := []string{"tie-1", "first-by-dep", "last-by-dep", "tie-2"}
				if len(p.Steps) != len(wantOrder) {
					t.Fatalf("Steps len = %d, want %d", len(p.Steps), len(wantOrder))
				}
				for i, wantID := range wantOrder {
					if p.Steps[i].ID != wantID {
						t.Errorf("step[%d].ID = %q, want %q", i, p.Steps[i].ID, wantID)
					}
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o, err := planner.ParseOverlay(g, []byte(tc.overlayJSON))
			if err != nil {
				t.Fatalf("ParseOverlay() unexpected error: %v", err)
			}
			b := planner.NewBuilder(g, o)
			got := b.Build(tc.gaps, tc.prof)
			tc.check(t, got)
		})
	}
}
