# Project rules

## Product
Go service: developer skill profile + goal -> gap analysis -> 20-minute
learning path -> progress check/replan -> LLM agent feature.
Base skills come from skills.json (embedded with go:embed).

## Go style (judged on idiomatic Go)
- Go 1.22+, standard library net/http with method routing. No web framework, no ORM.
- gofmt, go vet and staticcheck must pass before you say a task is done.
- context.Context first parameter; return errors, never panic; wrap with %w.
- Small interfaces defined where they are used; accept interfaces, return structs.
- Table-driven tests with t.Run; httptest for handlers and the fake LLM server.
- internal/ packages, no global state, doc comments on exported names.
- Explain Go-specific choices (pointers vs values, error wrapping) in short comments.

## Agent feature rules
- Advisor interface with a real LLM implementation and a deterministic fallback.
- Every LLM call: context.WithTimeout, bounded retry with backoff.
- Validate LLM output against skills.json; drop unknown IDs; fall back if none remain.
- Responses include "source": "llm" or "fallback".

## Secrets
- API keys only from environment variables. Never write keys to files, logs,
  stored data or the work log. Never read or print .env. Add .env to .gitignore.
- Never log full LLM request or response bodies.

## Workflow
- Make small commits. Do not squash, rebase or force-push.
- Add a "Decision: Dn" trailer to commits that carry out a logged decision.
- Do not edit .worklog/README.md; I write the log myself.