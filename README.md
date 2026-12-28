# yFramework

`yFramework` (`github.com/BrandonYaniz/yframework`) is an importable, modular Go framework for building web, API, MCP, and background-processing monolith applications targeting FreeBSD, Linux, and macOS.

## Core Principles

- **Importable Go module** — Applications own `main`, deployment configuration, and binary packaging.
- **MariaDB only** — InnoDB-backed durability, deterministic forward-only migrations, and separate foreground/background connection pools.
- **HTTP over UNIX domain sockets** — Designed to sit cleanly behind reverse proxies such as Nginx.
- **Explicit typed dependencies** — Declarative, DB-free component registration validated and frozen before database mutation; no service locator or global mutable state.
- **Security by default** — Passkey-only human authentication (v1), opaque hashed bearer tokens, deny-by-default permissions, and standard-library cross-origin protection.
- **Built-in durable execution & AI/i18n coordination** — Single global durable FIFO background lane, workflows, internal scheduler, safe outbound integrations, SMTP messaging, verified notifications, `yllmd` LLM queue integration, and persistent two-layer localization.

## Architecture Documentation

Full design specifications live under [`docs/architecture/`](docs/architecture/) and [`docs/milestones/`](docs/milestones/).

## License

MIT License — see [LICENSE](LICENSE).
