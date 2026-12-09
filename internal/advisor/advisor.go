package advisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"pathfinder/internal/gap"
	"pathfinder/internal/planner"
	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
)

const (
	// SourceLLM indicates the result came from the configured LLM provider.
	SourceLLM = "llm"
	// SourceFallback indicates the result came from the deterministic keyword fallback.
	SourceFallback = "fallback"

	defaultTimeout     = 60 * time.Second
	defaultBaseBackoff = 100 * time.Millisecond
	maxRetries         = 3
	maxResponseBytes   = 5 << 20 // 1 MiB
)

// ErrMissingAPIKey is returned when no LLM API key is configured.
var ErrMissingAPIKey = errors.New("missing LLM_API_KEY")

// Result holds interpreted target skill IDs and which source produced them.
type Result struct {
	Targets []skills.ID `json:"targets"`
	Source  string      `json:"source"`
}

// Advisor interprets free-text learning goals into skill IDs.
type Advisor interface {
	InterpretGoal(ctx context.Context, text string) (Result, error)
}

// StepExplainer generates optional one-sentence explanations for learning steps.
type StepExplainer interface {
	ExplainSteps(ctx context.Context, steps []planner.Step, p profile.Profile) (map[string]string, error)
}

// Config configures the LLM HTTP client.
type Config struct {
	APIKey      string
	BaseURL     string
	Model       string
	Timeout     time.Duration
	BaseBackoff time.Duration
	HTTPClient  *http.Client
}

// NewConfigFromEnv reads LLM_API_KEY, LLM_BASE_URL, and LLM_MODEL from the environment.
func NewConfigFromEnv() Config {
	return Config{
		APIKey:      strings.TrimSpace(os.Getenv("LLM_API_KEY")),
		BaseURL:     strings.TrimSpace(os.Getenv("LLM_BASE_URL")),
		Model:       strings.TrimSpace(os.Getenv("LLM_MODEL")),
		Timeout:     defaultTimeout,
		BaseBackoff: defaultBaseBackoff,
	}
}

// LLMAdvisor calls an OpenAI-compatible chat completions endpoint using net/http.
// Never logs request/response bodies or API keys.
type LLMAdvisor struct {
	cfg    Config
	graph  *skills.Graph
	client *http.Client
	catalog string
}

// NewLLMAdvisor constructs an LLMAdvisor validated against graph.
func NewLLMAdvisor(cfg Config, graph *skills.Graph) *LLMAdvisor {
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = defaultBaseBackoff
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	return &LLMAdvisor{
		cfg:    cfg,
		graph:  graph,
		client: client,
		catalog: buildCatalog(graph),
	}
}

// HasKey reports whether an API key is configured.
func (a *LLMAdvisor) HasKey() bool {
	return strings.TrimSpace(a.cfg.APIKey) != ""
}

// InterpretGoal asks the LLM to map a free-text goal to known skill IDs as strict JSON.
func (a *LLMAdvisor) InterpretGoal(ctx context.Context, text string) (Result, error) {
	if !a.HasKey() {
		return Result{}, ErrMissingAPIKey
	}
	if a.graph == nil {
		return Result{}, errors.New("llm advisor: skill graph is nil")
	}
	if strings.TrimSpace(a.cfg.BaseURL) == "" {
		return Result{}, errors.New("llm advisor: missing LLM_BASE_URL")
	}


	prompt := fmt.Sprintf(
		"You map a developer's learning goal to skills from a fixed catalog.\n"+
			"Rules:\n"+
			"- Use ONLY IDs that appear in the catalog below. Never invent IDs.\n"+
			"- Return the skills the developer must have to reach the goal (usually 2 to 6).\n"+
			"- If nothing in the catalog fits, return an empty list.\n"+
			"- Return ONLY strict JSON: {\"targets\": [<ids>]}\n\n"+
			"Catalog (id: name):\n%s\n"+
			"Goal: %s",
		a.catalog, strings.TrimSpace(text),
	)

	content, err := a.callWithRetry(ctx, prompt)
	if err != nil {
		return Result{}, fmt.Errorf("llm interpret goal: %w", err)
	}

	var parsed struct {
		Targets []skills.ID `json:"targets"`
	}
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		return Result{}, fmt.Errorf("llm interpret goal json: %w", err)
	}

	valid := filterValidTargets(a.graph, parsed.Targets)
	if len(valid) == 0 {
		return Result{}, errors.New("llm interpret goal: no valid skill IDs returned")
	}

	return Result{
		Targets: valid,
		Source:  SourceLLM,
	}, nil
}

// ExplainSteps requests a one-sentence explanation for each step from the LLM.
func (a *LLMAdvisor) ExplainSteps(ctx context.Context, steps []planner.Step, p profile.Profile) (map[string]string, error) {
	if !a.HasKey() {
		return nil, ErrMissingAPIKey
	}
	if len(steps) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(a.cfg.BaseURL) == "" {
		return nil, errors.New("llm advisor: missing LLM_BASE_URL")
	}

	var sb strings.Builder
	sb.WriteString("For each learning step below, write one concise sentence explaining why it matters for the developer's goal. ")
	sb.WriteString("Return ONLY strict JSON of the form {\"explanations\": {\"<step_id>\": \"<one sentence>\"}}.\n")
	sb.WriteString("Goal: ")
	sb.WriteString(p.Goal)
	sb.WriteString("\nSteps:\n")
	for _, s := range steps {
		sb.WriteString(fmt.Sprintf("- %s: %s (%d min)\n", s.ID, s.Title, s.Minutes))
	}

	content, err := a.callWithRetry(ctx, sb.String())
	if err != nil {
		return nil, fmt.Errorf("llm explain steps: %w", err)
	}

	var parsed struct {
		Explanations map[string]string `json:"explanations"`
	}
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		return nil, fmt.Errorf("llm explain steps json: %w", err)
	}
	return parsed.Explanations, nil
}

type chatRequest struct {
	Model          string         `json:"model"`
	Messages       []chatMessage  `json:"messages"`
	ResponseFormat map[string]any `json:"response_format,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
}

func (a *LLMAdvisor) callWithRetry(ctx context.Context, userPrompt string) (string, error) {
	reqPayload := chatRequest{
		Model: a.cfg.Model,
		Messages: []chatMessage{
			{Role: "system", Content: "You are a strict JSON API. Output valid JSON only."},
			{Role: "user", Content: userPrompt},
		},
		ResponseFormat: map[string]any{"type": "json_object"},
	}
	bodyBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return "", fmt.Errorf("marshal llm request: %w", err)
	}

	endpoint := strings.TrimRight(a.cfg.BaseURL, "/") + "/chat/completions"

	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			if err := sleepBackoff(ctx, a.cfg.BaseBackoff, attempt); err != nil {
				return "", fmt.Errorf("backoff interrupted: %w", err)
			}
		}

		content, retryable, err := a.doAttempt(ctx, endpoint, bodyBytes)
		if err == nil {
			return content, nil
		}
		lastErr = err
		if !retryable || ctx.Err() != nil {
			break
		}
	}
	return "", lastErr
}

func (a *LLMAdvisor) doAttempt(ctx context.Context, endpoint string, bodyBytes []byte) (string, bool, error) {
	callCtx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", false, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)

	resp, err := a.client.Do(req)
	if err != nil {
		return "", isRetryableNetErr(err), fmt.Errorf("http call: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return "", true, fmt.Errorf("llm status %d", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", false, fmt.Errorf("llm status %d", resp.StatusCode)
	}

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", isRetryableNetErr(err), fmt.Errorf("read response: %w", err)
	}

	var chatResp chatResponse
	if err := json.Unmarshal(respBytes, &chatResp); err != nil {
		return "", false, fmt.Errorf("decode chat response: %w", err)
	}
	if len(chatResp.Choices) == 0 {
		return "", false, errors.New("empty choices in llm response")
	}
	return chatResp.Choices[0].Message.Content, false, nil
}

func isRetryableNetErr(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func sleepBackoff(ctx context.Context, base time.Duration, attempt int) error {
	backoff := base << (attempt - 1)
	jitter := time.Duration(rand.Int64N(int64(backoff/2) + 1))
	timer := time.NewTimer(backoff + jitter)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func filterValidTargets(g *skills.Graph, raw []skills.ID) []skills.ID {
	out := make([]skills.ID, 0, len(raw))
	seen := make(map[skills.ID]bool, len(raw))
	for _, id := range raw {
		if seen[id] {
			continue
		}
		if _, ok := g.Skill(id); ok {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// KeywordAdvisor deterministically resolves free-text goals using the skill
// graph, overlay aliases, and overlay goals table.
type KeywordAdvisor struct {
	graph   *skills.Graph
	overlay *planner.Overlay
}

// NewKeywordAdvisor constructs a deterministic KeywordAdvisor.
func NewKeywordAdvisor(g *skills.Graph, overlay *planner.Overlay) *KeywordAdvisor {
	return &KeywordAdvisor{
		graph:   g,
		overlay: overlay,
	}
}

// InterpretGoal matches text against overlay goals, overlay aliases, and skill graph names.
func (k *KeywordAdvisor) InterpretGoal(ctx context.Context, text string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, fmt.Errorf("keyword advisor: %w", err)
	}
	if k.graph == nil {
		return Result{}, errors.New("keyword advisor: skill graph is nil")
	}

	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return Result{Targets: []skills.ID{}, Source: SourceFallback}, nil
	}

	var targets []skills.ID
	seen := make(map[skills.ID]bool)
	add := func(id skills.ID) {
		if !seen[id] {
			if _, ok := k.graph.Skill(id); ok {
				seen[id] = true
				targets = append(targets, id)
			}
		}
	}

	// 1. Check exact overlay goal key match.
	if k.overlay != nil {
		if goal, ok := k.overlay.Goal(strings.ToLower(trimmed)); ok {
			for _, id := range goal.Targets {
				add(id)
			}
		}
	}

	// 2. Check graph resolution (handles exact names and sentence tokens).
	for _, id := range gap.GoalTargets(k.graph, trimmed) {
		add(id)
	}

	// 3. Check overlay aliases per token.
	if k.overlay != nil {
		aliases := k.overlay.Aliases()
		for _, field := range strings.Fields(trimmed) {
			token := strings.ToLower(strings.Trim(field, ",;:!?()[]{}\"'"))
			if id, ok := aliases[token]; ok {
				add(id)
			}
		}
	}

	if targets == nil {
		targets = []skills.ID{}
	}
	return Result{
		Targets: targets,
		Source:  SourceFallback,
	}, nil
}

// FallbackAdvisor tries the primary LLM advisor and falls back to the
// deterministic KeywordAdvisor on any error or missing API key.
type FallbackAdvisor struct {
	primary  Advisor
	fallback Advisor
}

// NewFallbackAdvisor constructs a FallbackAdvisor wrapping primary and fallback.
func NewFallbackAdvisor(primary, fallback Advisor) *FallbackAdvisor {
	return &FallbackAdvisor{
		primary:  primary,
		fallback: fallback,
	}
}

// InterpretGoal attempts primary first, falling back to fallback on any error.
func (f *FallbackAdvisor) InterpretGoal(ctx context.Context, text string) (Result, error) {
	if f.primary != nil {
		if llm, ok := f.primary.(*LLMAdvisor); !ok || llm.HasKey() {
			res, err := f.primary.InterpretGoal(ctx, text)
			if err == nil && len(res.Targets) > 0 {
				slog.Info("goal: llm ok", "targets", len(res.Targets))
				return res, nil
			}
			slog.Warn("goal: llm failed, using fallback",
				"error", err, "targets", len(res.Targets))
		}
	}
	if f.fallback == nil {
		return Result{}, errors.New("no fallback advisor configured")
	}
	res, err := f.fallback.InterpretGoal(ctx, text)
	if err != nil {
		return Result{}, fmt.Errorf("fallback advisor: %w", err)
	}
	res.Source = SourceFallback
	return res, nil
}

// ExplainSteps delegates to the primary advisor if it implements StepExplainer,
// returning nil on any failure so explanations remain optional.
func (f *FallbackAdvisor) ExplainSteps(ctx context.Context, steps []planner.Step, p profile.Profile) map[string]string {
	explainer, ok := f.primary.(StepExplainer)
	if !ok {
		return nil
	}
	if llm, isLLM := f.primary.(*LLMAdvisor); isLLM && !llm.HasKey() {
		return nil
	}
	explanations, err := explainer.ExplainSteps(ctx, steps, p)
	if err != nil {
		slog.Warn("step explanations unavailable", "error", err)
		return nil
	}
	return explanations
}

// buildCatalog renders the taxonomy as "id: name" lines, adding the parent
// name where there is one so the model sees how skills relate.
func buildCatalog(g *skills.Graph) string {
	if g == nil {
		return ""
	}
	var sb strings.Builder
	for _, s := range g.All() {
		if s.ParentID != nil {
			if p, ok := g.Skill(*s.ParentID); ok {
				fmt.Fprintf(&sb, "%d: %s (part of %s)\n", s.ID, s.Name, p.Name)
				continue
			}
		}
		fmt.Fprintf(&sb, "%d: %s\n", s.ID, s.Name)
	}
	return sb.String()
}