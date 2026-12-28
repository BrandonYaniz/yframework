# yFramework Development Guide

`github.com/BrandonYaniz/yframework` is an importable, modular Go framework for web, API, MCP, and background-processing monolith applications targeting FreeBSD, Linux, and macOS.

## Source of Truth

The authoritative design lives in `docs/architecture/`:
- `00_FOUNDATION_ARCHITECTURE.md` — Charter, architecture overview, package layout, dependency boundaries
- `01_CORE_RUNTIME.md` — Components, actions, routes, rendering, widgets, auth/authz, logging, hooks/events
- `02_DATA_EXECUTION.md` — MariaDB, migrations, caching, transactions, jobs, workflows, scheduler, DB schema
- `03_SERVICES_CONFIGURATION.md` — LLM (`yllmd`), localization, notifications, messaging, external integrations, TOML config schema
- `04_IMPLEMENTATION_CODEX.md` — Public Go API skeleton, testing strategy, milestones, acceptance criteria

Compact milestone contracts live in `docs/milestones/01.md` through `15.md`.

## Non-Negotiable Architecture Boundaries

- **Applications own `main`.** No framework executable binary and no `examples/` directory.
- **MariaDB only.** InnoDB everywhere; minimum version tracks the FreeBSD ports MariaDB release.
- **HTTP over UNIX domain sockets** behind an explicit reverse proxy; `serve` runs in foreground.
- **Explicit typed dependencies.** No service locator, no untyped service bag, no `context.Context` DI bag, no `utils`/`common` dumping-ground packages.
- **Passive declarative components.** Registration is DB-free, topologically ordered, and frozen before DB mutation.
- **Component isolation.** Components never open raw external sockets, SMTP, `net/http`, or `yllmd` connections directly; all external I/O flows through typed ports and framework-managed adapters.
- **No executable logic in MariaDB.** No stored scripts, arbitrary expressions, or template execution from DB rows.
- **Security boundaries.** Passkey-only human auth in v1 (multiple passkeys, final-passkey guard, no passwords/recovery); opaque hashed bearer tokens; Go 1.25.1+ `http.CrossOriginProtection`; deny-by-default permissions; strict secret redaction across logs, errors, and diagnostics.
- **Background work.** Single global durable FIFO lane for ordinary background jobs/workflows/schedules/messaging; separate durable outbound FIFO for `yllmd` LLM requests.

## Testing Standards

- Run `go test -race ./...` and `go vet ./...` on every change.
- Database-sensitive behavior (migrations, advisory locks, transactions, leases, `SKIP LOCKED`, queries) must be verified against a **real isolated MariaDB instance** configured via `YFRAMEWORK_TEST_DB_*` environment variables (never against a shared or production database).
- Never use `t.Skip` or log-only placeholders to satisfy required milestone or integration gates.
- Never commit credentials, `.env.local`, or machine-specific secrets.
