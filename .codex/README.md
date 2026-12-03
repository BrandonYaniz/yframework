# yFramework implementation workspace

This is the execution-control surface for all coding agents. The authoritative architecture remains in `docs/architecture/`. Read `INSTRUCTIONS.md`, `DECISION_AUTHORITY.md`, `ARCHITECTURE_INDEX.md`, `ACCEPTANCE.md`, and `CONTINUATION/START_HERE.md`.

`TASKS/` contains 001 through 881. `MILESTONES/` contains compact contracts. `RECOVERY/` preserves earlier defect and corrective specifications. `CONTINUATION/` supplies the verified execution overlay. `STATE/verified-tasks-v2.json` is the controller-owned acceptance ledger; older completion reports are historical evidence, not eligibility inputs. Use `python3 scripts/yf_devloop.py status` and the external run loop described in `CONTINUATION_INSTALL.md`. Do not alter architecture or fabricate progress records.
