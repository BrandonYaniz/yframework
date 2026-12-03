---
description: Select verified yFramework work through the continuation controller
---
Read `.codex/CONTINUATION/START_HERE.md`. Run `python3 scripts/yf_devloop.py status` and inspect the current next task. The old heading-based completion workflow and independent R-task selector are superseded. Do not execute arbitrary requested tasks out of order. The maintainer starts one verified iteration with `python3 scripts/yf_devloop.py run --max-tasks 1` from a separate terminal. Do not spawn a nested OpenCode process. Report the eligible original task and command; perform actual coding only when the controller assigns that task. Never mark yourself verified.

Requested argument (informational only): $ARGUMENTS
