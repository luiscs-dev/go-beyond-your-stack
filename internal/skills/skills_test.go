package skills_test

import (
	"testing"

	"pathfinder/internal/skills"
)

func TestLoadEmbedded(t *testing.T) {
	g, err := skills.Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	nextID, ok := g.Resolve("Next.js")
	if !ok {
		t.Fatalf("Resolve(Next.js) = false, want true")
	}

	t.Run("Ancestors(Next.js)", func(t *testing.T) {
		got := g.Ancestors(nextID)
		want := []string{"Node.js", "JavaScript"}
		if len(got) != len(want) {
			t.Fatalf("Ancestors(Next.js) len = %d, want %d (%v)", len(got), len(want), got)
		}
		for i, w := range want {
			if got[i].Name != w {
				t.Errorf("Ancestors(Next.js)[%d].Name = %q, want %q", i, got[i].Name, w)
			}
		}
	})

	t.Run("Skill and Children", func(t *testing.T) {
		nodeID, ok := g.Resolve("Node.js")
		if !ok {
			t.Fatalf("Resolve(Node.js) = false, want true")
		}
		s, ok := g.Skill(nodeID)
		if !ok {
			t.Fatalf("Skill(%d) = false, want true", nodeID)
		}
		if s.Name != "Node.js" {
			t.Errorf("Skill(%d).Name = %q, want Node.js", nodeID, s.Name)
		}
		children := g.Children(nodeID)
		foundNext := false
		for _, c := range children {
			if c.ID == nextID {
				foundNext = true
				break
			}
		}
		if !foundNext {
			t.Errorf("Children(Node.js) did not include Next.js (%d)", nextID)
		}
	})
}

func TestResolve(t *testing.T) {
	g, err := skills.Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	tests := []struct {
		name     string
		input    string
		wantName string
		wantOK   bool
	}{
		{name: "exact match", input: "JavaScript", wantName: "JavaScript", wantOK: true},
		{name: "case insensitive", input: "javascript", wantName: "JavaScript", wantOK: true},
		{name: "trimmed whitespace", input: "  TypeScript  ", wantName: "TypeScript", wantOK: true},
		{name: "alias nodejs", input: "nodejs", wantName: "Node.js", wantOK: true},
		{name: "alias next", input: "NEXT", wantName: "Next.js", wantOK: true},
		{name: "alias postgres", input: "postgres", wantName: "PostgreSQL", wantOK: true},
		{name: "unknown skill", input: "nonexistent-skill", wantOK: false},
		{name: "empty input", input: "   ", wantOK: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, ok := g.Resolve(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("Resolve(%q) ok = %v, want %v", tc.input, ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			s, exists := g.Skill(id)
			if !exists {
				t.Fatalf("Skill(%d) not found", id)
			}
			if s.Name != tc.wantName {
				t.Errorf("Resolve(%q) -> %q, want %q", tc.input, s.Name, tc.wantName)
			}
		})
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		json    string
		wantErr bool
	}{
		{
			name: "child before parent succeeds via two-pass indexing",
			json: `[
				{"id": 2, "name": "Next.js", "parent_id": 1},
				{"id": 1, "name": "Node.js", "parent_id": null}
			]`,
			wantErr: false,
		},
		{
			name: "reject duplicate IDs",
			json: `[
				{"id": 1, "name": "Go", "parent_id": null},
				{"id": 1, "name": "Rust", "parent_id": null}
			]`,
			wantErr: true,
		},
		{
			name: "reject dangling parent",
			json: `[
				{"id": 1, "name": "Next.js", "parent_id": 999}
			]`,
			wantErr: true,
		},
		{
			name: "reject self cycle",
			json: `[
				{"id": 1, "name": "Loop", "parent_id": 1}
			]`,
			wantErr: true,
		},
		{
			name: "reject multi-node cycle",
			json: `[
				{"id": 1, "name": "A", "parent_id": 2},
				{"id": 2, "name": "B", "parent_id": 3},
				{"id": 3, "name": "C", "parent_id": 1}
			]`,
			wantErr: true,
		},
		{
			name:    "reject invalid json",
			json:    `{not valid json`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g, err := skills.Parse([]byte(tc.json))
			if (err != nil) != tc.wantErr {
				t.Fatalf("Parse() err = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && g == nil {
				t.Fatal("Parse() returned nil graph without error")
			}
		})
	}
}
