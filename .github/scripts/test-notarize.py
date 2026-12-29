import base64
import copy
import json
import os
import pathlib
import subprocess
import tempfile
import unittest
from unittest.mock import patch

workflow = (pathlib.Path(__file__).resolve().parents[1] / 'workflows/notarize.yml').read_text()
scripts = [part.split('          PYTHON\n', 1)[0] for part in workflow.split("          python3 - <<'PYTHON'\n")[1:]]
scripts = ['\n'.join(line[10:] for line in script.splitlines()) + '\n' for script in scripts]
sha = 'a' * 40
digest = 'sha256:' + 'b' * 64


def record():
    return {'submission': '12345678-1234-1234-1234-123456789abc', 'version': '1.2.0', 'commit': sha, 'run_id': '123', 'assets': {name: digest for name in ['SHA256SUMS'] + [f'beech-v1.2.0-{p}.tar.gz' for p in ['darwin-arm64', 'linux-arm64', 'linux-amd64']]}}


class Validation(unittest.TestCase):
    def test_workflow_revision(self):
        step = workflow.split('      - name: Check the notarization workflow revision\n', 1)[1]
        step = step.split('      - name: Download the submission from the source run\n', 1)[0]
        shell = '\n'.join(line[10:] for line in step.split('        run: |\n', 1)[1].splitlines())
        with tempfile.TemporaryDirectory() as tmp:
            gh = pathlib.Path(tmp) / 'gh'
            gh.write_text('#!/bin/bash\nif [[ $2 == *"$SOURCE_SHA" ]]; then echo "$SOURCE_BLOB"; else echo "$WORKFLOW_BLOB"; fi\n')
            gh.chmod(0o755)
            env = dict(os.environ, PATH=tmp + ':' + os.environ['PATH'], GITHUB_REPOSITORY='owner/repo',
                       SOURCE_SHA=sha, GITHUB_WORKFLOW_SHA='c' * 40, SOURCE_BLOB=sha)
            for value, expected in [(sha, 0), ('e' * 40, 1), ('missing', 1)]:
                result = subprocess.run(['bash', '-c', shell], env=dict(env, WORKFLOW_BLOB=value), capture_output=True)
                self.assertEqual(result.returncode, expected, result.stderr)

    def run_record(self, content, source='123', commit=sha, extra=False):
        with tempfile.TemporaryDirectory() as tmp:
            folder = pathlib.Path(tmp) / 'notary'
            folder.mkdir()
            (folder / 'release.json').write_text(content)
            if extra:
                (folder / 'extra').touch()
            env = dict(os.environ, RUNNER_TEMP=tmp, SOURCE_RUN=source, SOURCE_SHA=commit, GITHUB_OUTPUT=str(pathlib.Path(tmp) / 'output'))
            return subprocess.run(['python3', '-c', scripts[0]], env=env, capture_output=True).returncode

    def test_record_gates(self):
        valid = record()
        self.assertEqual(self.run_record(json.dumps(valid)), 0)
        self.assertNotEqual(self.run_record(json.dumps(valid), source='124'), 0)
        self.assertNotEqual(self.run_record(json.dumps(valid), commit='c'*40), 0)
        self.assertNotEqual(self.run_record(json.dumps(valid), extra=True), 0)
        self.assertNotEqual(self.run_record('{"version":"1", "version":"2"}'), 0)
        for field, value in [('submission', 'abc'), ('version', '01.2.3'), ('run_id', '123\n'), ('commit', 'c'*40), ('assets', {})]:
            bad = copy.deepcopy(valid)
            bad[field] = value
            self.assertNotEqual(self.run_record(json.dumps(bad)), 0, field)
        for name in valid['assets']:
            bad = copy.deepcopy(valid)
            bad['assets'][name] = 'sha256:' + 'z'*64
            self.assertNotEqual(self.run_record(json.dumps(bad)), 0, name)


class AppleWait(unittest.TestCase):
    def test_wait_and_info(self):
        wait = workflow.split('      - name: Wait for Apple\n', 1)[1].split('  promote:\n', 1)[0]
        shell = wait.split('        run: |\n', 1)[1]
        shell = '\n'.join(line[10:] for line in shell.splitlines())
        with tempfile.TemporaryDirectory() as tmp:
            path = pathlib.Path(tmp)
            fake = path / 'xcrun'
            fake.write_text('#!/bin/bash\nif [[ $2 == wait ]]; then status=$WAIT_STATUS; code=$WAIT_CODE; else status=$INFO_STATUS; code=$INFO_CODE; fi\nprintf "{\\"status\\":\\"%s\\"}" "$status"\nexit "$code"\n')
            fake.chmod(0o755)
            plutil = path / 'plutil'
            plutil.write_text('#!/bin/bash\npython3 -c \'import json,sys; print(json.load(open(sys.argv[1]))["status"])\' "${@: -1}"\n')
            plutil.chmod(0o755)
            shell = shell.replace('/usr/bin/xcrun', str(fake))
            values = dict(os.environ, PATH=tmp + ':' + os.environ['PATH'], RUNNER_TEMP=tmp, SUBMISSION='test', APPLE_API_KEY_P8='dGVzdA==', APPLE_API_KEY_ID='test', APPLE_API_ISSUER_ID='test')
            cases = [('Accepted', '0', '', '1', 0), ('In Progress', '0', 'Accepted', '0', 0), ('', '1', 'Accepted', '0', 0), ('Rejected', '0', 'Rejected', '0', 1), ('In Progress', '0', 'In Progress', '0', 1), ('Accepted', '1', 'Accepted', '1', 1)]
            for wait_status, wait_code, info_status, info_code, expected in cases:
                result = subprocess.run(['bash', '-c', shell], env=dict(values, WAIT_STATUS=wait_status, WAIT_CODE=wait_code, INFO_STATUS=info_status, INFO_CODE=info_code), capture_output=True)
                self.assertEqual(result.returncode, expected, (wait_status, wait_code, info_status, info_code, result.stderr))


class Promotion(unittest.TestCase):
    def setUp(self):
        self.rec = record()
        self.scope = patch.dict(os.environ, {'GITHUB_REPOSITORY':'owner/repo','GH_TOKEN':'test','RECORD':base64.b64encode(json.dumps(self.rec).encode()).decode(),'GITHUB_API_URL':'https://example.invalid'})
        self.scope.start()
        self.ns = {'__name__':'fixture'}
        exec(scripts[1], self.ns)
        self.log = '# Changelog\n\n## 1.2.0 - 2026-01-03\n\nnew\n\n## 1.1.0 - 2026-01-02\n\nskipped\n\n## 1.0.0 - 2026-01-01\n\nold\n'
        self.release = {'id': 42, 'tag_name':'v1.2.0', 'draft':False, 'prerelease':True, 'body':'draft'}
        self.current = '1.0.0'
        self.parent = sha
        self.asset_map = copy.deepcopy(self.rec['assets'])
        self.lost = False
        self.writes = []
        self.ns['api'] = self.api

    def tearDown(self):
        self.scope.stop()

    def api(self, path, payload=None, missing=False):
        if path == 'git/ref/tags/v1.2.0': return {'object': {'type':'commit','sha':'c'*40}}
        if path == 'git/commits/'+'c'*40: return {'sha':'c'*40, 'parents':[{'sha':self.parent}]}
        if path.startswith('contents/CHANGELOG.md'): return {'encoding':'base64', 'content':base64.b64encode(self.log.encode()).decode()}
        if path == 'releases/tags/v1.2.0': return copy.deepcopy(self.release)
        if path.startswith('releases/42/assets'): return [{'name':k,'digest':v,'state':'uploaded'} for k,v in self.asset_map.items()]
        if path == 'releases/latest': return None if self.current is None else {'tag_name':'v'+self.current,'draft':False,'prerelease':False}
        if path == 'releases/42' and payload is not None:
            self.writes.append(payload)
            self.release.update(prerelease=payload['prerelease'], body=payload['body'])
            if payload['make_latest'] == 'true': self.current = '1.2.0'
            if self.lost: raise OSError('lost response')
            return self.release
        raise AssertionError(path)

    def test_skipped_and_lost_response_retry(self):
        self.lost = True
        self.ns['main']()
        self.assertEqual(self.current, '1.2.0')
        self.assertIn('skipped', self.release['body'])
        self.assertNotIn('\nold\n', self.release['body'])
        self.ns['main']()
        self.assertEqual(len(self.writes), 1)
        self.current = '1.3.0'
        self.ns['main']()
        self.assertEqual(self.current, '1.3.0')

    def test_older_does_not_replace_latest(self):
        self.current = '1.10.0'
        self.ns['main']()
        self.assertEqual(self.current, '1.10.0')
        self.assertEqual(self.writes[0]['make_latest'], 'false')
        self.assertNotIn('skipped', self.release['body'])

    def test_asset_and_parent_mismatches_fail(self):
        for name in self.asset_map:
            old = self.asset_map[name]
            self.asset_map[name] = 'sha256:'+'c'*64
            with self.assertRaises(ValueError): self.ns['main']()
            self.asset_map[name] = old
        self.asset_map['extra'] = digest
        with self.assertRaises(ValueError): self.ns['main']()
        del self.asset_map['extra']
        missing, value = self.asset_map.popitem()
        with self.assertRaises(ValueError): self.ns['main']()
        self.asset_map[missing] = value
        self.release['draft'] = True
        with self.assertRaises(ValueError): self.ns['main']()
        self.release['draft'] = False
        self.parent = 'd'*40
        with self.assertRaises(ValueError): self.ns['main']()
        self.assertFalse(self.writes)

    def test_stable_body_tampering_fails(self):
        self.ns['main']()
        self.release['body'] += 'tampered'
        with self.assertRaises(ValueError): self.ns['main']()
        self.assertEqual(len(self.writes), 1)

    def test_no_latest_and_missing_previous(self):
        self.current = None
        self.ns['main']()
        self.assertIn('old', self.release['body'])
        self.release.update(prerelease=True, body='draft')
        self.current = '0.9.9'
        with self.assertRaises(ValueError): self.ns['main']()


if __name__ == '__main__': unittest.main()
