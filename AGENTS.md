# yFramework agent operating manual (verified continuation)

This is the importable Go framework `github.com/BrandonYaniz/yframework`. Applications own `main`; MariaDB is the only relational database. The authoritative design is `docs/architecture/` and is read-only for ordinary coding tasks. The original 881 tasks and 15 milestone contracts remain intact.

## Start every session

Read `.codex/CONTINUATION/START_HERE.md`, `.codex/INSTRUCTIONS.md`, `.codex/DECISION_AUTHORITY.md`, `.codex/ACCEPTANCE.md`, and the assigned exact original task. Read the relevant source headings and milestone contract, and the matching repair guidance in `.codex/CONTINUATION/AUDIT_AND_REMEDIATION.md`. The earlier `.codex/RECOVERY/` overlay remains a source of correction detail; use the new controller for ordering. One original task per implementation session. The outer controller repeats fresh sessions and independently verifies and records acceptance.

Use `python3 scripts/yf_devloop.py status` or `python3 scripts/next-task.py --json` to see the next verified-eligible task. Historical `.codex/STATE/completed.md` and the old Markdown verified registry are historical, not the canonical eligibility input. Never append fake completed headings or alter the ledger. Do not mark anything complete yourself. If assigned a review, change no source or Git state; produce only the requested review JSON. If no controller is running, use the /yf-loop instructions to start it from a separate shell; do not create nested OpenCode sessions.

## Context budget and implementation

Use bounded reads (headings via `rg -n`, exact ranges via `sed -n`). Do not read all five architecture documents or all task files into one local 64K context. Preserve settled source behavior; newer explicit settled clarification wins over older embedded text. Read all applicable subsections in bounded chunks. Do not substitute the task title or generic boilerplate for source detail.

Add meaningful tests first for missing behavior, then implement the smallest correct change. Use real MariaDB for locking, migrations, transactions, FK/temporal semantics, and query plans; controlled clocks/transports and no public internet tests. Unit/race/restart/failure tests where applicable. No fake production code, no skipped required integration case, no log-only or always-pass test. Test negative paths and actual side effects. A green exit alone is not acceptance. Keep public API/schema/config/administrator documentation synchronized. See `.codex/CONTINUATION/EVIDENCE_PROTOCOL.md`; write exact task evidence JSON, and let the controller run independent verification, review, commits, and progression. Do not modify or weaken controller/gate manifests to make a failing test pass.

## Architecture boundaries

- No framework-owned `main`, executable template, or public examples tree. Internal consumer fixtures are required and use only public APIs.
- MariaDB only; FreeBSD-reference compatibility baseline; supported FreeBSD, Linux, macOS. HTTP over configured Unix socket. No hardcoded platform paths/service managers.
- No arbitrary service locator, generic dependency bag, raw external component transports, independent component worker pools, generic domain CRUD, or executable scripts/expressions stored in MariaDB.
- Component domain and transitional state remain component-owned; framework owns infrastructure and coordination. Explicit typed dependencies and stable names; deterministic validated registration and freeze before database mutation. Stable persisted/public IDs follow source contracts.
- Passkeys only for human auth in v1; no password fallback or recovery. No weakening permission/lease/fencing/trust boundaries to pass tests. Production workflow mutation only at final fenced commit. Durable jobs/workflows/schedules/messaging/LLM/localization follow the existing contracts.
- A change affecting public API, persisted semantics, security, ownership, lifecycle, compatibility, recovery or observable behavior requires settled source authority. On genuine conflict, record exact task, source, alternatives and recommendation in `.codex/STATE/open-decisions.md` and stop the affected task. Private implementation choices preserving contracts are delegated. Do not invent new defaults or change architecture docs.

## Git, database and secret rules

The owner authorized tracking stable `.codex` task/control/evidence files. Never track local credentials, machine-specific private config, raw logs or `.localc`. Historical reports contained an exposed credential: never print it, repeat it, use it, or run the old database script. Require human rotation, sanitized tracked copies, and a dedicated restricted test account. No destructive operation on the primary development or production database. Read test-only env vars defined in the installation instructions; do not open `.env.local`, use fallback application credentials, or put passwords on command lines. Do not read unrelated secret files. Report a real environmental blocker rather than skipping DB acceptance.

Do not stage/commit while the controller is running; the controller creates scoped local implementation and ledger commits after verification. No push, tag, publish, force reset, git clean, history rewrite, or destructive unrelated operations. Release and external signoff remain human-controlled. Do not work on an unrelated dirty tree or concurrently modify another developer's files.
