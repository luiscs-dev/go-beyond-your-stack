package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"pathfinder/internal/profile"
)

// JSONStore persists profiles in a single JSON file on disk using atomic
// temp-file-and-rename writes. A per-instance sync.Mutex serializes access
// with no global state.
type JSONStore struct {
	mu   sync.Mutex
	path string
}

// NewJSONStore constructs a JSONStore backed by the file at path.
// Returns *JSONStore because it owns a sync.Mutex, which must not be copied.
func NewJSONStore(path string) *JSONStore {
	return &JSONStore{path: path}
}

// Get loads the profile with the given id from the JSON file.
func (s *JSONStore) Get(ctx context.Context, id string) (profile.Profile, error) {
	if err := ctx.Err(); err != nil {
		return profile.Profile{}, fmt.Errorf("json store get: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	all, err := s.readAllLocked()
	if err != nil {
		return profile.Profile{}, fmt.Errorf("json store get: %w", err)
	}

	p, ok := all[id]
	if !ok {
		return profile.Profile{}, fmt.Errorf("json store get %q: %w", id, profile.ErrNotFound)
	}
	return p, nil
}

// Save atomically writes p into the JSON file, preserving other stored profiles.
func (s *JSONStore) Save(ctx context.Context, p profile.Profile) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("json store save: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	all, err := s.readAllLocked()
	if err != nil {
		return fmt.Errorf("json store save: %w", err)
	}

	all[p.ID] = p

	if err := s.writeAllLocked(all); err != nil {
		return fmt.Errorf("json store save: %w", err)
	}
	return nil
}

func (s *JSONStore) readAllLocked() (map[string]profile.Profile, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return make(map[string]profile.Profile), nil
		}
		return nil, fmt.Errorf("read %s: %w", s.path, err)
	}
	if len(data) == 0 {
		return make(map[string]profile.Profile), nil
	}

	var all map[string]profile.Profile
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("unmarshal %s: %w", s.path, err)
	}
	if all == nil {
		all = make(map[string]profile.Profile)
	}
	return all, nil
}

func (s *JSONStore) writeAllLocked(all map[string]profile.Profile) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}

	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal profiles: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".tmp-profiles-*.json")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	cleanup = false
	return nil
}
