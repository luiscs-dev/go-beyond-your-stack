# Skipstone: skip what you already know.

**Go beyond your stack** — a Go 1.22+ service and embedded web UI that turns a developer's existing skill profile and learning goal into a gap analysis, a personalized 20-minute-chunked learning path, progress tracking with adaptive replanning, and an LLM-backed goal advisor with deterministic fallback.

## What It Does

1. **Skill Profile** (`internal/profile`, `internal/store`): Stores a developer's known skills (`used` | `comfortable` | `expert`, years of experience), free-text goal, and manual target overrides (`Added` / `Removed`) using atomic JSON-file persistence.
2. **Gap Analysis** (`internal/gap`, `internal/skills`): Infers ancestor skills from the embedded `skills.json` taxonomy (e.g., knowing `Pandas` implies `Python`), applies target overrides, and reports missing skills with reasons.
3. **20-Minute Learning Path** (`internal/planner`): Maps gaps to overlay lessons (`equivalents.json`), skips or shrinks lessons when `skip_if` rules match existing skills, topologically orders prerequisites deterministically, splits steps `> 20` minutes, and merges steps `< 8` minutes.
4. **Progress & Replan** (`internal/planner`, `internal/httpapi`): Tracks completed steps, serves the next actionable step, inserts a short review step when a day is missed, and rebuilds the path while preserving completed steps if the goal or targets change.
5. **LLM Advisor + Fallback** (`internal/advisor`): Uses an OpenAI-compatible HTTP endpoint (with per-call timeout, bounded retries on `429`/`5xx`/timeouts, strict JSON parsing, and graph validation) to interpret goals and generate optional one-sentence step explanations, falling back cleanly to `KeywordAdvisor` (`"source": "fallback"`) when `LLM_API_KEY` is missing or any call fails.

## Prerequisites

- **Go 1.22+**
- **staticcheck** (optional, for `make lint`)

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `PATHFINDER_ADDR` | `:8080` | HTTP listen address |
| `PATHFINDER_DATA_PATH` | `data/profiles.json` | Path to JSON profile store |
| `LLM_API_KEY` | *(empty)* | API key for LLM provider; when empty, skips LLM and uses keyword fallback |
| `LLM_BASE_URL` | *(empty)* | OpenAI-compatible base URL (e.g. `https://api.openai.com/v1`) |
| `LLM_MODEL` | *(empty)* | Model name for chat completions |

Never commit `.env` files or real API keys.

## Running Locally

### Without `LLM_API_KEY` (Deterministic Fallback Mode)

```sh
make run
```

Open `http://localhost:8080` in your browser. Goal interpretation uses `KeywordAdvisor` (`"source": "fallback"`), and optional step explanations are omitted.

### With `LLM_API_KEY` (LLM Advisor Enabled)

```sh
export LLM_API_KEY="your-api-key-here"
export LLM_BASE_URL="https://api.openai.com/v1"
export LLM_MODEL="gpt-4o-mini"
make run
```

## Running Tests & Checks

```sh
make fmt
make vet
make lint
go test -race ./...
```

## API Examples (`curl`)

### Create a profile
```sh
curl -s -X POST http://localhost:8080/profiles \
  -H 'Content-Type: application/json' \
  -d '{
    "id": "dev-1",
    "goal": "go-backend",
    "skills": [{"skill_id": 173, "level": "expert", "years": 3}]
  }'
```

### Get a profile & update skills
```sh
curl -s http://localhost:8080/profiles/dev-1

curl -s -X PUT http://localhost:8080/profiles/dev-1/skills \
  -H 'Content-Type: application/json' \
  -d '{"skills": [{"skill_id": 173, "level": "expert", "years": 3}, {"skill_id": 92, "level": "comfortable", "years": 2}]}'
```

### Analyze gaps & adjust targets
```sh
curl -s http://localhost:8080/profiles/dev-1/gaps
curl -s -X POST http://localhost:8080/profiles/dev-1/targets/92
curl -s -X DELETE http://localhost:8080/profiles/dev-1/targets/92
```

### Build learning path, track progress & replan
```sh
curl -s -X POST http://localhost:8080/profiles/dev-1/path
curl -s -X POST http://localhost:8080/steps/go-types/done -H 'Content-Type: application/json' -d '{"profile_id": "dev-1"}'
curl -s http://localhost:8080/profiles/dev-1/next
curl -s -X POST http://localhost:8080/profiles/dev-1/replan
```

### Interpret a free-text goal
```sh
curl -s -X POST http://localhost:8080/goals/interpret \
  -H 'Content-Type: application/json' \
  -d '{"goal": "Learn Go backend"}'
```

## Demo Script

1. **Profile 1 — Data Engineer (`Pandas` expert, `SQL` comfortable):**
   - `POST /profiles` with `id: "data-eng"`, `goal: "go-backend"`, `skills: [{"skill_id": 173, "level": "expert", "years": 3}, {"skill_id": 92, "level": "comfortable", "years": 4}]`.
   - `GET /profiles/data-eng/gaps` -> `Golang` (52) is a gap; `Python` (75) is inferred from `Pandas` (173).
   - `POST /profiles/data-eng/path` -> `go-types` (20m), `go-errors` (shrunk to 10m with `"because you know Python: ..."`), `go-testing` (shrunk to 8m with `"because you know Python: ..."`). Total: **38 minutes**.
2. **Profile 2 — Java Developer (`Java` expert):**
   - `POST /profiles` with `id: "java-dev"`, `goal: "go-backend"`, `skills: [{"skill_id": 56, "level": "expert", "years": 5}]`.
   - `POST /profiles/java-dev/path` -> all 3 steps at **20m each** (total: **60 minutes**), demonstrating how the same goal produces a different path based on existing skills.
3. **Progress & Replan:**
   - Mark `go-types` done (`POST /steps/go-types/done`), check `GET /profiles/data-eng/next` (`go-errors`), and trigger `POST /profiles/data-eng/replan` (after a missed day or goal change).
4. **LLM Failure / Fallback Case:**
   - Start the server with an invalid `LLM_BASE_URL` (e.g. `http://127.0.0.1:1`) and `LLM_API_KEY="dummy-key"`, or with `LLM_API_KEY` unset.
   - Call `POST /goals/interpret` with `{"goal": "go-backend"}` -> returns `{"targets": [52], "source": "fallback"}`, and `POST /profiles/data-eng/path` still succeeds with optional step explanations omitted.
