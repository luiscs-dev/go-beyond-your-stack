package planner_test

import (
	"strings"
	"testing"

	"pathfinder/internal/planner"
	"pathfinder/internal/skills"
)

func loadTestGraph(t *testing.T) *skills.Graph {
	t.Helper()
	g, err := skills.Load()
	if err != nil {
		t.Fatalf("skills.Load() unexpected error: %v", err)
	}
	return g
}

func TestLoadOverlayEmbedded(t *testing.T) {
	g := loadTestGraph(t)
	o, err := planner.LoadOverlay(g)
	if err != nil {
		t.Fatalf("LoadOverlay() unexpected error: %v", err)
	}

	t.Run("goal lookup", func(t *testing.T) {
		goal, ok := o.Goal("go-backend")
		if !ok {
			t.Fatal("Goal(go-backend) = false, want true")
		}
		if goal.Name != "Go backend developer" || len(goal.Targets) != 1 || goal.Targets[0] != 52 {
			t.Errorf("unexpected goal: %+v", goal)
		}
	})

	t.Run("lessons for Go", func(t *testing.T) {
		lessons := o.LessonsFor(52)
		if len(lessons) != 3 {
			t.Fatalf("LessonsFor(52) len = %d, want 3", len(lessons))
		}
		if lessons[0].ID != "go-types" || lessons[1].ID != "go-errors" || lessons[2].ID != "go-testing" {
			t.Errorf("unexpected lesson IDs: %+v", lessons)
		}
	})

	t.Run("aliases map", func(t *testing.T) {
		aliases := o.Aliases()
		if aliases["go"] != 52 || aliases["golang"] != 52 || aliases["py"] != 75 || aliases["sql"] != 92 {
			t.Errorf("unexpected aliases: %v", aliases)
		}
	})
}

func TestLevelRank(t *testing.T) {
	if !(planner.LevelUsed.Rank() < planner.LevelComfortable.Rank() &&
		planner.LevelComfortable.Rank() < planner.LevelExpert.Rank()) {
		t.Fatalf("unexpected rank order: used=%d comfortable=%d expert=%d",
			planner.LevelUsed.Rank(), planner.LevelComfortable.Rank(), planner.LevelExpert.Rank())
	}
	if planner.Level("invalid").Rank() != 0 {
		t.Errorf("invalid level rank = %d, want 0", planner.Level("invalid").Rank())
	}
}

func TestAliasesCaseInsensitive(t *testing.T) {
	g := loadTestGraph(t)
	data := []byte(`{
		"aliases": {
			"52": ["Go", "GOLANG"]
		},
		"goals": {},
		"lessons": {}
	}`)
	o, err := planner.ParseOverlay(g, data)
	if err != nil {
		t.Fatalf("ParseOverlay() unexpected error: %v", err)
	}
	aliases := o.Aliases()
	if aliases["go"] != 52 || aliases["golang"] != 52 {
		t.Errorf("expected lowercased aliases, got %v", aliases)
	}
	if _, exists := aliases["Go"]; exists {
		t.Errorf("expected mixed-case key to be normalized, got %v", aliases)
	}
}

func TestParseOverlayRejections(t *testing.T) {
	g := loadTestGraph(t)

	tests := []struct {
		name        string
		json        string
		wantErrPart string
	}{
		{
			name:        "invalid JSON",
			json:        `{not json`,
			wantErrPart: "json",
		},
		{
			name:        "non-numeric skill key in lessons",
			json:        `{"lessons": {"golang": []}}`,
			wantErrPart: "golang",
		},
		{
			name:        "non-numeric skill key in aliases",
			json:        `{"aliases": {"go": ["golang"]}}`,
			wantErrPart: "go",
		},
		{
			name:        "unknown skill ID in lessons key",
			json:        `{"lessons": {"999999": []}}`,
			wantErrPart: "999999",
		},
		{
			name:        "unknown skill ID in aliases key",
			json:        `{"aliases": {"999999": ["x"]}}`,
			wantErrPart: "999999",
		},
		{
			name:        "unknown skill ID in skip_if",
			json:        `{"lessons": {"52": [{"id": "l1", "title": "T", "minutes": 10, "skip_if": [{"skill": 999999, "min_level": "used", "reason": "r", "shrink_to_minutes": 0}]}]}}`,
			wantErrPart: "999999",
		},
		{
			name:        "unknown skill ID in goal targets",
			json:        `{"goals": {"g1": {"name": "G", "targets": [999999]}}}`,
			wantErrPart: "999999",
		},
		{
			name: "duplicate lesson IDs globally",
			json: `{"lessons": {
				"52": [{"id": "dup", "title": "A", "minutes": 10}],
				"75": [{"id": "dup", "title": "B", "minutes": 10}]
			}}`,
			wantErrPart: "dup",
		},
		{
			name:        "requires unknown lesson",
			json:        `{"lessons": {"52": [{"id": "l1", "title": "A", "minutes": 10, "requires": ["missing-lesson"]}]}}`,
			wantErrPart: "missing-lesson",
		},
		{
			name: "requires cycle reports lesson IDs",
			json: `{"lessons": {"52": [
				{"id": "l1", "title": "A", "minutes": 10, "requires": ["l2"]},
				{"id": "l2", "title": "B", "minutes": 10, "requires": ["l1"]}
			]}}`,
			wantErrPart: "l1",
		},
		{
			name:        "minutes <= 0",
			json:        `{"lessons": {"52": [{"id": "l1", "title": "A", "minutes": 0}]}}`,
			wantErrPart: "l1",
		},
		{
			name:        "invalid min_level",
			json:        `{"lessons": {"52": [{"id": "l1", "title": "A", "minutes": 10, "skip_if": [{"skill": 75, "min_level": "wizard", "reason": "r", "shrink_to_minutes": 5}]}]}}`,
			wantErrPart: "wizard",
		},
		{
			name:        "shrink_to_minutes < 0",
			json:        `{"lessons": {"52": [{"id": "l1", "title": "A", "minutes": 10, "skip_if": [{"skill": 75, "min_level": "used", "reason": "r", "shrink_to_minutes": -1}]}]}}`,
			wantErrPart: "l1",
		},
		{
			name:        "shrink_to_minutes >= lesson minutes",
			json:        `{"lessons": {"52": [{"id": "l1", "title": "A", "minutes": 10, "skip_if": [{"skill": 75, "min_level": "used", "reason": "r", "shrink_to_minutes": 10}]}]}}`,
			wantErrPart: "l1",
		},
		{
			name:        "empty reason in skip rule",
			json:        `{"lessons": {"52": [{"id": "l1", "title": "A", "minutes": 10, "skip_if": [{"skill": 75, "min_level": "used", "reason": "   ", "shrink_to_minutes": 0}]}]}}`,
			wantErrPart: "l1",
		},
		{
			name:        "conflicting case-insensitive alias",
			json:        `{"aliases": {"52": ["shared"], "75": ["SHARED"]}}`,
			wantErrPart: "SHARED",
		},
		{
			name:        "goal with no targets",
			json:        `{"goals": {"empty-goal": {"name": "Empty", "targets": []}}}`,
			wantErrPart: "empty-goal",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planner.ParseOverlay(g, []byte(tc.json))
			if err == nil {
				t.Fatalf("ParseOverlay() succeeded, want error containing %q", tc.wantErrPart)
			}
			if !strings.Contains(err.Error(), tc.wantErrPart) {
				t.Errorf("ParseOverlay() err = %q, want substring %q", err.Error(), tc.wantErrPart)
			}
		})
	}
}
