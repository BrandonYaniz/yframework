"""Unit and simulated integration tests for the continuation controller.
These use generated task files and fake tool executables, not yFramework production tests.
"""
import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch
sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import yf_devloop as c

PKG = 'github.com/BrandonYaniz/yframework/config'
TEST = PKG + '::TestContract'
GATES = json.loads((Path(__file__).resolve().parent.parent / c.CONTROL / 'GATES.json').read_text())

def event(action, test=None, pkg=PKG):
    d = {'Action': action, 'Package': pkg}
    if test: d['Test'] = test
    return json.dumps(d)

def fixture(root):
    (root / c.CONTROL).mkdir(parents=True)
    (root / '.codex/TASKS').mkdir(parents=True)
    (root / '.codex/MILESTONES').mkdir(parents=True)
    (root / '.codex/STATE').mkdir(parents=True)
    (root / 'docs/architecture').mkdir(parents=True)
    (root / c.CONTROL / 'GATES.json').write_text(json.dumps(GATES))
    for m, gate in GATES.items():
        for n in range(gate['first'], gate['last'] + 1):
            prev = f'{n-1:03}' if n > 1 else 'none'
            body = f'# Task {n:03}: Fixture {n}\n\n**Milestone:** {m}, Fixture  \n**Primary predecessor:** {prev}  \n\nDepends on: {prev}.\n'
            (root / '.codex/TASKS' / f'{n:03}_fixture.md').write_text(body)
        (root / '.codex/MILESTONES' / f'{int(m):02}.md').write_text(f'# Milestone {m}\n')
    for i in range(5): (root / 'docs/architecture' / f'{i:02}_fixture.md').write_text(f'# Architecture {i}\n')
    for f in ('ACCEPTANCE.md', 'DECISION_AUTHORITY.md', 'INSTRUCTIONS.md', 'ARCHITECTURE_INDEX.md', 'TASKS/INDEX.md', 'CURRENT_MILESTONE.md'):
        (root / '.codex' / f).write_text('# Fixture\n')
    (root / c.STATE).write_text('{"schema_version":2,"tasks":{}}\n')
    (root / '.codex/STATE/completed.md').write_text('## Task 001 fake\n## Task 002 fake\n## Task 881 fake\n')
    (root / '.gitignore').write_text('.localc/\n__pycache__/\n')
    (root / 'go.mod').write_text('module github.com/BrandonYaniz/yframework\n')
    (root / 'AGENTS.md').write_text('# Fixture\n')
    def g(*args): return subprocess.run(['git', *args], cwd=root, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    g('init'); g('config','user.email','fixture@example.invalid'); g('config','user.name','Fixture'); g('add','.'); g('commit','-m','fixture baseline')

class ControllerTests(unittest.TestCase):
    def test_dependencies(self):
        self.assertEqual(c.deps_from('001, 003-005.'), {1,3,4,5})
        self.assertEqual(c.deps_from('none.'), set())
        with self.assertRaises(c.Blocked): c.deps_from('whatever')
        with self.assertRaises(c.Blocked): c.deps_from('005-001')

    def test_events_pass(self):
        data = '\n'.join([event('run','TestContract'),event('pass','TestContract'),event('pass')])
        self.assertEqual(c.check_events(data,{TEST})['required_tests'],[TEST])

    def test_events_missing_skipped_wrong_package_failed(self):
        for data in [event('pass'), '\n'.join([event('run','TestContract'),event('skip','TestContract'),event('pass')]), '\n'.join([event('run','TestContract',pkg='other'),event('pass','TestContract',pkg='other'),event('pass',pkg='other')]), '\n'.join([event('run','TestContract'),event('pass','TestContract'),event('fail')])]:
            with self.subTest(data=data), self.assertRaises(c.Blocked): c.check_events(data,{TEST})

    def test_db_env_guard(self):
        with patch.dict(os.environ, {'YFRAMEWORK_TEST_DB_NAME':'devframework','YFRAMEWORK_TEST_DB_USER':'root'}, clear=True):
            with self.assertRaises(c.Blocked): c.secure_env(9)
        with patch.dict(os.environ, {'YFRAMEWORK_TEST_DB_NAME':'yframework_test_fixture','YFRAMEWORK_TEST_DB_USER':'fixture','YFRAMEWORK_TEST_DB_PASSWORD':'fake-fixture-only','YFRAMEWORK_TEST_DB_HOST':'localhost','YFRAMEWORK_TEST_DB_PORT':'3306','YFRAMEWORK_DB_PASSWORD':'unrelated-secret','YFRAMEWORK_DATABASE_URL':'unrelated'}, clear=True):
            env=c.secure_env(1)
            self.assertEqual(env['YFRAMEWORK_DB_NAME'],'yframework_test_fixture'); self.assertEqual(env['YFRAMEWORK_DB_PASSWORD'],'fake-fixture-only'); self.assertNotIn('YFRAMEWORK_DATABASE_URL',env)
            self.assertEqual(env['YFRAMEWORK_REQUIRE_INTEGRATION'],'0')
            self.assertEqual(c.secure_env(9)['YFRAMEWORK_REQUIRE_INTEGRATION'],'1')
            self.assertNotIn('fake-fixture-only',c.redact('value fake-fixture-only',env))

    def test_graph_and_legacy_headings(self):
        with tempfile.TemporaryDirectory() as d:
            root=Path(d); fixture(root)
            tasks,gates=c.load_graph(root); fingerprint=c.source_digest(root,tasks); state=c.load_state(root,tasks,fingerprint)
            self.assertEqual(len(tasks),881); self.assertEqual(c.choose(tasks,state)['id'],1)
            self.assertIn(8,tasks[9]['deps']); self.assertTrue(set(range(1,8)) <= tasks[8]['deps'])
            self.assertIn(771,tasks[772]['deps'])
            # Fake heading for 881 never opens the gate.
            self.assertEqual(len(state['tasks']),0)
            # Fake Git provenance never accepted.
            c.jwrite(root/c.STATE,{'schema_version':2,'source_sha256':fingerprint,'tasks':{'001':{'commit':'0'*40}}})
            with self.assertRaises(c.Blocked): c.load_state(root,tasks,fingerprint,allow_external_commits=True)

    def test_graph_missing_and_cycles(self):
        with tempfile.TemporaryDirectory() as d:
            root=Path(d); fixture(root)
            p=root/'.codex/TASKS/002_fixture.md'; orig=p.read_text()
            p.write_text(orig.replace('predecessor:** 001','predecessor:** 003'))
            with self.assertRaises(c.Blocked): c.load_graph(root)
            p.unlink()
            with self.assertRaises(c.Blocked): c.load_graph(root)

    def test_gate_evidence_cannot_use_inspection_for_db_behavior(self):
        with tempfile.TemporaryDirectory() as d:
            root=Path(d); fixture(root); tasks,gates=c.load_graph(root)
            rows=[{'id':x,'source':'.codex/MILESTONES/02.md','requirement':x,'assertion':'fixture','implementation':['go.mod'],'proof':'inspection','tests':[]} for x in gates[2]['cases']]
            c.jwrite(root/c.EVIDENCE/'018.json',{'task':'018','summary':'fixture','requirements':rows,'race':False,'fuzz':[],'decisions':[],'blockers':[],'followups':[]})
            with self.assertRaises(c.Blocked): c.read_evidence(root,tasks[18],gates)

    def test_snapshot_rejects_protected_edit(self):
        with tempfile.TemporaryDirectory() as d:
            root=Path(d); fixture(root); base=c.head(root)
            (root/'AGENTS.md').write_text('tampered')
            with self.assertRaises(c.Blocked): c.snapshot(root,'001',base)

    def test_one_task_simulated_loop(self):
        with tempfile.TemporaryDirectory() as d, tempfile.TemporaryDirectory() as b:
            root=Path(d); fixture(root); bin=Path(b)
            # These fake tools exercise controller orchestration only. They do not
            # stand in for production verification and are never installed as tools.
            go = bin/'go'; go.write_text('#!/usr/bin/env python3\nimport sys,json\nif sys.argv[1]=="list": print("'+PKG+'")\nelif sys.argv[1]=="test":\n for a,t in [("run","TestContract"),("pass","TestContract"),("pass",None)]:\n  print(json.dumps(dict(Action=a,Package="'+PKG+'",**({"Test":t} if t else {}))))\n')
            for name in ('gofmt','staticcheck'): (bin/name).write_text('#!/bin/sh\nexit 0\n')
            (bin/'opencode').write_text('''#!/usr/bin/env python3
import sys,json,pathlib,re
prompt=sys.argv[-1]
if prompt.startswith('Independent review'):
 p=pathlib.Path('.localc/yf-devloop/review-001.json')
 e={'task':'001','verdict':'pass','summary':'simulated reviewer evidence','findings':[]}
else:
 p=pathlib.Path('.codex/STATE/evidence/001.json')
 e={'task':'001','summary':'simulated fixture','requirements':[{'id':'fixture','source':'.codex/TASKS/001_fixture.md','requirement':'fixture','implementation':['go.mod'],'proof':'test','tests':['github.com/BrandonYaniz/yframework/config::TestContract'],'assertion':'simulation only'}],'race':False,'fuzz':[],'decisions':[],'blockers':[],'followups':[]}
p.parent.mkdir(parents=True,exist_ok=True);p.write_text(json.dumps(e))
''')
            for p in bin.iterdir(): p.chmod(0o755)
            env={'PATH':str(bin)+os.pathsep+os.environ['PATH'],'YFRAMEWORK_CONTINUATION_ACK':'1','YFRAMEWORK_TEST_DB_NAME':'yframework_test_fixture','YFRAMEWORK_TEST_DB_USER':'fixture','YFRAMEWORK_TEST_DB_PASSWORD':'fake-fixture-only','YFRAMEWORK_TEST_DB_HOST':'localhost','YFRAMEWORK_TEST_DB_PORT':'3306'}
            with patch.dict(os.environ,env,clear=False), contextlib.redirect_stdout(io.StringIO()):
                args=type('Args',(),{'max_tasks':1,'attempts':1,'session_timeout':20,'check_timeout':20,'resume_dirty':False,'model':'fake-local'})()
                c.run_loop(root,args)
            tasks,gates=c.load_graph(root); state=c.load_state(root,tasks,c.source_digest(root,tasks))
            self.assertEqual(set(state['tasks']),{'001'}); self.assertEqual(c.choose(tasks,state)['id'],2); self.assertFalse(c.changes(root))
            self.assertTrue(c.git(root,'log','-1','--format=%s').startswith('verify task 001'))
            # Evidence edits must invalidate acceptance even if history is intact.
            (root/c.EVIDENCE/'001.json').write_text('{}')
            with self.assertRaises(c.Blocked): c.load_state(root,tasks,c.source_digest(root,tasks))

if __name__ == '__main__': unittest.main()
