# Source audit and remaining implementation

## Baseline reviewed

GitHub `BrandonYaniz/yframework`, main `2a3afac8549ae013c612e9dd53182ff08bf83533`, November 20, 2026. Audit performed December 1, 2026. Repository contains 881 numbered task files plus INDEX.md, 15 milestone contracts, five architecture sources, R00–R12 recovery documents, and partial Go packages. Source review only; no local Go/MariaDB execution or private local state was available. Recheck newer local commits before editing.

The historical completion log lists 001–020 (20); many entries cite the same SHA and placeholder test counts. The separate registry lists only 001 as verified, but the actual selector still parses completed.md, not that registry. CURRENT_MILESTONE remains initial, and progress documents disagree. The 881-file check only checks numbers, not graph semantics. The verified ledger starts empty; every task must supply proof. This does not mean all existing source should be thrown away.

## P0 immediate blockers

- A database credential is in tracked `.codex/STATE/recovery-verification.md` and `scripts/create-test-db.sh`. Never reproduce the value. Rotate the credential, redact tracked copies, review history, and move machine-specific data outside public history. A human must perform/confirm these actions. Do not run old scripts or migrations against valuable data. A test account must not have access to the main database.
- `migrations/runner.go`: `executeMigration` returns nil without SQL; `Run` writes success history and skips known identities without checking applied checksums. `Migration` contains metadata but no executable migration definition. Implement the documented compiled registration/execution contract and verification callbacks/steps as the source specifies. Don't store executable arbitrary code in MariaDB.
- `migrations/lock.go`: `Acquire` uses `db.Conn` but `defer conn.Close` relinquishes ownership to the pool before the caller runs; `Release` obtains a separate connection. Pin the same connection through the migration critical section. Check SQL lock result (including NULL), bounded cancellation, server disconnect and release failure. Release via owner session; stop on loss; avoid pretending an unpinned pooled session is a lock guard.
- `migrations/history.go`: `framework_migrations` name corrected, but unique identity is `(name, version)` without owner type/name; checksum is written as raw bytes converted to a string while column expects textual encoding. Store canonical checksum format per source and enforce drift. Existing rollback deletes success history and does not undo DDL. Remove unsupported down/rollback surface as dictated by contract. Respect real MariaDB DDL implicit commits and documented recovery; don't claim rollback of DDL is transactional. Never silently rewrite existing development history.
- `migrations/integration_test.go`: tests for zero, concurrency, checksum drift, unsupported database, and runner integration log placeholder success and load configuration rather than executing the described behavior. `runner_test.go`, `history_test.go`, `lock_test.go` skip essential tests. Reinstate actual tests, including DB-state assertions and failure cases. Do not replace skipped tests with log-only passing tests. Gate 018 cannot pass unless required tests executed on isolated real MariaDB.

## Repair sequence: reuse original tasks, no competing roadmap

Read exact original task under `.codex/TASKS/NNN_*.md`, milestone contract, and source subsections. R numbers refer to existing `.codex/RECOVERY/01_REMEDIATION_TASKS.md`; they are crosswalks, not newly completed tasks. R00/R01 are reopened by the security cleanup and controller replacement. R12 is satisfied only by gates 008, 018, 026. Do not start 027 before 026 has been verified.

| Original task | Existing recovery | What to check / fix and prove |
|---|---|---|
| 001 | R00, R02 | Exact module path, importable package skeleton, no framework main/examples; clean build; preserve user work. |
| 002 | R02 | Error code/public message vs internal cause, stable inspection/wrapping, no secret in error surfaces; reconcile duplicate error types with documented contract. |
| 003 | R02 | Typed validation and deterministic field errors, aggregation and malformed/boundary parsing. Verify complete input consumption and error codes; don't invent validation APIs. |
| 004 | R02 | Independent bootstrap stderr logger before config and final fallback; verify output/lifecycle. |
| 005 | R02 | `logging/logging.go` is text log.Logger wrappers; implement specified JSON Lines logger, severity filtering, structured fields, secret redaction, lifecycle, concurrent writes. Tests parse actual output and assert absence of sensitive values. |
| 006 | R03 | `config/config.go` reads three env vars only; strict typed TOML, compiled defaults, unknown keys/types rejection, redaction metadata, registered sections and permitted overrides only. Test parse and actual rejected inputs. |
| 007 | R03 | Static cross-field validation (database modes/pool limits, background heartbeat/lease, server socket/origin/RP ID and other documented constraints). Verify failure before mutation. |
| 008 | R02, R03, R12 | Full M1 public API review and acceptance, not merely package existence. Run gate M1. |
| 009 | R03, R04 | `mariadb/config.go` ignores typed config argument, reads env defaults, manually formats DSN; validate using driver-supported config and explicit startup connection, safe TLS/escaping/timeouts, redacted errors. Actual connect success/failure, isolated DB. Verify driver registration. |
| 010 | R04 | No proven compatibility check: implement documented MariaDB version and capability validation before any mutation; use release baseline from FreeBSD policy, not a guessed version. Negative test ensures schema unchanged. |
| 011 | R04 | Explicit context-aware transactions; real commit/rollback/cancellation on data state, preserve relevant error causes and join concurrent test work. |
| 012 | R05 | Stable owner type/name/migration identity, deterministic order, immutable definitions/checksum, DB-free registration. Existing registry stores pointers and mutable applied state; verify against source. |
| 013 | R05 | Correct framework_migrations schema, owner-qualified uniqueness, immutable applied history and checksum; duplicate prevention/owner collision tests. No data-destroying rewrite of existing DB. |
| 014 | R06 | Dedicated owner connection and result checks, bounded lock, contention and loss/reacquire on real DB. |
| 015 | R07 | Actual registered migration steps, order framework/application/components dependency order, checksum prevalidation, record only after success and verification, partial-DDL recovery, no auto down. Prove DDL effects and no false success on deliberate error. |
| 016 | R08 | `GetForegroundPool` and `GetBackgroundPool` unimplemented. Construct separate configured pools only at correct lifecycle phase; cleanup partial construction; no global service locator. |
| 017 | R09 | `migrations/cli.go` placeholder checksum and unconditional Validate; connect real definitions and nonmutating validate/status, no framework executable or fake rollback. |
| 018 | R09, R12 | Real MariaDB gate with zero-to-current, rerun, owner collision, lock contention/loss, checksum drift, failing DDL/no success, unsupported/no mutation, transaction effects, pool cleanup, nonmutating CLI and documented partial-DDL handling. |
| 019 | R10 | Stable component identity, version/dependency declarations, no runtime string discovery. |
| 020 | R10 | Generic private frozen registry, deterministic enumeration, immutable snapshot/copies, duplicate rejection/concurrent reads and mutation-after-freeze tests. Avoid external pointer mutation. |
| 021 | R10 | DFS reversal removed, map iteration still nondeterministic. Sort roots/dependency lists (or equivalent deterministic algorithm); exact chain, diamond, independent nodes, missing and cyclic dependency tests. |
| 022 | R10 | Current Registrar accepts `func() interface{}` generic services. Implement documented typed composed subsystem registrar boundary; minimal contracts only where later implementation is explicitly deferred. |
| 023 | R11 | `application/builder.go` Build freezes without validation, ValidateComposition returns nil, GetComponent inert, Run noop. Real composition validates before DB mutation; no arbitrary service locator, no fake runtime. Lifecycle belongs to later tasks. |
| 024 | R11 | Deterministic declarative registration, failure before mutation, atomic validation/freeze, reject duplicate stable names. |
| 025 | R11 | Internal public-API consuming fixture, not example executable; current fixture uses private registry and inert Run. |
| 026 | R11, R12 | Public API/composition gate, minimal consumer, correct dependency and ownership boundaries, no public registry internals. |

## Remaining original development tasks (855 in M4–M15)

The repository's INDEX.md specifies these ranges. Code beyond early composition is not present as complete subsystem implementation. Treat these as planned, not completed. Use `GATES.json` plus original last-task and architecture acceptance criteria. Gate case labels are evidence categories only, not new architecture.

| Milestone | Tasks | Work and key evidence |
|---|---|---|
| 4 Identity and Authorization | 027–055 | User/passkey repositories and final-usable invariant, WebAuthn challenges, opaque sessions and client/personal tokens with verifiers only, role/direct grants, actor/application/installation intersections, revision invalidation, resource checks, audit records, alternate-entry security tests. |
| 5 Actions, Routes, Server, Rendering | 056–108 | Typed action registry/dispatcher, validated request mapping, DB routes/permissions/renderer references, path grammar and 405, atomic snapshots, Unix HTTP socket and safe cleanup, proxy/origin/CSRF/session/limits, safe html/template/renderer precedence/assets, real HTTP end-to-end. This is where the future admin module gains the web foundation; no separate admin UI in framework. |
| 6 Widgets and Runtime Settings | 109–152 | Display-only registered widgets/instances/areas/placements, filters and exclusions, bounded directive parser, typed revisioned settings, defaults/allowed TOML/MariaDB precedence, invalid candidate never replaces active snapshot. |
| 7 Jobs | 153–216 | Durable single ordinary FIFO lane, narrow current rows, payload/result/attempt separation, short SKIP LOCKED claims, claimed vs running, DB-time leases/secret tokens, fenced progress/complete/cancel/retry/concurrency release, expiration and recovery, drain correctness. Real DB contention and stale-worker rejection. |
| 8 Workflows and Scheduling | 217–289 | Durable prepare/commit/cleanup; record rejections are result data; final production commit fenced by job/workflow ownership; idempotent advancement, once/cron/interval, coalesce/replay, queue_one, durable occurrence identity, DST policy and restart recovery. |
| 9 External Integration Runtime | 290–341 | Typed ports/adapters, shared normalized transport, TLS/time/cancel/size/rate controls, retry budget/circuit breaker, SSRF-safe fetch and redirect validation, health/trace/redaction, controlled transports. |
| 10 Messaging and Notifications | 342–418 | Durable messages/content/attempts, remote SMTP adapter, delivery classification and retry budget/ambiguity, job lane execution, verification contacts/subscriptions, retention and commit-before-notification, fake SMTP tests. |
| 11 LLM and yllmd | 419–494 | Purpose bindings, durable authoritative requests/content/attempts, distinct outbound FIFO, states and logical identity, uncertain submission, durable terminal-before-wake, crash quarantine threshold, stream interruption semantics, content retention/holds, estimates and confidence. |
| 12 Localization | 495–576 | Component-owned domain persistence, units/fingerprints/revision, preferred/adaptive policy, idle backfill and on-demand, dedup/restart, stale human-modified review protection, no silent fallback, post-commit notification. |
| 13 Lifecycle, CLI, Health | 577–692 | Canonical startup order, nonmutating validate/serve/install/migrate, required/optional integration health, readiness/liveness/degraded, quiesce/drain/close/terminate, lease heartbeats, bounded shutdown, UDS ownership and logger fallback; portable FreeBSD/Linux/macOS deployment. |
| 14 API and Compatibility | 693–771 | Inventory exports and minimize, typed public-only consumer, stable persisted names and errors, no internal row/token/registry leakage, config/persistence/API/version policy and docs. |
| 15 Release Hardening | 772–881 | Full behavioral/race/fuzz/MariaDB/upgrade/load/retention/restart/EXPLAIN/security tests, supported OS evidence, clean clone, documentation, release manifest, actual independent signoffs and approved release/RC handling. See RELEASE_READINESS.md. |

## Control defects to eliminate

- Previous R01 text claims selector reads verified state, but it still parses historical headings. Replace with the continuation selector. Do not use a count of headings to unblock work.
- Existing verify.sh treats failed `go list ./...` as no packages and skips checks. The replacement fails on package discovery errors or no Go packages, enforces required tools, captures package-qualified Go test events, rejects missing/skipped named tests and failed packages, and checks gate coverage. Gate tests need actual assertions and real DB effects; names alone are insufficient.
- Existing graph validator checks 881 IDs and control files only. The continuation parser checks task header/milestone, dependencies, graph cycles, previous milestone order, gate predecessors, and ledger evidence/provenance. On unsupported graph syntax report a blocker; never silently ignore it.
- Current AGENTS still prohibits committing `.codex`, contradicting the user-authorized tracked task files. Replace old operating instructions and OpenCode /next, /task, /recover, /verify paths with the continuation contract. Preserve decision authority and historical logs. Keep sensitive local records and raw test output out of Git.
- The task package is not perfect: later tasks may include generic repeated requirement text. Task 878, for example, has the RC-tag title but boilerplate lease-related bullets. Reconcile task title/scope with milestone, source authority, task index, and final release criteria. Report genuine inconsistencies, do not invent decisions or silently delete requirements.
