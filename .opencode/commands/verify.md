---
description: Run fail-closed checks without recording completion
---
Read `.codex/CONTINUATION/EVIDENCE_PROTOCOL.md`. Execute `python3 scripts/yf_devloop.py check` for the current task if evidence exists; otherwise `python3 scripts/yf_devloop.py quick-check`. Inspect and report actual results and blockers. A passing check is not acceptance; the outer controller records verified evidence only after a separate review. Do not edit or fabricate the ledger, waive tests, reveal credentials, or change source during this check.
