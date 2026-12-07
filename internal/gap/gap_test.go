package gap_test

import (
	"testing"

	"pathfinder/internal/gap"
	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
)

func loadGraph(t *testing.T) *skills.Graph {
	t.Helper()
	g, err := skills.Load()
	if err != nil {
		t.Fatalf("skills.Load() unexpected error: %v", err)
	}
	return g
}

func mustResolve(t *testing.T, g *skills.Graph, name string) skills.ID {
	t.Helper()
	id, ok := g.Resolve(name)
	if !ok {
		t.Fatalf("Resolve(%q) = false", name)
	}
	return id
}

func TestAnalyze(t *testing.T) {
	g := loadGraph(t)
	pandasID := mustResolve(t, g, "Pandas")
	pythonID := mustResolve(t, g, "Python")
	dockerID := mustResolve(t, g, "Docker")
	goID := mustResolve(t, g, "Go")
	postgresID := mustResolve(t, g, "PostgreSQL")

	tests := []struct {
		name      string
		prof      profile.Profile
		targets   []skills.ID
		wantNames []string
	}{
		{
			name: "Pandas-only profile has no Python gap",
			prof: profile.Profile{
				ID: "dev-1",
				Skills: []profile.SkillEntry{
					{SkillID: pandasID, Level: profile.LevelComfortable, Years: 2},
				},
			},
			targets:   []skills.ID{pythonID},
			wantNames: nil,
		},
		{
			name: "Docker without Go has a Go gap",
			prof: profile.Profile{
				ID: "dev-2",
				Skills: []profile.SkillEntry{
					{SkillID: dockerID, Level: profile.LevelUsed, Years: 1},
				},
			},
			targets:   []skills.ID{goID},
			wantNames: []string{"Golang"},
		},
		{
			name: "removing a target removes its gap",
			prof: profile.Profile{
				ID: "dev-3",
				Skills: []profile.SkillEntry{
					{SkillID: dockerID, Level: profile.LevelUsed, Years: 1},
				},
				Removed: []skills.ID{goID},
			},
			targets:   []skills.ID{goID},
			wantNames: nil,
		},
		{
			name: "added target appears as gap when missing",
			prof: profile.Profile{
				ID: "dev-4",
				Skills: []profile.SkillEntry{
					{SkillID: dockerID, Level: profile.LevelUsed, Years: 1},
				},
				Added: []skills.ID{postgresID},
			},
			targets:   []skills.ID{goID},
			wantNames: []string{"Golang", "PostgreSQL"},
		},
		{
			name: "added then removed target produces no gap",
			prof: profile.Profile{
				ID:      "dev-5",
				Added:   []skills.ID{postgresID},
				Removed: []skills.ID{postgresID},
			},
			targets:   nil,
			wantNames: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := gap.Analyze(g, tc.prof, tc.targets)
			if len(got) != len(tc.wantNames) {
				t.Fatalf("Analyze() len = %d, want %d (%+v)", len(got), len(tc.wantNames), got)
			}
			for i, wantName := range tc.wantNames {
				if got[i].Name != wantName {
					t.Errorf("got[%d].Name = %q, want %q", i, got[i].Name, wantName)
				}
				if got[i].Reason == "" {
					t.Errorf("got[%d].Reason is empty", i)
				}
			}
		})
	}
}

func TestGoalTargets(t *testing.T) {
	g := loadGraph(t)

	tests := []struct {
		name     string
		goal     string
		wantMin  int
		wantName string
	}{
		{name: "exact skill name", goal: "Next.js", wantMin: 1, wantName: "Next.js"},
		{name: "free text sentence", goal: "Learn Go and PostgreSQL", wantMin: 2, wantName: "Golang"},
		{name: "empty goal", goal: "   ", wantMin: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := gap.GoalTargets(g, tc.goal)
			if len(got) < tc.wantMin {
				t.Fatalf("GoalTargets(%q) len = %d, want >= %d", tc.goal, len(got), tc.wantMin)
			}
			if tc.wantName != "" {
				found := false
				for _, id := range got {
					if s, ok := g.Skill(id); ok && s.Name == tc.wantName {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("GoalTargets(%q) = %v, did not include %q", tc.goal, got, tc.wantName)
				}
			}
		})
	}
}
