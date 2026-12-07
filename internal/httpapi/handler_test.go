package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pathfinder/internal/httpapi"
	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
)

type fakeProfileService struct {
	profiles map[string]profile.Profile
	getErr   error
	saveErr  error
}

func newFakeProfileService() *fakeProfileService {
	return &fakeProfileService{
		profiles: make(map[string]profile.Profile),
	}
}

func (f *fakeProfileService) Get(_ context.Context, id string) (profile.Profile, error) {
	if f.getErr != nil {
		return profile.Profile{}, f.getErr
	}
	p, ok := f.profiles[id]
	if !ok {
		return profile.Profile{}, profile.ErrNotFound
	}
	return p, nil
}

func (f *fakeProfileService) Save(_ context.Context, p profile.Profile) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	if strings.TrimSpace(p.ID) == "" {
		return errors.Join(profile.ErrValidation, errors.New("profile id is required"))
	}
	f.profiles[p.ID] = p
	return nil
}

func TestProfileHandlers(t *testing.T) {
	seed := profile.Profile{
		ID:   "dev-1",
		Goal: "Learn Go",
		Skills: []profile.SkillEntry{
			{SkillID: skills.ID(7), Level: profile.LevelComfortable, Years: 3},
		},
	}

	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		setup      func(*fakeProfileService)
		wantStatus int
		wantErr    bool
		checkBody  func(*testing.T, []byte)
	}{
		{
			name:   "POST /profiles creates profile",
			method: http.MethodPost,
			path:   "/profiles",
			body:   `{"id":"dev-2","goal":"Learn Rust","skills":[{"skill_id":7,"level":"used","years":1}]}`,
			checkBody: func(t *testing.T, b []byte) {
				var got profile.Profile
				if err := json.Unmarshal(b, &got); err != nil {
					t.Fatalf("unmarshal response: %v", err)
				}
				if got.ID != "dev-2" || got.Goal != "Learn Rust" {
					t.Errorf("got profile %+v", got)
				}
			},
			wantStatus: http.StatusCreated,
		},
		{
			name:       "POST /profiles invalid JSON returns 400",
			method:     http.MethodPost,
			path:       "/profiles",
			body:       `{bad json`,
			wantStatus: http.StatusBadRequest,
			wantErr:    true,
		},
		{
			name:   "POST /profiles validation error returns 400",
			method: http.MethodPost,
			path:   "/profiles",
			body:   `{"id":"","goal":"Learn Go"}`,
			setup: func(f *fakeProfileService) {
				f.saveErr = profile.ErrValidation
			},
			wantStatus: http.StatusBadRequest,
			wantErr:    true,
		},
		{
			name:       "POST /profiles oversized body returns 413",
			method:     http.MethodPost,
			path:       "/profiles",
			body:       `{"id":"` + strings.Repeat("a", 1<<20+100) + `"}`,
			wantStatus: http.StatusRequestEntityTooLarge,
			wantErr:    true,
		},
		{
			name:   "GET /profiles/{id} returns profile",
			method: http.MethodGet,
			path:   "/profiles/dev-1",
			setup: func(f *fakeProfileService) {
				f.profiles[seed.ID] = seed
			},
			wantStatus: http.StatusOK,
			checkBody: func(t *testing.T, b []byte) {
				var got profile.Profile
				if err := json.Unmarshal(b, &got); err != nil {
					t.Fatalf("unmarshal response: %v", err)
				}
				if got.ID != seed.ID || got.Goal != seed.Goal {
					t.Errorf("got %+v, want %+v", got, seed)
				}
			},
		},
		{
			name:       "GET /profiles/{id} missing returns 404",
			method:     http.MethodGet,
			path:       "/profiles/unknown",
			wantStatus: http.StatusNotFound,
			wantErr:    true,
		},
		{
			name:   "GET /profiles/{id} internal error returns 500",
			method: http.MethodGet,
			path:   "/profiles/dev-1",
			setup: func(f *fakeProfileService) {
				f.getErr = errors.New("disk failure")
			},
			wantStatus: http.StatusInternalServerError,
			wantErr:    true,
		},
		{
			name:   "PUT /profiles/{id}/skills updates skills",
			method: http.MethodPut,
			path:   "/profiles/dev-1/skills",
			body:   `{"skills":[{"skill_id":75,"level":"expert","years":4}]}`,
			setup: func(f *fakeProfileService) {
				f.profiles[seed.ID] = seed
			},
			wantStatus: http.StatusOK,
			checkBody: func(t *testing.T, b []byte) {
				var got profile.Profile
				if err := json.Unmarshal(b, &got); err != nil {
					t.Fatalf("unmarshal response: %v", err)
				}
				if len(got.Skills) != 1 || got.Skills[0].SkillID != skills.ID(75) || got.Skills[0].Level != profile.LevelExpert {
					t.Errorf("unexpected updated skills: %+v", got.Skills)
				}
			},
		},
		{
			name:       "PUT /profiles/{id}/skills missing profile returns 404",
			method:     http.MethodPut,
			path:       "/profiles/missing/skills",
			body:       `{"skills":[]}`,
			wantStatus: http.StatusNotFound,
			wantErr:    true,
		},
		{
			name:   "PUT /profiles/{id}/skills validation error returns 400",
			method: http.MethodPut,
			path:   "/profiles/dev-1/skills",
			body:   `{"skills":[{"skill_id":999,"level":"bad","years":-1}]}`,
			setup: func(f *fakeProfileService) {
				f.profiles[seed.ID] = seed
				f.saveErr = profile.ErrValidation
			},
			wantStatus: http.StatusBadRequest,
			wantErr:    true,
		},
		{
			name:       "unsupported method returns 405",
			method:     http.MethodDelete,
			path:       "/profiles/dev-1",
			wantStatus: http.StatusMethodNotAllowed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := newFakeProfileService()
			if tc.setup != nil {
				tc.setup(svc)
			}
			h := httpapi.NewHandler(svc)

			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantErr {
				var errResp struct {
					Error string `json:"error"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
					t.Fatalf("unmarshal error response: %v (body=%s)", err, rec.Body.String())
				}
				if errResp.Error == "" {
					t.Errorf("expected non-empty error field in %s", rec.Body.String())
				}
			}
			if tc.checkBody != nil {
				tc.checkBody(t, rec.Body.Bytes())
			}
		})
	}
}
