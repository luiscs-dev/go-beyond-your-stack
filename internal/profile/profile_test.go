package profile_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"

	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
)

type memStore struct {
	data map[string]profile.Profile
}

func newMemStore() *memStore {
	return &memStore{data: make(map[string]profile.Profile)}
}

func (m *memStore) Get(ctx context.Context, id string) (profile.Profile, error) {
	if err := ctx.Err(); err != nil {
		return profile.Profile{}, err
	}
	p, ok := m.data[id]
	if !ok {
		return profile.Profile{}, profile.ErrNotFound
	}
	return p, nil
}

func (m *memStore) Save(ctx context.Context, p profile.Profile) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.data[p.ID] = p
	return nil
}

func loadTestGraph(t *testing.T) *skills.Graph {
	t.Helper()
	g, err := skills.Load()
	if err != nil {
		t.Fatalf("skills.Load() unexpected error: %v", err)
	}
	return g
}

func TestServiceSaveValidation(t *testing.T) {
	g := loadTestGraph(t)
	jsID, ok := g.Resolve("JavaScript")
	if !ok {
		t.Fatal("Resolve(JavaScript) = false")
	}
	nodeID, ok := g.Resolve("Node.js")
	if !ok {
		t.Fatal("Resolve(Node.js) = false")
	}
	nextID, ok := g.Resolve("Next.js")
	if !ok {
		t.Fatal("Resolve(Next.js) = false")
	}

	tests := []struct {
		name    string
		prof    profile.Profile
		wantErr bool
	}{
		{
			name: "valid profile with all levels and overrides",
			prof: profile.Profile{
				ID:   "dev-1",
				Goal: "Build full-stack apps with Next.js",
				Skills: []profile.SkillEntry{
					{SkillID: jsID, Level: profile.LevelExpert, Years: 5},
					{SkillID: nodeID, Level: profile.LevelComfortable, Years: 2.5},
					{SkillID: nextID, Level: profile.LevelUsed, Years: 0},
				},
				Added:   []skills.ID{nextID},
				Removed: []skills.ID{jsID},
			},
			wantErr: false,
		},
		{
			name: "reject empty profile id",
			prof: profile.Profile{
				ID:   "  ",
				Goal: "Learn Go",
			},
			wantErr: true,
		},
		{
			name: "reject unknown skill id",
			prof: profile.Profile{
				ID: "dev-1",
				Skills: []profile.SkillEntry{
					{SkillID: skills.ID(999999), Level: profile.LevelUsed, Years: 1},
				},
			},
			wantErr: true,
		},
		{
			name: "reject duplicate skill id",
			prof: profile.Profile{
				ID: "dev-1",
				Skills: []profile.SkillEntry{
					{SkillID: jsID, Level: profile.LevelUsed, Years: 1},
					{SkillID: jsID, Level: profile.LevelExpert, Years: 3},
				},
			},
			wantErr: true,
		},
		{
			name: "reject invalid level",
			prof: profile.Profile{
				ID: "dev-1",
				Skills: []profile.SkillEntry{
					{SkillID: jsID, Level: profile.Level("guru"), Years: 1},
				},
			},
			wantErr: true,
		},
		{
			name: "reject negative years",
			prof: profile.Profile{
				ID: "dev-1",
				Skills: []profile.SkillEntry{
					{SkillID: jsID, Level: profile.LevelUsed, Years: -0.5},
				},
			},
			wantErr: true,
		},
		{
			name: "reject NaN years",
			prof: profile.Profile{
				ID: "dev-1",
				Skills: []profile.SkillEntry{
					{SkillID: jsID, Level: profile.LevelUsed, Years: math.NaN()},
				},
			},
			wantErr: true,
		},
		{
			name: "reject unknown added skill id",
			prof: profile.Profile{
				ID:    "dev-1",
				Added: []skills.ID{skills.ID(999999)},
			},
			wantErr: true,
		},
		{
			name: "reject unknown removed skill id",
			prof: profile.Profile{
				ID:      "dev-1",
				Removed: []skills.ID{skills.ID(999999)},
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := profile.NewService(newMemStore(), g)
			err := svc.Save(context.Background(), tc.prof)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Save() err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestServiceGet(t *testing.T) {
	g := loadTestGraph(t)
	jsID, _ := g.Resolve("JavaScript")

	st := newMemStore()
	svc := profile.NewService(st, g)

	want := profile.Profile{
		ID:   "dev-1",
		Goal: "Learn Go",
		Skills: []profile.SkillEntry{
			{SkillID: jsID, Level: profile.LevelComfortable, Years: 3},
		},
	}
	if err := svc.Save(context.Background(), want); err != nil {
		t.Fatalf("Save() unexpected error: %v", err)
	}

	t.Run("existing profile", func(t *testing.T) {
		got, err := svc.Get(context.Background(), "dev-1")
		if err != nil {
			t.Fatalf("Get() unexpected error: %v", err)
		}
		if got.ID != want.ID || got.Goal != want.Goal || len(got.Skills) != 1 {
			t.Fatalf("Get() = %+v, want %+v", got, want)
		}
	})

	t.Run("missing profile returns ErrNotFound", func(t *testing.T) {
		_, err := svc.Get(context.Background(), "missing")
		if !errors.Is(err, profile.ErrNotFound) {
			t.Fatalf("Get() err = %v, want ErrNotFound", err)
		}
	})

	t.Run("empty id rejected", func(t *testing.T) {
		_, err := svc.Get(context.Background(), "")
		if err == nil {
			t.Fatal("Get(\"\") expected error, got nil")
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := svc.Get(ctx, "dev-1")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Get() err = %v, want context.Canceled", err)
		}
	})
}

func TestSkillEntryUnmarshalJSON(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantID  skills.ID
		wantErr bool
	}{
		{
			name:   "canonical skill_id field",
			input:  `{"skill_id": 173, "level": "expert", "years": 5}`,
			wantID: 173,
		},
		{
			name:   "alias skill field",
			input:  `{"skill": 173, "level": "expert", "years": 5}`,
			wantID: 173,
		},
		{
			name:    "invalid json",
			input:   `{bad`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got profile.SkillEntry
			err := json.Unmarshal([]byte(tc.input), &got)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Unmarshal() err = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && got.SkillID != tc.wantID {
				t.Errorf("SkillID = %d, want %d", got.SkillID, tc.wantID)
			}
		})
	}
}
