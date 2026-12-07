package advisor_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"pathfinder/internal/advisor"
	"pathfinder/internal/planner"
	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
)

func loadGraphAndOverlay(t *testing.T) (*skills.Graph, *planner.Overlay) {
	t.Helper()
	g, err := skills.Load()
	if err != nil {
		t.Fatalf("skills.Load() unexpected error: %v", err)
	}
	o, err := planner.LoadOverlay(g)
	if err != nil {
		t.Fatalf("planner.LoadOverlay() unexpected error: %v", err)
	}
	return g, o
}

func writeChatJSON(w http.ResponseWriter, content string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []map[string]any{
			{"message": map[string]string{"role": "assistant", "content": content}},
		},
	})
}

func TestFallbackAdvisorInterpretGoal(t *testing.T) {
	g, o := loadGraphAndOverlay(t)
	kw := advisor.NewKeywordAdvisor(g, o)

	tests := []struct {
		name         string
		apiKey       string
		timeout      time.Duration
		goalText     string
		handler      func(*atomic.Int32) http.HandlerFunc
		wantSource   string
		wantTargets  []skills.ID
		wantCallsMin int32
		wantCallsMax int32
	}{
		{
			name:     "success",
			apiKey:   "test-key",
			timeout:  200 * time.Millisecond,
			goalText: "Learn Go backend",
			handler: func(_ *atomic.Int32) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					writeChatJSON(w, `{"targets": [52]}`)
				}
			},
			wantSource:   advisor.SourceLLM,
			wantTargets:  []skills.ID{52},
			wantCallsMin: 1,
			wantCallsMax: 1,
		},
		{
			name:     "500s then success",
			apiKey:   "test-key",
			timeout:  200 * time.Millisecond,
			goalText: "Learn Go backend",
			handler: func(calls *atomic.Int32) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					n := calls.Add(1)
					if n < 3 {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					writeChatJSON(w, `{"targets": [52]}`)
				}
			},
			wantSource:   advisor.SourceLLM,
			wantTargets:  []skills.ID{52},
			wantCallsMin: 3,
			wantCallsMax: 3,
		},
		{
			name:     "timeout falls back after retries",
			apiKey:   "test-key",
			timeout:  20 * time.Millisecond,
			goalText: "go-backend",
			handler: func(_ *atomic.Int32) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					time.Sleep(80 * time.Millisecond)
					writeChatJSON(w, `{"targets": [52]}`)
				}
			},
			wantSource:   advisor.SourceFallback,
			wantTargets:  []skills.ID{52},
			wantCallsMin: 3,
			wantCallsMax: 3,
		},
		{
			name:     "malformed JSON falls back without retry",
			apiKey:   "test-key",
			timeout:  200 * time.Millisecond,
			goalText: "learn py",
			handler: func(_ *atomic.Int32) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					writeChatJSON(w, `{not valid json`)
				}
			},
			wantSource:   advisor.SourceFallback,
			wantTargets:  []skills.ID{75},
			wantCallsMin: 1,
			wantCallsMax: 1,
		},
		{
			name:     "hallucinated IDs dropped while keeping valid IDs",
			apiKey:   "test-key",
			timeout:  200 * time.Millisecond,
			goalText: "Learn Go",
			handler: func(_ *atomic.Int32) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					writeChatJSON(w, `{"targets": [999999, 52, 52, 888888]}`)
				}
			},
			wantSource:   advisor.SourceLLM,
			wantTargets:  []skills.ID{52},
			wantCallsMin: 1,
			wantCallsMax: 1,
		},
		{
			name:     "all hallucinated IDs falls back",
			apiKey:   "test-key",
			timeout:  200 * time.Millisecond,
			goalText: "sql",
			handler: func(_ *atomic.Int32) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					writeChatJSON(w, `{"targets": [999999]}`)
				}
			},
			wantSource:   advisor.SourceFallback,
			wantTargets:  []skills.ID{92},
			wantCallsMin: 1,
			wantCallsMax: 1,
		},
		{
			name:     "empty key skips LLM and uses fallback",
			apiKey:   "",
			timeout:  200 * time.Millisecond,
			goalText: "go-backend",
			handler: func(_ *atomic.Int32) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					t.Error("expected no HTTP calls when API key is empty")
					w.WriteHeader(http.StatusInternalServerError)
				}
			},
			wantSource:   advisor.SourceFallback,
			wantTargets:  []skills.ID{52},
			wantCallsMin: 0,
			wantCallsMax: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			inner := tc.handler(&calls)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.name != "500s then success" {
					calls.Add(1)
				}
				inner(w, r)
			}))
			defer srv.Close()

			cfg := advisor.Config{
				APIKey:      tc.apiKey,
				BaseURL:     srv.URL,
				Model:       "test-model",
				Timeout:     tc.timeout,
				BaseBackoff: 1 * time.Millisecond,
			}
			llm := advisor.NewLLMAdvisor(cfg, g)
			fb := advisor.NewFallbackAdvisor(llm, kw)

			res, err := fb.InterpretGoal(context.Background(), tc.goalText)
			if err != nil {
				t.Fatalf("InterpretGoal() unexpected error: %v", err)
			}
			if res.Source != tc.wantSource {
				t.Errorf("Source = %q, want %q", res.Source, tc.wantSource)
			}
			if !slices.Equal(res.Targets, tc.wantTargets) {
				t.Errorf("Targets = %v, want %v", res.Targets, tc.wantTargets)
			}
			gotCalls := calls.Load()
			if gotCalls < tc.wantCallsMin || gotCalls > tc.wantCallsMax {
				t.Errorf("HTTP calls = %d, want between %d and %d", gotCalls, tc.wantCallsMin, tc.wantCallsMax)
			}
		})
	}
}

func TestExplainSteps(t *testing.T) {
	g, o := loadGraphAndOverlay(t)
	kw := advisor.NewKeywordAdvisor(g, o)
	steps := []planner.Step{{ID: "go-types", SkillID: 52, Title: "Types", Minutes: 20}}
	prof := profile.Profile{ID: "dev-1", Goal: "go-backend"}

	t.Run("returns explanations on success", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeChatJSON(w, `{"explanations": {"go-types": "Helps you model data safely in Go."}}`)
		}))
		defer srv.Close()

		llm := advisor.NewLLMAdvisor(advisor.Config{
			APIKey:      "test-key",
			BaseURL:     srv.URL,
			Model:       "test-model",
			Timeout:     200 * time.Millisecond,
			BaseBackoff: 1 * time.Millisecond,
		}, g)
		fb := advisor.NewFallbackAdvisor(llm, kw)

		got := fb.ExplainSteps(context.Background(), steps, prof)
		if got["go-types"] == "" {
			t.Fatalf("expected non-empty explanation, got %v", got)
		}
	})

	t.Run("omits explanations on failure", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
		}))
		defer srv.Close()

		llm := advisor.NewLLMAdvisor(advisor.Config{
			APIKey:      "test-key",
			BaseURL:     srv.URL,
			Model:       "test-model",
			Timeout:     200 * time.Millisecond,
			BaseBackoff: 1 * time.Millisecond,
		}, g)
		fb := advisor.NewFallbackAdvisor(llm, kw)

		got := fb.ExplainSteps(context.Background(), steps, prof)
		if got != nil {
			t.Fatalf("expected nil explanations on error, got %v", got)
		}
	})
}
