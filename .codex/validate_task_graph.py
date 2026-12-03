#!/usr/bin/env python3
"""Validate the numbered graph, milestone constraints, and cycles; no history-based progress."""
from pathlib import Path
import sys
sys.dont_write_bytecode = True
ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / 'scripts'))
import yf_devloop as c
try:
    tasks, gates = c.load_graph(ROOT)
    c.source_digest(ROOT, tasks)
    print(f'ok: {len(tasks)} task files, {len(gates)} milestone contracts, dependency graph and authoritative inputs')
except (c.Blocked, OSError, ValueError, KeyError, TypeError) as exc:
    print(f'BLOCKED: {exc}', file=sys.stderr)
    sys.exit(2)
