# Work log

Record the decisions that shaped your solution, and why you made them. Pick real choices you had to weigh, not every small step. Judges and reviewers read this alongside your code, demo and agent files.

Keep it short: a few lines per field is enough. Don't put your name or other personal details in this file.

## Linking decisions to your git history

Every decision must be traceable in your commits. Follow these three rules:

1. **Give each decision an ID**: `D1`, `D2`, `D3`, and so on, in the order you make them.
2. **Log it when you make it.** Add the entry to this file in the same commit as the first code that carries the decision out, or in an earlier commit. Don't write the log at the end.
3. **Tag every commit that carries the decision out** with a trailer on the last line of the commit message:

   ```
   Add retry wrapper for outbound HTTP calls

   Decision: D4
   ```

   A commit that carries out more than one decision gets one trailer line per decision.

Don't squash, rebase or force-push your history, because that removes the link between this log and your code.

Check your links before you submit:

```
git log --grep="Decision: D4" --oneline
git log --oneline -- .worklog/README.md
```

The first command should list the commits for that decision. The second should show this file growing over the five days, not appearing in one commit at the end.

## About your build

| | |
|---|---|
| Stack you built in | |
| Interface (API, CLI, UI, other) | |
| Coding agent(s) and model(s) | |
| LLM used in the agent feature | |
| Extensions built, if any | |

## Decisions

Copy the block below once per decision.

### D1. Title of the decision

- **When:** day 1, 2, 3, 4 or 5
- **Area:** for example architecture, data, testing, tooling, interface, agent setup
- **Context:** what problem or question you faced
- **Options considered:** the alternatives you weighed, at least two
- **Choice:** what you went with
- **Why:** the reasons, including trade-offs you accepted
- **Agent's role:** what you asked your coding agent to do here, and where you steered, corrected or overruled it
- **Commits:** short hashes of the commits tagged `Decision: D1`, filled in as you go
- **Looking back:** would you decide the same way? What would you change with more time?

---

### Decisions

### D1. Standard library only, with a fixed project layout and agent rules file

- **When:** day 1
- **Area:** architecture
- **Context:** I'm new to Go and the code is judged on how idiomatic it is. The agent could pull in a web framework or an ORM by default, and I wouldn't yet be able to tell whether that was idiomatic.
- **Options considered:** a framework such as chi or gin plus an ORM; the standard library (`net/http` with Go 1.22 method routing, `database/sql` or a JSON file) with an `internal/` package layout.
- **Choice:** standard library only, `internal/` packages per capability, and an `AGENTS.md` that encodes the rules so the agent follows them from the first prompt.
- **Why:** fewer dependencies means less I can't debug in an unfamiliar language, and the agent's output is easier to review. Trade-off: more routing and JSON boilerplate to write by hand.
- **Agent's role:** I wrote the rules file and gave the agent the layout and the "no framework, no feature code yet" constraint for setup.
- **Commits:** abbd93b 
- **Looking back:** 

### D2. JSON-file store behind a small Store interface

- **When:** day 2
- **Area:** data
- **Context:** profiles need to persist between runs, and I want the least setup and the fewest dependencies.
- **Options considered:** SQLite (via database/sql and a driver); a JSON file with atomic writes.
- **Choice:** JSON file behind a `Store` interface defined in the consuming package.
- **Why:** no driver or cgo to debug in an unfamiliar stack, and it is easy to inspect. Trade-off: it doesn't scale and the whole file is rewritten on each save, which is fine for a demo.
- **Agent's role:**
- **Commits:** 429bdc4
- **Looking back:** 

### D3. Gap analysis counts implied skills and supports per-profile target edits

- **When:** day 2
- **Area:** planner
- **Context:** skills.json is a parent/child forest, so listing Pandas should not leave a Python gap. Users must also add or remove targets.
- **Options considered:** exact ID match only; treat a known child as covering its parent, plus Added/Removed lists per profile.
- **Choice:** Match are handle by IDs.
- **Why:** fewer false gaps. Trade-off: parent skills inferred from children carry no real level.
- **Agent's role:** The agent decided how implied skills and fixed some aliases.
- **Commits:** 438172a, e94895c
- **Looking back:** 

### D4. Separate overlay file for lessons, aliases and skip rules, loaded strictly

- **When:** day 3
- **Area:** data
- **Context:** skills.json has no lessons, no aliases and no equivalence between technologies, and it belongs to the organizers, so I can't extend it. 
- **Options considered:** put lessons inside the skill graph; keep a separate overlay file keyed by skill ID, decoded leniently; the same overlay decoded strictly and validated against the graph at load.
- **Choice:** a separate embedded overlay, decoded with `DisallowUnknownFields`, validated against the graph (unknown skill IDs, duplicate lesson IDs, missing or cyclic `requires`, bad levels or minutes), and exposed read-only through accessors that return copies.
- **Why:** the taxonomy stays untouched and the lesson content is mine. A typo in a skip rule fails at startup instead of silently disabling it. Trade-off: two files to keep consistent, and stricter loading means a content mistake stops the service from starting.
- **Agent's role:** I wrote the seed lessons and the prompt with the schema and the rejection rules. The agent found that my spec was impossible in Go, since a struct can't have both a field and a method named `Aliases`, and proposed unexported fields with accessors, which I accepted. 
- **Commits:** ae7e183
- **Looking back:**

### D5. Skip or shrink lessons by level, sized for 20-minute steps

- **When:** day 4
- **Area:** planner
- **Context:** the path must fit a short daily slot and respect what the person already knows.
- **Options considered:** fixed-size steps with no skipping; skip lessons entirely when a related skill is known; skip or shrink by level, then split and merge to a 20-minute size.
- **Choice:** gaps become lessons, `skip_if` rules skip or shrink them by level (a child skill's level counts for its ancestors), then a deterministic topological sort (ties broken by original order), then split above 20 minutes and merge below 8.
- **Why:** shrinking is more honest than skipping for concepts that map only partly, and a deterministic order makes tests and the demo repeatable. Trade-off: skip rules are hand-written, and skills without lessons get a generic fallback step.
- **Agent's role:** I specified the pipeline and the thresholds. The agent chose the tie-break rule and the ancestor level propagation, which I accepted.
- **Commits:** d54d062
- **Looking back:** 

### D6. Replan by inserting a review step, with an injected clock

- **When:** day 4
- **Area:** planner
- **Context:** after a missed day the path should help the person restart, not show a growing backlog.
- **Options considered:** shift the whole schedule and show overdue steps; insert one short review step for the last completed lesson and push the rest back; regenerate the path from scratch each time.
- **Choice:** persist the plan state with the profile; on replan, rebuild only if the goal or targets changed (keeping completed steps done), and insert a review step of 8 minutes or less after a missed calendar day. Time comes from a `Clock` interface.
- **Why:** no backlog message, and deterministic tests with a fake clock instead of `time.Now`. Trade-off: progress is stored inside the profile file, and "missed day" depends on a time zone *(say which one you chose)*.
- **Agent's role:** I specified the rules and the injected clock. The agent chose how to store plan state and added a `PlanState` to the profile.
- **Commits:** d828336
- **Looking back:** 

### D7. Validate LLM output against the graph and fall back

- **When:** day 4
- **Area:** agent setup
- **Context:** the LLM maps a free-text goal to skill IDs and writes step explanations, and it can fail, time out, or return IDs that don't exist.
- **Options considered:** trust the model output; validate every ID against skills.json and fall back to keyword matching (aliases and the goals table); fall back only on hard errors.
- **Choice:** a `FallbackAdvisor` wrapping an LLM advisor and a keyword advisor. The LLM call has a per-call timeout and at most 2 retries with backoff and jitter on 429, 5xx and timeouts. Returned IDs are validated, unknown ones dropped, and if none remain the keyword result is used. Responses carry `source`. Explanations are optional and omitted on failure.
- **Why:** the service must work when the LLM doesn't, and a hallucinated ID must never reach gap analysis. Trade-off: the fallback only understands aliases and the goals I wrote, so it is less flexible.
- **Agent's role:** I specified the interface, retry policy, validation and the failure cases to test. The agent noticed nothing to correct here, and wrote the client, the keyword advisor and 9 httptest subtests. 
- **Commits:** c42a638
- **Looking back:** 

## Anything else

Optional: known limitations, shortcuts you took because of the five-day window, or what you'd build next.
