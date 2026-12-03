# Acceptance

Every task must leave the repository compiling and relevant tests passing. Every milestone gate must satisfy the corresponding acceptance criteria in `docs/architecture/04_IMPLEMENTATION_CODEX.md` and relevant subsystem architecture. The additional evidence categories in `.codex/CONTINUATION/GATES.json` are minimum coverage, not a replacement for the source requirements.

Before a v1 release tag, all behavioral acceptance tests, race tests, relevant fuzz tests, zero-to-current and supported-upgrade migrations, critical MariaDB EXPLAIN reviews, performance baselines, security review, documentation, and final `.codex` synchronization must pass. Independent release signoffs remain human-controlled. The controller never tags or publishes.

A green build alone is not sufficient when a documented behavioral acceptance criterion is unmet. Require real effects, meaningful assertions, negative tests, and actual executed required cases. A skipped, missing, log-only, or fabricated test is not acceptance. Use the evidence and regression checks in `.codex/CONTINUATION/EVIDENCE_PROTOCOL.md`; only controller acceptance writes the verified task ledger.
