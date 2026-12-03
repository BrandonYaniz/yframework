# Evidence and independent verification protocol

The controller uses `.codex/STATE/verified-tasks-v2.json`. Empty means no accepted task, regardless of historical notes. Only controller acceptance writes this ledger. For each task it commits code/docs/evidence first, then commits the verified ledger referencing that real commit. A human may need to repair state after an interrupted two-commit operation; do not silently infer acceptance. `completed.md` is historical and is not an eligibility input. Keep old history, except redact exposed secrets. Use `python3 scripts/yf_devloop.py status` for progress.

## Exact task evidence

For task NNN write `.codex/STATE/evidence/NNN.json` as UTF-8 JSON with this structure (illustrative placeholder IDs, paths and test names must be replaced by actual evidence):

```json
{
  "task": "006",
  "summary": "Implemented strict typed TOML and documented defaults",
  "requirements": [
    {
      "id": "reject-unknown-keys",
      "source": ".codex/TASKS/006_typed-toml-configuration-parser.md#Original settled task detail; docs/architecture/03_SERVICES_CONFIGURATION.md#<actual heading>",
      "requirement": "Reject unknown keys",
      "implementation": ["config/config.go", "config/config_test.go"],
      "proof": "test",
      "tests": ["github.com/BrandonYaniz/yframework/config::TestRejectUnknownTOMLKeys"],
      "assertion": "The parser returns the documented error on an unknown key and does not produce an active config. A valid file parses."
    }
  ],
  "race": false,
  "fuzz": [],
  "decisions": [],
  "blockers": [],
  "followups": []
}
```

For every distinct requirement in task + authoritative sections, add a case. `id` unique in task. `proof` is `test` or `inspection`. A test case names one or more package-qualified Go tests and concrete assertions, including negative/failure cases. An inspection-only case may be used for documentation, module boundaries, API inventory, query plans, performance review artifacts, platform/release evidence, or other requirements that legitimately cannot be represented as a Go test; it must include specific repo-relative existing implementation/evidence files and an assertion that identifies verifiable artifacts. No behavioral requirement may be downgraded to inspection to avoid testing. If an item cannot be verified, put it in `blockers` and stop. Use actual source paths/headings. Evidence must not include secrets, full raw logs, unverifiable hashes, or invented counts. Use docs, test fixtures, and redacted operational evidence to substantiate non-test cases.

Gate tasks (008, 018, 026, 055, 108, 152, 216, 289, 341, 418, 494, 576, 692, 771, 881) must include EVERY case ID listed in `.codex/CONTINUATION/GATES.json` in addition to the task and full architecture requirements. Every earlier gate case is reconciled again when reviewing cumulative regression and release readiness. Gate evidence must cite underlying task and test evidence, not just generic text. Most gate cases are behavioral and require tests. `GATES.json` is a minimum coverage index, not an exhaustive replacement for development docs. Release milestone includes documented fuzz targets in `fuzz`: array of objects `{ "package": "github.com/BrandonYaniz/yframework/...", "target": "FuzzActualName", "seconds": 30 }`. Each target must exist and execute; controller bounds seconds to 1–600. Full architecture may require longer runs; add actual redacted evidence for them. Set `race` true for concurrency-sensitive tasks. Gates automatically run race suite.

## What the controller independently checks

- Task graph has all 881 IDs; source milestone and dependency graph valid; previous milestone gates and required dependencies are verified.
- Current evidence names this task, cites concrete nonempty files, contains no blockers, has real tests for behavioral cases, and covers fixed milestone case IDs. Evidence still needs source review; string presence cannot prove semantic correctness.
- `gofmt -l`, `go list ./...` (nonempty, no discovery failure), `go build ./...`, `go vet ./...`, `go test -count=1 -json -p 1 ./...`, and `staticcheck ./...` succeed. Controller requires named test `run` and `pass`, no `fail`/`skip`, matching package; rejects package failures. At gates runs `go test -race -count=1 -json -p 1 ./...` with the same required test cases. Fuzz targets execute in actual Go toolchain. Any missing tool, environment, or test is a blocker. Optional tests may skip only if explicitly outside scope, reviewed, and do not satisfy required evidence; gate review checks skipped output. Test reports never become claimed proof solely on name matching.
- Require explicit test DB environment for all invocations because the existing tree already contains SQL tests. `YFRAMEWORK_REQUIRE_INTEGRATION=1` is set for Tasks 009–881; M1 uses `0`. The controller removes application DB environment settings and maps only the disposable test account into legacy test environment names. Integration tests must connect to the test-only DB and assert effects. Tests must reject main/production DB names before any mutation. In ordinary Go tests, use environment/test helpers consistently (implement during Tasks 009–018), use isolated fixtures, and assert real database/server type/capabilities. `-p 1` avoids overlapping packages sharing a disposable schema, not a substitute for testing concurrency within a test. Foundation-specific tests must not require MariaDB, but the full-tree regression suite includes legacy SQL packages. No implicit production credential fallback. The isolation guarantee depends on a genuinely restricted account and review of legacy tests; environment aliases alone are not a sandbox.
- Controller records summaries, not raw test output in Git. Raw output stays restricted under `.localc/yf-devloop/` and is not an acceptable place for leaking secrets either; never print DSNs or secrets from tests. Controller redacts known environment secret values in saved command output; arbitrary secret discovery requires maintainer review.
- Independent review is a fresh OpenCode session with the same local model; it reads the original task, acceptance criteria, diff, prior contracts, tests, and controller report. Review must check assertions, negative paths, actual DB effects, no no-ops, no scope creep, no unreviewed architecture changes, no security/log leaks, and gate coverage. It can reject; controller stops or retries the same task. This is useful cross-checking, not expert independent security certification.

## Regression and invalidation

Evidence acceptance refers to a real ancestor implementation commit and immutable evidence digest. The controller refuses modified task specs, milestone/architecture inputs, or evidence files for accepted tasks. Full regression tests run on each task, including named tests required by all previous accepted tasks. A committed change outside the ledger workflow triggers reconciliation before further acceptance. If source contracts change, a maintainer can explicitly invalidate all acceptances, preserving history. If a later correction invalidates an accepted contract, stop, record the source conflict and required revalidation, and have the maintainer invalidate the affected task and transitive successors via `invalidate` before continuing. Do not alter the verified ledger manually. Accepted code may evolve within its contract; a ledger is not a permanent security guarantee.

## Completion and blockers

For no-progress/failed checks, retain changes; never reset or clean. On genuine unresolved architecture, add a concise non-secret entry to `.codex/STATE/open-decisions.md`, cite exact source sections, and offer alternatives. For environment issues, report missing tool, dependency, or safe test DB. For all tasks, status is incomplete until acceptance commit. The controller does not tag/release or claim human signoff.
