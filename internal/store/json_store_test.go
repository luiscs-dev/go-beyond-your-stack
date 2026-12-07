package store_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
	"pathfinder/internal/store"
)

func TestJSONStoreRoundTrip(t *testing.T) {
	tests := []struct {
		name     string
		profiles []profile.Profile
		lookupID string
		wantGoal string
		wantErr  error
	}{
		{
			name:     "missing file returns ErrNotFound",
			profiles: nil,
			lookupID: "dev-1",
			wantErr:  profile.ErrNotFound,
		},
		{
			name: "save and get single profile",
			profiles: []profile.Profile{
				{
					ID:   "dev-1",
					Goal: "Master backend Go",
					Skills: []profile.SkillEntry{
						{SkillID: skills.ID(7), Level: profile.LevelComfortable, Years: 3},
					},
					Added:   []skills.ID{skills.ID(14)},
					Removed: []skills.ID{skills.ID(22)},
				},
			},
			lookupID: "dev-1",
			wantGoal: "Master backend Go",
		},
		{
			name: "overwrite existing profile preserves others",
			profiles: []profile.Profile{
				{ID: "dev-1", Goal: "First goal"},
				{ID: "dev-2", Goal: "Second dev goal"},
				{ID: "dev-1", Goal: "Updated goal"},
			},
			lookupID: "dev-1",
			wantGoal: "Updated goal",
		},
		{
			name: "missing id in existing file returns ErrNotFound",
			profiles: []profile.Profile{
				{ID: "dev-1", Goal: "First goal"},
			},
			lookupID: "dev-99",
			wantErr:  profile.ErrNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "nested", "profiles.json")
			st := store.NewJSONStore(path)
			ctx := context.Background()

			for _, p := range tc.profiles {
				if err := st.Save(ctx, p); err != nil {
					t.Fatalf("Save(%q) unexpected error: %v", p.ID, err)
				}
			}

			got, err := st.Get(ctx, tc.lookupID)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Get(%q) err = %v, want %v", tc.lookupID, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Get(%q) unexpected error: %v", tc.lookupID, err)
			}
			if got.Goal != tc.wantGoal {
				t.Errorf("Get(%q).Goal = %q, want %q", tc.lookupID, got.Goal, tc.wantGoal)
			}

			entries, err := os.ReadDir(filepath.Dir(path))
			if err != nil {
				t.Fatalf("ReadDir() unexpected error: %v", err)
			}
			if len(entries) != 1 || entries[0].Name() != "profiles.json" {
				t.Errorf("unexpected files in store dir: %v", entries)
			}
		})
	}
}

func TestJSONStoreContextCanceled(t *testing.T) {
	st := store.NewJSONStore(filepath.Join(t.TempDir(), "profiles.json"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	t.Run("Save", func(t *testing.T) {
		err := st.Save(ctx, profile.Profile{ID: "dev-1"})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Save() err = %v, want context.Canceled", err)
		}
	})

	t.Run("Get", func(t *testing.T) {
		_, err := st.Get(ctx, "dev-1")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Get() err = %v, want context.Canceled", err)
		}
	})
}

func TestJSONStoreConcurrentWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	st := store.NewJSONStore(path)
	ctx := context.Background()

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers*2)

	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := fmt.Sprintf("dev-%d", idx)
			p := profile.Profile{
				ID:   id,
				Goal: fmt.Sprintf("Goal %d", idx),
				Skills: []profile.SkillEntry{
					{SkillID: skills.ID(7), Level: profile.LevelUsed, Years: float64(idx)},
				},
			}
			if err := st.Save(ctx, p); err != nil {
				errs <- err
				return
			}
			got, err := st.Get(ctx, id)
			if err != nil {
				errs <- err
				return
			}
			if got.Goal != p.Goal {
				errs <- fmt.Errorf("got goal %q, want %q", got.Goal, p.Goal)
			}
		}(i)
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("concurrent operation failed: %v", err)
	}

	for i := range workers {
		id := fmt.Sprintf("dev-%d", i)
		got, err := st.Get(ctx, id)
		if err != nil {
			t.Fatalf("final Get(%q) failed: %v", id, err)
		}
		if got.Goal != fmt.Sprintf("Goal %d", i) {
			t.Errorf("final Get(%q).Goal = %q, want %q", id, got.Goal, fmt.Sprintf("Goal %d", i))
		}
	}
}
