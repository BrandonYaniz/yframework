#!/usr/bin/env python3
"""Compatibility entry point. Historical completed.md is not read."""
import argparse
import json
from pathlib import Path
import sys
sys.dont_write_bytecode = True
import yf_devloop as c

def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--status', action='store_true'); p.add_argument('--task', type=int)
    p.add_argument('--path', '--print', dest='path', action='store_true'); p.add_argument('--json', action='store_true')
    a = p.parse_args(); root = Path(__file__).resolve().parent.parent
    try:
        tasks, gates = c.load_graph(root); state = c.load_state(root, tasks, c.source_digest(root, tasks)); selected = c.choose(tasks, state)
        if a.task is not None:
            c.need(a.task in tasks, 'Unknown task'); t = tasks[a.task]
        else: t = selected
        v = c.task_view(t, state, tasks)
        if a.status:
            for m, g in sorted(gates.items()):
                print(f'M{m:02}: {sum(f"{n:03}" in state["tasks"] for n in range(g["first"],g["last"]+1))}/{g["last"]-g["first"]+1} verified')
            print(f'Total: {len(state["tasks"])}/881 verified')
        if a.json: print(json.dumps(v, indent=2))
        elif a.path and t: print(t['path'])
        elif t: print(f'Task {t["id"]:03}: {t["title"]}\n  file: {t["path"]}\n  milestone: {t["milestone"]}\n  missing verified prerequisites: {v["missing_dependencies"]}')
        else: print('All 881 tasks accepted; publication not performed.')
        if a.task is not None and (v['missing_dependencies'] or (not v['complete'] and selected and a.task != selected['id'])): return 2
        return 0 if t or a.status else 1
    except (c.Blocked, OSError, ValueError, KeyError, TypeError) as exc:
        print(f'BLOCKED: {exc}', file=sys.stderr); return 2
if __name__ == '__main__': sys.exit(main())
