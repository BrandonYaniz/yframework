# Install the yFramework verified OpenCode continuation package

**Audit date:** December 1, 2026. **GitHub baseline:** `main`, commit `2a3afac8549ae013c612e9dd53182ff08bf83533` (November 20, 2026). **Model:** the repository's local `ollama/qwen3-coder:30b-64k`. This package contains actual control scripts and an ordered repair/evidence plan. It does not implement the missing Go framework or replace the 881 original tasks.

## 0. Urgent security cleanup

The public repository contains an exposed database credential in `.codex/STATE/recovery-verification.md` and `scripts/create-test-db.sh`. Do not reproduce or reuse that credential. Rotate it (and any reused credentials) using your normal local DBA procedure before continuing. The new create-test-db.sh intentionally refuses unsafe provisioning. Redact the password line and other sensitive machine details in the tracked recovery report; explicitly correct any historical "no secrets" statement with a redacted correction. Review Git history and decide separately whether history remediation is needed. Do not assume deleting a file or latest line erases history. Never put actual password values in the prompt, package, logs, or commit message. No credential was copied into this package. A human must confirm these steps; the controller cannot independently verify rotation or history cleanup.

## 1. Install safely

Extract the ZIP into a directory **outside the repository**. It contains `install.py` and an `overlay/` directory of repo-relative paths. From the local repository root:

```sh
# Check your current branch and preserve all work.
git status --short
# Commit your own existing work first or use a separate clean checkout.
git switch -c development/verified-v1
# Substitute the real path to the extracted package directory.
python3 /path/to/yframework_opencode_continuation/install.py --repo "$PWD"
# Review the preview. Apply only when you intend to replace these control files.
python3 /path/to/yframework_opencode_continuation/install.py --repo "$PWD" --apply
```

The installer requires a clean Git checkout with the complete 881 numbered tasks. It previews all new/replaced paths, never overwrites a populated v2 verified ledger, leaves the original tasks, architecture, old `.codex/RECOVERY/` and historical records intact, and does not commit or push. Apply only after reviewing the changes. It appends necessary ignore rules rather than overwriting `.gitignore`. It installs the replacement unsafe-DB-script guard but does not redact the existing recovery report automatically. Perform the human cleanup above. Review `git status --short` and `git diff --stat` without copying credential-bearing diffs into chat. Stage/commit the reviewed installation and sanitized current files yourself. Do not commit local env files, raw reports, `.localc/`, or Python cache files.

New files: `.codex/CONTINUATION/` with operating rules, detailed remediation crosswalk, evidence schema, gate manifest, release checks, and master prompt; `.codex/STATE/verified-tasks-v2.json` (empty, deliberately); `scripts/yf_devloop.py`, `scripts/test_yf_devloop.py`, `scripts/check-test-db.sh`; `.opencode/commands/yf-loop.md`; this installation guide.

Replacements: `AGENTS.md`, `.codex/{README,INSTRUCTIONS,ACCEPTANCE}.md`, `.codex/validate_task_graph.py`, `scripts/next-task.py`, `scripts/verify.sh`, `scripts/create-test-db.sh`, and `.opencode/commands/{next,task,recover,verify}.md`. The legacy `.codex/DECISION_AUTHORITY.md`, architecture index, original tasks, milestones and recovery specifications remain authoritative. The old `opencode.jsonc` stays unchanged; do not blindly change your provider/model configuration or permissions. Existing old `README_INSTALL.md` refers to the prior recovery package; use this guide for the continuation loop.

## 2. Verify the installed controller and graph

```sh
python3 --version                   # Python 3.10+ (3.11+ recommended)
python3 .codex/validate_task_graph.py
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts -p test_yf_devloop.py -v
python3 scripts/yf_devloop.py status
python3 scripts/next-task.py --json
```

Expect zero accepted tasks initially, with 001 selected, even if historical notes list completed work. This is intentional. All existing code is retained; revalidate it rather than rebuild it unnecessarily. The supplied controller was exercised against a simulated 881-task graph and fake tools, not the full remote repository or your OpenCode/MariaDB installation. If the real graph uses a dependency form that the strict parser rejects, inspect that exact source and resolve it without silently dropping dependencies. Do not edit the task requirements simply to get a green result.

Confirm `go`, `gofmt`, `git`, `python3`, `staticcheck`, and `opencode` are present. Check `opencode run --help` and your model selection. The CLI wrapper uses documented `opencode run --model <provider/model> <message>`; it starts a fresh session per task and per review. The current repo uses the model ID `ollama/qwen3-coder:30b-64k`. Override `--model` only if your local OpenCode catalog uses another actual ID. OpenCode documentation: https://opencode.ai/docs/cli/commands and https://opencode.ai/docs/commands and https://opencode.ai/docs/permissions. Do not assume V1 and V2 permission syntax are interchangeable. Keep permission rules reviewed; the loop does not use `--auto`, broaden tool access, disable permissions, or bypass approval. Headless mode can stop at prompts depending on your installed version/config; authorize narrowly scoped routine operations through the installed version's normal policy. Use a separate isolated checkout/OS account if possible; prompts and environment guards are not security sandboxes.

## 3. Provision a safe test-only MariaDB environment

Use the existing supported MariaDB installation, with a **separate restricted account and disposable test schema**, for example `yframework_test_local`. Provision through your own DBA workflow. Restrict the account to that exact schema; it must have no access to the primary development or production database, and no global administrative privileges. The loop never creates or drops databases; test fixtures may create/drop only their own objects inside the verified disposable schema. For multi-connection tests use separate connections to that schema. Review legacy tests for hardcoded database names, `.env.local` reads, and direct credentials before any test execution. Fix or isolate unsafe legacy tests with real assertions, not skip-to-pass behavior. An existing development database is never a disposable fixture.

Keep the actual values in a protected file **outside the Git checkout**, mode 0600. Set these environment variable names in that file, using real local test-only values (do not put actual values in a shell command, prompt, or tracked file):

```sh
# Names only, illustrative nonsecret placeholders. Configure privately.
export YFRAMEWORK_TEST_DB_HOST=127.0.0.1
export YFRAMEWORK_TEST_DB_PORT=3306
export YFRAMEWORK_TEST_DB_NAME=yframework_test_local
# Set YFRAMEWORK_TEST_DB_USER to your restricted, non-root test account.
# Set YFRAMEWORK_TEST_DB_PASSWORD privately, never in Git or pasted logs.
```

The current legacy config uses TCP; the controller requires test-only host/port. The test fixture API may evolve under the architecture's typed TOML and socket contracts; this is only a development test harness environment, not a production configuration override. The controller strips inherited primary DB settings and maps the isolated test account into the old `YFRAMEWORK_DB_*` variables for existing tests. All full-tree checks need this isolation from Task 001 because the repository already contains SQL packages. Tasks 009 onward set `YFRAMEWORK_REQUIRE_INTEGRATION=1`; implement real test helpers that fail if the DB is unavailable and validate schema name before mutation. Do not let the test suite source application `.env.local` or fall back to the primary database. Verify permissions/grants and connectivity before starting. Optionally use a separate protected MariaDB client option file outside the repo, setting `YFRAMEWORK_TEST_CLIENT_CNF` to its path, and run `./scripts/check-test-db.sh`; this only reads server version/current database, not credentials. The optional check does not prove restricted grants.

Only after confirming credential rotation, sanitized current copies, legacy-test isolation, and the dedicated test account, set:

```sh
export YFRAMEWORK_CONTINUATION_ACK=1
```

This is a human acknowledgment, not a credential scan. Do not direct Qwen to set it itself. Run controller checks in the same shell with the protected test environment loaded. Do not use untrusted local environment files or share their contents.

## 4. Start with one task, then run continuously

From the repository root (normal shell, not inside a nested OpenCode session):

```sh
# First controlled iteration: implement/revalidate, verify, review, accept one task.
python3 scripts/yf_devloop.py run --max-tasks 1
python3 scripts/yf_devloop.py status
```

Review the actual evidence and the two local commits (implementation, then acceptance). If the first iteration finds pre-existing failing packages that are outside Task 001, use the baseline stabilization procedure in START_HERE.md. Fix the actual existing defects on a reviewed local commit; do not turn off global checks. No future task is accepted by that repair. Once the baseline is safe:

```sh
python3 scripts/yf_devloop.py run --model ollama/qwen3-coder:30b-64k --attempts 3
```

This selects the next eligible original task, runs a fresh implementation session, executes the independent checks, starts a fresh review session, and commits acceptance only if both pass. It loops up to 881 iterations by default, until completion, a human-signoff gate, a real blocker, or configured bounds. It does not require holding all 881 task files in model context. `--max-tasks 5` is useful for smaller supervised batches. `--session-timeout` and `--check-timeout` are seconds per session/verification command (defaults 3600/1800); adjust for your machine and fuzz/load tests. The same-model second review reduces self-certification but is not an independent expert audit. Do not allow unrestricted tool permissions simply to run unattended.

### Prompt for OpenCode

Copy `.codex/CONTINUATION/LOOP_PROMPT.md` into an OpenCode session, or invoke `/yf-loop`. It explains the loop, sources, evidence, and stop conditions. The actual durable loop is the shell command above; do not recursively spawn OpenCode from within an existing agent session. `/next`, `/task`, `/recover` now use the verified selector instead of the heading-based process; `/verify` runs checks only and cannot accept work.

## 5. Monitor, retry, resume

```sh
python3 scripts/yf_devloop.py status
python3 scripts/yf_devloop.py next --json
python3 scripts/yf_devloop.py check
# If the controller stopped with its own pending dirty work, review it first:
python3 scripts/yf_devloop.py run --resume-dirty --max-tasks 1
```

Do not run concurrent controllers or edit the repository while one is running. Raw tool reports are ignored under `.localc/yf-devloop/` and known environment secret values are redacted; still inspect locally and do not publish them. A timeout, failed review, exhausted retry limit, or approval request stops. The script never discards work. `--resume-dirty` requires the pending task and base commit to match. Resolve real blockers first; if a pending task wrote an architecture question, a maintainer must settle it, reconcile the source if needed, and restart. If the process is interrupted between the implementation and ledger commits, do not invent an acceptance. Inspect the actual commits and pending files; use maintainer-directed revalidation/invalidation (or restore the unaccepted task to the verified base via a deliberate reviewed Git workflow, never destructive reset by the agent). The controller refuses commits outside its acceptance sequence once tasks are verified. If an external change affects an accepted task, invalidate it and dependent acceptances:

```sh
# Maintainer only, after reviewing the clean worktree and recording actual reason.
python3 scripts/yf_devloop.py invalidate 015 --reason 'Real migration contract changed; rerun affected acceptance'
# If authoritative inputs changed, reconcile first; revalidate from task 001 if needed.
python3 scripts/yf_devloop.py invalidate --all --reason 'Reviewed authoritative source change requires full revalidation'
```

These commands preserve source and historical evidence, invalidate ledger entries, and make a local state commit. They do not change Go code or delete Git history. An interrupted ledger write/commit, malformed evidence, changed task inputs, or foreign dirty work is a hard blocker requiring review. If a stale lock remains after a crash, ensure no controller/agent process remains before manually removing only `.localc/yf-devloop/controller.lock`. Never bypass the lock while another process is active.

## 6. Completion and external reviews

The final tasks 872–875, 878, 879, 880 and 881 require maintainer approval and actual evidence. When the loop stops at one, read `.codex/CONTINUATION/RELEASE_READINESS.md`, arrange the independent review (Codex later for security/optimization as planned), collect the actual performance, platform, documentation, compatibility, or release evidence, and approve only the selected task:

```sh
python3 scripts/yf_devloop.py approve 872 --note 'Reviewed actual independent security findings and evidence; see approved review artifact in repo'
python3 scripts/yf_devloop.py run --max-tasks 1
```

The note is illustrative; never assert a review happened if it did not. Approval is bound to the current ledger digest, permits the selected task to run, and does not waive tests. The controller never creates tags or publishes; the maintainer owns RC and final release actions. The final project is complete only when every required task and source-level acceptance criterion is proven and all 15 gates are accepted. The user's independent Codex optimization/security audit remains a real release step, not something Qwen may claim on Codex's behalf.
