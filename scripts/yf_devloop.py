#!/usr/bin/env python3
"""Fail-closed yFramework development controller. Python standard library only.
Run from a clean Git checkout; read .codex/CONTINUATION/START_HERE.md first.
The controller does not provision databases, bypass permissions, push or tag.
"""
from __future__ import annotations
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import signal
import subprocess
import sys
from typing import Any

ROOT = Path(__file__).resolve().parent.parent
CONTROL = '.codex/CONTINUATION'
STATE = '.codex/STATE/verified-tasks-v2.json'
EVIDENCE = '.codex/STATE/evidence'
LOCAL = '.localc/yf-devloop'
HUMAN = {872, 873, 874, 875, 878, 879, 880, 881}
MODEL = 'ollama/qwen3-coder:30b-64k'
INSPECTION_GATE = {'module-boundaries', 'exported-api-inventory', 'no-private-row-token-registry-leak', 'error-contract-versioning-docs', 'real-db-hot-query-explain-baselines', 'platform-and-clean-clone-reproducibility', 'user-admin-developer-schema-cli-recovery-docs', 'task-architecture-reconciliation', 'independent-release-review', 'relevant-fuzz-suite'}

class Blocked(RuntimeError):
    pass

def need(condition: bool, message: str) -> None:
    if not condition:
        raise Blocked(message)

def digest(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()

def jread(path: Path) -> Any:
    try:
        return json.loads(path.read_text(encoding='utf-8'))
    except (OSError, ValueError) as exc:
        raise Blocked(f'Missing/invalid JSON: {path.name}: {type(exc).__name__}') from exc

def jwrite(path: Path, value: Any) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    temp = path.with_name(path.name + '.tmp')
    temp.write_text(json.dumps(value, indent=2, sort_keys=True) + '\n', encoding='utf-8')
    os.replace(temp, path)

def read(root: Path, rel: str) -> bytes:
    p = root / rel
    need(p.is_file() and not p.is_symlink() and p.resolve().is_relative_to(root.resolve()), f'Missing or unsafe file: {rel}')
    return p.read_bytes()

def git(root: Path, *args: str) -> str:
    result = subprocess.run(['git', *args], cwd=root, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    need(result.returncode == 0, f'Git command failed: git {args[0]} (exit {result.returncode})')
    return result.stdout

def head(root: Path) -> str:
    return git(root, 'rev-parse', 'HEAD').strip()

def deps_from(value: str) -> set[int]:
    value = value.strip().rstrip('.;').strip()
    if value.lower() in {'none', 'n/a', '-'}:
        return set()
    out: set[int] = set()
    for token in value.split(','):
        token = token.strip().rstrip('.;').strip()
        match = re.fullmatch(r'(\d{1,3})(?:\s*[-–]\s*(\d{1,3}))?', token)
        need(match is not None, f'Unrecognized dependency syntax: {token!r}; review original task, do not guess.')
        start, end = int(match[1]), int(match[2] or match[1])
        need(1 <= start <= end, f'Invalid dependency range: {token!r}')
        out.update(range(start, end + 1))
    return out

def load_graph(root: Path) -> tuple[dict[int, dict], dict[int, dict]]:
    raw_gates = jread(root / CONTROL / 'GATES.json')
    gates = {int(k): v for k, v in raw_gates.items()}
    need(sorted(gates) == list(range(1, 16)), 'Expected 15 milestone contracts')
    expected: dict[int, int] = {}
    for m, g in sorted(gates.items()):
        need(isinstance(g.get('cases'), list) and len(g['cases']) > 0, f'Milestone {m}: no gate cases')
        for n in range(g['first'], g['last'] + 1):
            need(n not in expected, f'Duplicate milestone range for {n:03}')
            expected[n] = m
    need(set(expected) == set(range(1, 882)), 'Milestone ranges must cover exactly tasks 001–881')
    tasks: dict[int, dict] = {}
    for path in sorted((root / '.codex/TASKS').glob('[0-9][0-9][0-9]_*.md')):
        n = int(path.name[:3]); rel = path.relative_to(root).as_posix()
        need(n not in tasks, f'Duplicate task {n:03}')
        body = read(root, rel).decode('utf-8')
        title = re.search(r'^# Task (\d{3}):\s*(.+?)\s*$', body, re.M)
        milestone = re.search(r'^\*\*Milestone:\*\*\s*(\d+)\b', body, re.M)
        primary = re.search(r'^\*\*Primary predecessor:\*\*\s*(.+?)\s*$', body, re.M)
        need(title is not None and int(title[1]) == n and milestone is not None and primary is not None, f'Invalid task header: {rel}')
        m = int(milestone[1]); need(expected.get(n) == m, f'Milestone mismatch in {rel}')
        dep = deps_from(primary[1])
        for line in re.findall(r'^Depends on:\s*(.+?)\s*$', body, re.M):
            dep.update(deps_from(line))
        # Preserve explicit graph; additionally require all earlier milestones and
        # all non-gate tasks of this milestone before accepting its final task.
        need(n not in dep, f'Self dependency: {n:03}')
        tasks[n] = {'id': n, 'title': title[2], 'path': rel, 'milestone': m, 'deps': dep, 'task_sha256': digest(body.encode())}
    need(set(tasks) == set(expected), 'Missing or unexpected numbered task files (expected 881)')
    for n, t in tasks.items():
        need(t['deps'] <= set(tasks), f'Unknown dependency of {n:03}')
        need(all(tasks[d]['milestone'] <= t['milestone'] for d in t['deps']), f'Later milestone dependency of {n:03}: resolve task graph')
        if n == gates[t['milestone']]['last']:
            t['deps'].update(range(gates[t['milestone']]['first'], n))
        if t['milestone'] > 1:
            t['deps'].add(gates[t['milestone'] - 1]['last'])
    visiting: set[int] = set(); done: set[int] = set()
    def visit(n: int) -> None:
        if n in done:
            return
        need(n not in visiting, f'Dependency cycle at {n:03}')
        visiting.add(n)
        for d in sorted(tasks[n]['deps']):
            visit(d)
        visiting.remove(n); done.add(n)
    for n in sorted(tasks):
        visit(n)
    return tasks, gates

def source_digest(root: Path, tasks: dict[int, dict]) -> str:
    files = [t['path'] for t in tasks.values()]
    files += [p.relative_to(root).as_posix() for p in (root / 'docs/architecture').glob('*.md')]
    files += [f'.codex/MILESTONES/{m:02}.md' for m in range(1, 16)]
    files += [CONTROL + '/GATES.json', '.codex/ACCEPTANCE.md', '.codex/DECISION_AUTHORITY.md', '.codex/INSTRUCTIONS.md', '.codex/ARCHITECTURE_INDEX.md', '.codex/TASKS/INDEX.md']
    need(len([p for p in files if p.startswith('docs/architecture/')]) == 5, 'Expected five architecture source files')
    return digest('\n'.join(f'{f}:{digest(read(root, f))}' for f in sorted(files)).encode())

def load_state(root: Path, tasks: dict[int, dict], fingerprint: str, *, allow_external_commits: bool = False) -> dict:
    state = jread(root / STATE)
    need(state.get('schema_version') == 2 and isinstance(state.get('tasks'), dict), 'Invalid verified ledger schema')
    accepted = state['tasks']
    if accepted:
        if not allow_external_commits:
            ledger_commit = git(root, 'log', '-1', '--format=%H', '--', STATE).strip()
            need(ledger_commit == head(root), 'Commits after the last ledger update need maintainer reconciliation/invalidation before further acceptance')
        need(state.get('source_sha256') == fingerprint, 'Authoritative inputs changed since acceptance; maintainer must reconcile/invalidate before resuming')
        ancestors = set(git(root, 'rev-list', 'HEAD').splitlines())
        for key, row in accepted.items():
            need(re.fullmatch(r'\d{3}', key) is not None and int(key) in tasks, 'Invalid ledger task ID')
            n = int(key)
            need(row.get('commit') in ancestors, f'{key}: implementation commit not in current Git ancestry')
            need(row.get('task_sha256') == tasks[n]['task_sha256'], f'{key}: task source changed')
            for suffix in ('', '.review', '.verification'):
                rel = f'{EVIDENCE}/{key}{suffix}.json'
                need(row.get('files', {}).get(rel) == digest(read(root, rel)), f'{key}: evidence file missing or modified: {rel}')
            need(all(f'{d:03}' in accepted for d in tasks[n]['deps']), f'{key}: missing verified prerequisite')
    return state

def choose(tasks: dict[int, dict], state: dict) -> dict | None:
    completed = {int(n) for n in state['tasks']}
    remaining = sorted(set(tasks) - completed)
    if not remaining:
        return None
    m = min(tasks[n]['milestone'] for n in remaining)
    for n in remaining:
        if tasks[n]['milestone'] == m and tasks[n]['deps'] <= completed:
            return tasks[n]
    raise Blocked(f'No eligible task in milestone {m}; inspect graph and evidence')

def task_view(t: dict | None, state: dict, tasks: dict) -> dict:
    if t is None:
        return {'complete': True, 'verified': len(state['tasks']), 'total': len(tasks), 'released': False}
    done = {int(n) for n in state['tasks']}
    return {'complete': t['id'] in done, 'number': f"{t['id']:03}", 'title': t['title'], 'milestone': t['milestone'], 'path': t['path'], 'dependencies': [f'{x:03}' for x in sorted(t['deps'])], 'missing_dependencies': [f'{x:03}' for x in sorted(t['deps'] - done)], 'verified': len(done), 'total': len(tasks), 'requires_human_approval': t['id'] in HUMAN}

def changes(root: Path) -> list[str]:
    names = git(root, 'diff', '--name-only', '--no-renames', '-z', 'HEAD').split('\0')
    names += git(root, 'ls-files', '--others', '--exclude-standard', '-z').split('\0')
    return sorted(set(n for n in names if n))

def protected(path: str, key: str) -> bool:
    if path.startswith(('.codex/CONTINUATION/', '.codex/TASKS/', '.codex/MILESTONES/', '.codex/RECOVERY/', 'docs/architecture/', '.opencode/', '.localc/')):
        return True
    if path.startswith('.codex/STATE/'):
        return path not in {f'{EVIDENCE}/{key}.json', '.codex/STATE/open-decisions.md', '.codex/STATE/blockers.md'}
    if path.startswith('.codex/'):
        return True
    if path in {'AGENTS.md', '.gitignore', 'opencode.jsonc', 'opencode.json', 'scripts/yf_devloop.py', 'scripts/next-task.py', 'scripts/verify.sh', 'scripts/test_yf_devloop.py', 'scripts/create-test-db.sh', 'scripts/check-test-db.sh'}:
        return True
    name = Path(path).name.lower()
    return name == '.ds_store' or (name.startswith('.env') and name != '.env.example') or name.endswith(('.pem', '.key', '.p12'))

def snapshot(root: Path, key: str, base: str) -> tuple[list[str], str]:
    need(head(root) == base, 'Agent changed HEAD; inspect commits before resuming')
    need(not git(root, 'diff', '--cached', '--name-only').strip(), 'Agent staged changes; controller owns staging')
    paths = changes(root)
    for path in paths:
        need(not protected(path, key), f'Protected or sensitive path changed: {path}; maintainer review required')
        p = root / path
        need(not p.is_symlink() and p.resolve().is_relative_to(root.resolve()), f'Unsafe changed path: {path}')
    return paths, digest('\n'.join(f'{p}:{digest((root/p).read_bytes()) if (root/p).is_file() else "deleted"}' for p in paths).encode())

def secure_env(task: int, require_db: bool | None = None) -> dict[str, str]:
    env = {k: v for k, v in os.environ.items() if not k.startswith('YFRAMEWORK_DB_') and k not in {'YFRAMEWORK_DATABASE_URL', 'MYSQL_PWD', 'MYSQL_TEST_LOGIN_FILE'}}
    env['GIT_TERMINAL_PROMPT'] = '0'
    env['PYTHONDONTWRITEBYTECODE'] = '1'
    required = task >= 9 if require_db is None else require_db
    env['YFRAMEWORK_REQUIRE_INTEGRATION'] = '1' if required else '0'
    # Even M1 runs the entire existing repository, which already contains legacy
    # SQL tests. Use only a restricted disposable account, never main DB defaults.
    db = env.get('YFRAMEWORK_TEST_DB_NAME', '')
    need(re.fullmatch(r'(?:yframework|devframework)_test_[A-Za-z0-9_]+', db) is not None, 'Set YFRAMEWORK_TEST_DB_NAME to a dedicated *_test_<suffix> database')
    need(env.get('YFRAMEWORK_TEST_DB_USER', '') not in {'', 'root'} and env.get('YFRAMEWORK_TEST_DB_PASSWORD', '') != '', 'Missing dedicated non-root MariaDB test credentials')
    need(env.get('YFRAMEWORK_TEST_DB_HOST') and re.fullmatch(r'\d{1,5}', env.get('YFRAMEWORK_TEST_DB_PORT', '')) and 1 <= int(env['YFRAMEWORK_TEST_DB_PORT']) <= 65535, 'Supply test-only TCP host/port for the existing legacy tests')
    for part in ('HOST', 'PORT', 'USER', 'PASSWORD', 'NAME'):
        env['YFRAMEWORK_DB_' + part] = env['YFRAMEWORK_TEST_DB_' + part]
    return env


def redact(text: str, env: dict[str, str]) -> str:
    # Remove known environment secret values. This is not a general secret scanner.
    for k, v in env.items():
        if re.search(r'PASSWORD|PASSWD|SECRET|TOKEN|API_KEY|_DSN$', k, re.I) and len(v) >= 4:
            text = text.replace(v, '[REDACTED]')
    return text

def local_dir(root: Path) -> Path:
    p = root / LOCAL
    p.mkdir(mode=0o700, parents=True, exist_ok=True)
    need(not p.is_symlink() and p.resolve().is_relative_to(root.resolve()), 'Unsafe local output directory')
    p.chmod(0o700)
    need(git(root, 'check-ignore', f'{LOCAL}/probe').strip() != '', '.localc must be ignored before running')
    return p

def save_log(path: Path, text: str, env: dict[str, str]) -> None:
    fd = os.open(path, os.O_CREAT | os.O_TRUNC | os.O_WRONLY | getattr(os, 'O_NOFOLLOW', 0), 0o600)
    with os.fdopen(fd, 'w', encoding='utf-8') as f:
        f.write(redact(text, env))
    path.chmod(0o600)

def execute(root: Path, args: list[str], env: dict[str, str], label: str, timeout: int, *, parse: bool = False) -> str:
    p = local_dir(root) / f'{label}.log'
    print(f'  {label}', flush=True)
    with subprocess.Popen(args, cwd=root, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, errors='replace', start_new_session=True) as proc:
        try:
            out, err = proc.communicate(timeout=timeout)
        except (subprocess.TimeoutExpired, KeyboardInterrupt) as exc:
            # Only signal the process group created by this controller.
            try:
                os.killpg(proc.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
            try:
                out, err = proc.communicate(timeout=5)
            except subprocess.TimeoutExpired:
                try:
                    os.killpg(proc.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                out, err = proc.communicate()
            save_log(p, out + '\n--- stderr ---\n' + err, env)
            if isinstance(exc, KeyboardInterrupt):
                raise
            raise Blocked(f'{label} timed out; inspect local work and any detached child processes before resuming') from exc
        save_log(p, out + '\n--- stderr ---\n' + err, env)
        need(proc.returncode == 0, f'{label} failed (exit {proc.returncode}); see ignored {p.relative_to(root)}')
        return out if parse else ''


def read_evidence(root: Path, t: dict, gates: dict) -> tuple[dict, set[str]]:
    key = f"{t['id']:03}"; e = jread(root / EVIDENCE / f'{key}.json')
    need(e.get('task') == key and isinstance(e.get('summary'), str) and e['summary'].strip(), 'Evidence task or summary missing')
    for k in ('decisions', 'blockers', 'followups', 'fuzz'):
        need(isinstance(e.get(k), list), f'Evidence {k} must be a list')
    need(not e['blockers'], 'Task reports unresolved blocker(s); inspect evidence before resuming')
    need(isinstance(e.get('race'), bool), 'Evidence race must be boolean')
    need(isinstance(e.get('requirements'), list) and e['requirements'], 'Evidence must contain requirements')
    seen: dict[str, dict] = {}; required: set[str] = set()
    for r in e['requirements']:
        for k in ('id', 'source', 'requirement', 'assertion'):
            need(isinstance(r.get(k), str) and r[k].strip(), f'Empty evidence field {k}')
        need(r['id'] not in seen, f'Duplicate evidence case {r["id"]}'); seen[r['id']] = r
        need('.codex/TASKS/' in r['source'] or 'docs/architecture/' in r['source'] or '.codex/MILESTONES/' in r['source'], f'No authoritative source for {r["id"]}')
        need(isinstance(r.get('implementation'), list) and r['implementation'], 'Evidence must name concrete files')
        for path in r['implementation']:
            need(isinstance(path, str) and not Path(path).is_absolute(), 'Implementation evidence path must be relative')
            read(root, path)
        need(r.get('proof') in {'test', 'inspection'}, f'Invalid proof for {r["id"]}')
        need(isinstance(r.get('tests'), list), 'Evidence tests must be a list')
        if r['proof'] == 'test':
            need(bool(r['tests']), f'Missing tests for {r["id"]}')
        else:
            need(not r['tests'], f'Inspection case {r["id"]} must not masquerade as a named test')
        for name in r['tests']:
            need(isinstance(name, str) and re.fullmatch(r'github\.com/BrandonYaniz/yframework(?:/[A-Za-z0-9_./-]+)?::Test[A-Za-z0-9_]+(?:/[^\s]+)*', name) is not None, f'Invalid package-qualified test: {name!r}')
            required.add(name)
    gate = gates[t['milestone']]
    if t['id'] == gate['last']:
        need(set(gate['cases']) <= set(seen), f'Gate missing cases: {sorted(set(gate["cases"]) - set(seen))}')
        for case in gate['cases']:
            need(seen[case]['proof'] == 'test' or case in INSPECTION_GATE, f'Behavioral gate case requires a test: {case}')
    if t['id'] == 881:
        need(bool(e['fuzz']), 'Release gate requires actual named fuzz targets')
    for f in e['fuzz']:
        need(isinstance(f, dict) and re.fullmatch(r'github\.com/BrandonYaniz/yframework(?:/[A-Za-z0-9_./-]+)?', str(f.get('package', ''))) is not None and re.fullmatch(r'Fuzz[A-Za-z0-9_]+', str(f.get('target', ''))) is not None and type(f.get('seconds')) is int and 1 <= f['seconds'] <= 600, 'Invalid fuzz target; use concrete package and 1–600 seconds')
    return e, required

def check_events(output: str, required: set[str]) -> dict:
    events: dict[str, set[str]] = {}; pkg_actions: dict[str, set[str]] = {}
    for line in output.splitlines():
        if not line.strip():
            continue
        try:
            obj = json.loads(line)
        except ValueError as exc:
            raise Blocked('Invalid go test JSON report') from exc
        action, pkg, test = obj.get('Action'), obj.get('Package'), obj.get('Test')
        if pkg and action in {'run', 'pass', 'skip', 'fail'}:
            if test:
                events.setdefault(f'{pkg}::{test}', set()).add(action)
            else:
                pkg_actions.setdefault(pkg, set()).add(action)
    need(bool(pkg_actions), 'go test produced no package results')
    need(not any('fail' in a for a in pkg_actions.values()), 'go test reported a failed package')
    need(not any('fail' in a for a in events.values()), 'go test reported a failed test')
    for name in sorted(required):
        need({'run', 'pass'} <= events.get(name, set()) and not {'skip', 'fail'} & events.get(name, set()), f'Required test absent, skipped, or failed: {name}')
    return {'passed_tests': sorted(n for n, a in events.items() if 'pass' in a), 'skipped_tests': sorted(n for n, a in events.items() if 'skip' in a), 'required_tests': sorted(required), 'packages': sorted(pkg_actions)}

def verify(root: Path, t: dict, gates: dict, timeout: int, quick: bool = False, force_race: bool = False, state: dict | None = None) -> dict:
    key = f"{t['id']:03}"; env = secure_env(t['id'])
    e, required = ({'race': False, 'fuzz': []}, set()) if quick else read_evidence(root, t, gates)
    task_required = set(required)
    if state:
        for previous in state['tasks']:
            earlier = jread(root / EVIDENCE / f'{previous}.verification.json')
            required.update(earlier['unit_and_integration']['required_tests'])
    commands: list[list[str]] = []
    def run(args: list[str], label: str, parse: bool = False) -> str:
        commands.append(args)
        return execute(root, args, env, key + '-' + label, timeout, parse=parse)
    for tool in ('go', 'gofmt', 'staticcheck'):
        need(shutil.which(tool) is not None, f'Required verification tool unavailable: {tool}')
    need(not run(['gofmt', '-l', '.'], 'gofmt', True).strip(), 'gofmt reports unformatted source')
    need(bool(run(['go', 'list', './...'], 'go-list', True).strip()), 'Go package discovery returned no packages')
    run(['go', 'build', './...'], 'build'); run(['go', 'vet', './...'], 'vet')
    result = check_events(run(['go', 'test', '-count=1', '-json', '-p', '1', './...'], 'tests', True), required)
    run(['staticcheck', './...'], 'staticcheck')
    race = None
    if force_race or e['race'] or (not quick and t['id'] == gates[t['milestone']]['last']):
        race = check_events(run(['go', 'test', '-race', '-count=1', '-json', '-p', '1', './...'], 'race', True), required)
    for i, f in enumerate(e['fuzz']):
        listed = run(['go', 'test', '-list', '^' + f['target'] + '$', f['package']], f'fuzz-list-{i+1}', True)
        need(f['target'] in listed.splitlines(), f"Missing fuzz target: {f['target']}")
        run(['go', 'test', '-run=^$', '-fuzz=^' + f['target'] + '$', f"-fuzztime={f['seconds']}s", f['package']], f'fuzz-{i+1}')
    # Keep tracked evidence compact: prior names come from each task's own
    # record, and full raw test event streams stay in local ignored logs.
    def compact(r: dict) -> dict:
        return {'required_tests': sorted(task_required),
                'cumulative_required_count': len(required),
                'passed_count': len(r['passed_tests']),
                'skipped_tests': r['skipped_tests'],
                'packages': r['packages']}
    return {'task': key, 'commands': commands, 'unit_and_integration': compact(result), 'race': compact(race) if race else None, 'fuzz': e['fuzz'], 'test_database_required': True, 'mandatory_integration': t['id'] >= 9}

def commit_paths(root: Path, paths: list[str], message: str) -> str:
    need(bool(paths), 'No files to commit')
    git(root, 'add', '-A', '--', *paths)
    need(bool(git(root, 'diff', '--cached', '--name-only').strip()), 'No staged changes to commit')
    git(root, 'commit', '-m', message)
    return head(root)

def approval_path(root: Path, n: int) -> Path:
    return root / LOCAL / f'approval-{n:03}.json'

def approval_check(root: Path, t: dict, state: dict) -> None:
    if t['id'] not in HUMAN:
        return
    p = approval_path(root, t['id'])
    need(p.is_file(), f'Task {t["id"]:03} requires maintainer approval; see RELEASE_READINESS.md')
    a = jread(p)
    need(a.get('task') == f"{t['id']:03}" and a.get('ledger_sha256') == digest(read(root, STATE)) and isinstance(a.get('note'), str) and a['note'].strip(), 'Approval missing or stale; maintainer must review current evidence')

def run_loop(root: Path, args: argparse.Namespace) -> None:
    need(os.environ.get('YFRAMEWORK_CONTINUATION_ACK') == '1', 'Human preflight required: see START_HERE.md; do not set acknowledgment automatically')
    need(shutil.which('opencode') is not None, 'OpenCode executable unavailable')
    loc = local_dir(root)
    pending = loc / 'pending.json'
    lock = loc / 'controller.lock'
    try:
        fd = os.open(lock, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
    except FileExistsError as exc:
        raise Blocked('Controller lock exists; ensure no other process is running and remove stale lock manually if appropriate') from exc
    os.close(fd)
    try:
        for iteration in range(args.max_tasks):
            tasks, gates = load_graph(root); fingerprint = source_digest(root, tasks)
            state = load_state(root, tasks, fingerprint); t = choose(tasks, state)
            if t is None:
                need(not changes(root), 'All entries accepted but worktree is dirty')
                print('All 881 tasks accepted; final evidence recorded. No release or tag created.'); return
            key = f"{t['id']:03}"; base = head(root)
            approval_check(root, t, state)
            env = secure_env(t['id'])
            if changes(root):
                need(args.resume_dirty and pending.is_file(), 'Dirty worktree: review/commit unrelated changes; use --resume-dirty only for pending controller task')
                p = jread(pending)
                need(p.get('base') == base and p.get('task') == key, 'Pending task/base mismatch; maintainer must reconcile')
                snapshot(root, key, base)
            jwrite(pending, {'base': base, 'task': key})
            print(f'\nTask {key} (M{t["milestone"]}): {t["title"]}', flush=True)
            feedback = 'No previous attempt in this invocation.'
            accepted = False
            for attempt in range(1, args.attempts + 1):
                print(f'Attempt {attempt}/{args.attempts}: implementation', flush=True)
                ep = f'{EVIDENCE}/{key}.json'
                prompt = (f'Execute ONLY yFramework original task {key}: {t["path"]}. Read AGENTS.md and {CONTROL}/START_HERE.md, {CONTROL}/AUDIT_AND_REMEDIATION.md, {CONTROL}/EVIDENCE_PROTOCOL.md, and relevant sources. Prioritize the exact task and source requirements; do not advance. Keep context bounded. Implement or verify real code, tests, and docs. Do not stage, commit, modify controller/ledger/task/architecture files, open unrelated files containing credentials, use production DB, create tags, or push. Write required evidence JSON to {ep}. For a real blocker record it and stop. The controller independently verifies and commits. Do not claim success from a placeholder or a test log. Previous attempt feedback: {feedback}')
                execute(root, ['opencode', 'run', '--model', args.model, prompt], env, key + '-coder', args.session_timeout)
                paths, snap = snapshot(root, key, base)
                # A blocked task stops, rather than looping around a human decision.
                if any(p in paths for p in ('.codex/STATE/open-decisions.md', '.codex/STATE/blockers.md')):
                    raise Blocked('Agent recorded a decision/blocker; review before retrying')
                if (root / ep).is_file() and jread(root / ep).get('blockers'):
                    raise Blocked(f'Task {key} recorded a blocker in evidence')
                try:
                    report = verify(root, t, gates, args.check_timeout, state=state)
                    need(snapshot(root, key, base)[1] == snap, 'Verification modified working files; inspect before accepting')
                except Blocked as exc:
                    feedback = str(exc)
                    print('Verification rejected: ' + feedback, flush=True)
                    continue
                rp = loc / f'review-{key}.json'
                if rp.exists():
                    rp.unlink()
                vr = loc / f'verification-{key}.json'; jwrite(vr, report); vr.chmod(0o600)
                reviewer_prompt = (f'Independent review of original task {key}, not implementation. Read {t["path"]}, its architecture/milestone sources, {CONTROL}/EVIDENCE_PROTOCOL.md, {ep}, and {vr.relative_to(root)}. Inspect actual git diff and existing relevant code/tests; verify all source requirements, failure behavior, substantive assertions, database effects, skips, architecture boundaries, regressions and secrets. For a milestone gate check GATES.json and all source acceptance criteria. Do not change source, Git, tracked files, or credentials. Write ONLY ignored {rp.relative_to(root)} as JSON {{"task":"{key}","verdict":"pass|fail|blocked","summary":"specific evidence","findings":["concrete finding"]}}. Pass only if every requirement is proven; pass findings must be empty. If architecture or environment requires human action, use blocked. Do not output secrets.')
                execute(root, ['opencode', 'run', '--model', args.model, reviewer_prompt], env, key + '-reviewer', args.session_timeout)
                need(snapshot(root, key, base)[1] == snap, 'Reviewer altered implementation; discard nothing, inspect changes manually')
                review = jread(rp)
                need(review.get('task') == key and review.get('verdict') in {'pass', 'fail', 'blocked'} and isinstance(review.get('summary'), str) and review['summary'].strip() and isinstance(review.get('findings'), list), 'Invalid reviewer output')
                if review['verdict'] == 'blocked':
                    raise Blocked(f'Reviewer reports task {key} blocked; see ignored review JSON')
                if review['verdict'] != 'pass' or review['findings']:
                    feedback = f'Reviewer rejected {key}; inspect {rp.relative_to(root)} and fix the actual findings.'
                    print(feedback, flush=True); continue
                # Controller writes evidence; do not embed stdout, env, or raw diagnostics.
                tracked_review = f'{EVIDENCE}/{key}.review.json'; tracked_report = f'{EVIDENCE}/{key}.verification.json'
                report['change_sha256'] = snap; report['base_commit'] = base
                for rel in paths:
                    p = root / rel
                    if p.is_file():
                        body = p.read_bytes()
                        for k, value in env.items():
                            if re.search(r'PASSWORD|PASSWD|SECRET|TOKEN|API_KEY|_DSN$', k, re.I) and len(value) >= 4:
                                need(value.encode() not in body, f'Known environment secret detected in changed path: {rel}')
                for value in (jread(root / ep), review):
                    text = json.dumps(value, ensure_ascii=False)
                    need(redact(text, env) == text, 'Evidence contains a known environment secret; sanitize and inspect before continuing')
                jwrite(root / tracked_review, review); jwrite(root / tracked_report, report)
                code_commit = commit_paths(root, paths + [tracked_review, tracked_report], f'task {key}: {t["title"]}')
                state['source_sha256'] = fingerprint
                state['tasks'][key] = {'commit': code_commit, 'task_sha256': t['task_sha256'], 'files': {p: digest(read(root, p)) for p in (ep, tracked_review, tracked_report)}}
                jwrite(root / STATE, state)
                if t['id'] == gates[t['milestone']]['last']:
                    next_m = t['milestone'] + 1
                    progress = root / '.codex/CURRENT_MILESTONE.md'
                    progress.write_text(f'# Current Milestone\n\nVerified through Milestone {t["milestone"]}, Task {key}.\n' + (f'Next: Milestone {next_m}.\n' if next_m <= 15 else 'All planned milestone gates accepted; publication remains a separate human action.\n'), encoding='utf-8')
                    ledger_paths = [STATE, '.codex/CURRENT_MILESTONE.md']
                else:
                    ledger_paths = [STATE]
                commit_paths(root, ledger_paths, f'verify task {key}: record acceptance evidence')
                if pending.exists():
                    pending.unlink()
                print(f'Accepted {key}; verified {len(state["tasks"])}/881; implementation commit {code_commit[:12]}', flush=True)
                accepted = True; break
            need(accepted, f'Task {key} exhausted attempts; preserve pending work, inspect local logs, resume only after correction')
        print('Run task limit reached. Not a completion claim; rerun status and run to continue.')
    finally:
        lock.unlink(missing_ok=True)

def main() -> int:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--root', type=Path, default=ROOT)
    sub = p.add_subparsers(dest='command', required=True)
    for cmd in ('status', 'next', 'task'):
        q = sub.add_parser(cmd); q.add_argument('--json', action='store_true')
        if cmd == 'task': q.add_argument('number', type=int)
    q = sub.add_parser('check'); q.add_argument('--timeout', type=int, default=900); q.add_argument('--race', action='store_true')
    q = sub.add_parser('quick-check'); q.add_argument('--timeout', type=int, default=900); q.add_argument('--race', action='store_true')
    q = sub.add_parser('run'); q.add_argument('--model', default=MODEL); q.add_argument('--max-tasks', type=int, default=881); q.add_argument('--attempts', type=int, default=3); q.add_argument('--session-timeout', type=int, default=3600); q.add_argument('--check-timeout', type=int, default=1800); q.add_argument('--resume-dirty', action='store_true')
    q = sub.add_parser('approve'); q.add_argument('number', type=int); q.add_argument('--note', required=True)
    q = sub.add_parser('invalidate'); q.add_argument('number', type=int, nargs='?'); q.add_argument('--all', action='store_true'); q.add_argument('--reason', required=True)
    args = p.parse_args(); root = args.root.resolve()
    try:
        tasks, gates = load_graph(root); fingerprint = source_digest(root, tasks)
        if args.command == 'invalidate' and args.all:
            state = jread(root / STATE)
            need(state.get('schema_version') == 2 and isinstance(state.get('tasks'), dict), 'Invalid ledger')
            t = None
        else:
            state = load_state(root, tasks, fingerprint, allow_external_commits=args.command == 'invalidate'); t = choose(tasks, state)
        if args.command == 'run':
            need(args.max_tasks > 0 and args.attempts > 0 and args.session_timeout > 0 and args.check_timeout > 0, 'Run limits must be positive')
            run_loop(root, args); return 0
        if args.command in ('status', 'next', 'task'):
            if args.command == 'task':
                need(args.number in tasks, 'Unknown task'); view = task_view(tasks[args.number], state, tasks)
            else:
                view = task_view(t, state, tasks)
            if args.json: print(json.dumps(view, indent=2))
            elif args.command == 'status':
                for m, g in sorted(gates.items()):
                    count = sum(f'{n:03}' in state['tasks'] for n in range(g['first'], g['last']+1))
                    print(f'M{m:02}: {count}/{g["last"]-g["first"]+1} verified')
                print(f'Total: {len(state["tasks"])}/881 verified. Historical headings are not accepted evidence.')
                print('Next: ' + (f'{t["id"]:03} {t["title"]}' if t else 'none; ledger accepted'))
            else: print(json.dumps(view, indent=2))
            if args.command == 'task' and (view['missing_dependencies'] or (not view['complete'] and t and args.number != t['id'])):
                return 2
            if args.command == 'next' and t is None: return 1
            return 0
        if args.command in ('check', 'quick-check'):
            need(os.environ.get('YFRAMEWORK_CONTINUATION_ACK') == '1', 'Human safety preflight required before running tests')
            selected = t or tasks[881]
            report = verify(root, selected, gates, args.timeout, quick=args.command == 'quick-check', force_race=args.race, state=state)
            print(f'Checks passed for {selected["id"]:03}; {len(report["unit_and_integration"]["required_tests"])} required named tests. This is not task acceptance.'); return 0
        if args.command == 'approve':
            need(t is not None and t['id'] == args.number and args.number in HUMAN, 'Approval is only for the currently selected human-review task')
            need(args.note.strip() and not changes(root), 'Approval requires reviewed clean worktree and nonempty evidence note')
            local_dir(root); jwrite(approval_path(root, args.number), {'task': f'{args.number:03}', 'ledger_sha256': digest(read(root, STATE)), 'note': args.note})
            print('Approval recorded locally; no test or signoff waived.'); return 0
        if args.command == 'invalidate':
            need(not changes(root), 'Clean worktree required before maintainer invalidation')
            need(args.all != (args.number is not None), 'Supply one task ID or --all, not both')
            if args.all:
                key = 'all'; removed = sorted(state['tasks'])
                state['source_sha256'] = fingerprint
            else:
                key = f'{args.number:03}'; need(key in state['tasks'], 'Task is not accepted')
                invalid = {args.number}; changed = True
                while changed:
                    before = len(invalid)
                    invalid.update(n for n, task in tasks.items() if task['deps'] & invalid)
                    changed = len(invalid) != before
                removed = sorted(k for k in state['tasks'] if int(k) in invalid)
            for k in removed: del state['tasks'][k]
            log = root / '.codex/STATE/continuation-invalidations.jsonl'
            with log.open('a', encoding='utf-8') as f: f.write(json.dumps({'head': head(root), 'removed': removed, 'reason': args.reason})+'\n')
            jwrite(root / STATE, state)
            # Do not erase evidence; Git history preserves the previous ledger.
            progress = root / '.codex/CURRENT_MILESTONE.md'
            next_t = choose(tasks, state)
            progress.write_text(f'# Current Milestone\n\nRevalidation required. Next task {next_t["id"]:03}, Milestone {next_t["milestone"]}.\n', encoding='utf-8')
            commit_paths(root, [STATE, log.relative_to(root).as_posix(), progress.relative_to(root).as_posix()], f'invalidate task {key} and dependent acceptances')
            print(f'Invalidated {len(removed)} acceptances. Historical evidence preserved.'); return 0
        return 2
    except (Blocked, OSError, ValueError, KeyError, TypeError, AttributeError) as exc:
        print(f'BLOCKED: {exc}', file=sys.stderr); return 2
    except KeyboardInterrupt:
        print('Interrupted. Work is not accepted automatically; inspect pending changes.', file=sys.stderr); return 130

if __name__ == '__main__':
    sys.exit(main())
