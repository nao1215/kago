"""Offline contracts for approval order, failure retention and app selection."""
import importlib.util
import io
import re
import json
import socket
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import yaml

class Response(io.BytesIO):
    """A urlopen result serving fixed bytes."""
    def __enter__(self): return self
    def __exit__(self, *error): self.close()

module = importlib.util.spec_from_file_location('thirdparty_runner', Path(__file__).with_name('run.py'))
runner = importlib.util.module_from_spec(module)
module.loader.exec_module(runner)

class RunnerContracts(unittest.TestCase):
    def test_every_spec_names_its_package(self):
        # The approval metadata records the package of each app; an app
        # missing from both tables once got another app's version.
        specs = {path.name.removesuffix('.kago.yaml') for path in Path(__file__).parent.glob('*.kago.yaml')}
        tables = [runner.PACKAGES.keys(), runner.CRATES.keys(), runner.DOWNLOADS.keys()]
        self.assertEqual(set(), specs - set().union(*tables))
        for number, table in enumerate(tables):
            for other in tables[number+1:]:
                self.assertEqual(set(), table & other)

    def test_every_download_is_where_its_spec_runs_it(self):
        # The pinned version names the release in the URL, and the spec's
        # command lies below bin/thirdparty/<app> where fetch puts it.
        for name, download in runner.DOWNLOADS.items():
            with self.subTest(name):
                self.assertIn(download['version'].split()[-1], download['url'])
                document = yaml.safe_load((runner.SPECS/(name+'.kago.yaml')).read_text())
                command = (runner.SPECS/runner.argv_of(document['app'])[0]).resolve()
                self.assertTrue(command.is_relative_to(runner.BIN/name), command)
                if 'executable' in download:
                    self.assertEqual(runner.BIN/name/download['executable'], command)

    def test_workflow_builds_rust_for_every_crate(self):
        # thirdparty.yml installs the toolchain only for the apps it names.
        workflow = yaml.safe_load((runner.ROOT/'.github/workflows/thirdparty.yml').read_text())
        steps = [step for step in workflow['jobs']['app']['steps'] if 'Rust' in step.get('name', '')]
        self.assertEqual(2, len(steps))
        for step in steps:
            self.assertEqual(set(runner.CRATES), set(re.findall(r"matrix\.app == '([^']+)'", step['if'])))

    def test_fetch_unpacks_only_an_archive_with_the_pinned_digest(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = root/'source'; (source/'bin').mkdir(parents=True)
            (source/'bin'/'app').write_text('#!/bin/sh\n')
            archive = root/'app.tar.gz'
            with runner.tarfile.open(archive, 'w:gz') as tar:
                tar.add(source/'bin', arcname='./bin')
            data = archive.read_bytes()
            pinned = {'version': 'app 1', 'url': 'https://example.invalid/app.tar.gz', 'sha256': '0'*64}
            with patch.multiple(runner, BIN=root/'bin', DOWNLOADS={'app': pinned}), \
                 patch.object(runner.urllib.request, 'urlopen', side_effect=lambda *a, **k: Response(data)):
                with self.assertRaisesRegex(RuntimeError, 'does not match'):
                    runner.fetch('app')
                self.assertFalse((root/'bin'/'app').exists())
                pinned['sha256'] = runner.hashlib.sha256(data).hexdigest()
                runner.fetch('app')
                self.assertTrue((root/'bin'/'app'/'bin'/'app').is_file())
                with patch.object(runner.urllib.request, 'urlopen', side_effect=AssertionError('fetched twice')):
                    runner.fetch('app')

    def test_fetch_saves_a_lone_executable(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            data = b'\x7fELF'
            pinned = {'version': 'tool 1', 'url': 'https://example.invalid/tool', 'executable': 'bin/tool',
                      'sha256': runner.hashlib.sha256(data).hexdigest()}
            with patch.multiple(runner, BIN=root/'bin', DOWNLOADS={'tool': pinned}), \
                 patch.object(runner.urllib.request, 'urlopen', side_effect=lambda *a, **k: Response(data)):
                runner.fetch('tool')
            executable = root/'bin'/'tool'/'bin'/'tool'
            self.assertEqual(data, executable.read_bytes())
            self.assertTrue(runner.os.access(executable, runner.os.X_OK))

    def test_short_socket_directory_and_template_working_directory(self):
        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary)/('long-artifacts-'*12)
            output.mkdir()
            document = {'app': {'command': 'app', 'cwd': '${workdir}/home'}, 'scenarios': []}
            directories = []
            def fake(argv, log, timeout, environment):
                directory = Path(environment['TMPDIR'])
                directories.append(directory)
                path = directory/'kago-scenario-1234567890'/'chrome'/'SingletonSocket'
                path.parent.mkdir(parents=True)
                with socket.socket(socket.AF_UNIX) as listener:
                    listener.bind(str(path))
                return {'exit': 1, 'timeout': False, 'seconds': 0}
            with patch.object(runner, 'execute', side_effect=fake):
                runner.run_app('case', document, output, 'verify', 1)
            self.assertEqual('${workdir}/home', document['app']['cwd'])
            self.assertEqual(6, len(directories))
            self.assertTrue(all(not directory.exists() for directory in directories))

    def test_six_invocations_and_failure_does_not_stop_checks(self):
        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary)
            document = {'app': {'command': 'app', 'cwd': '${specdir}', 'fixtures': [{'path': 'page', 'from': 'fixtures/page.html'}]}, 'scenarios': []}
            calls = []
            def fake(argv, log, timeout, environment):
                calls.append(argv)
                return {'argv': [str(x) for x in argv], 'exit': 1 if len(calls) == 3 else 0, 'timeout': False, 'seconds': 1, 'log': str(log)}
            with patch.object(runner, 'execute', side_effect=fake):
                path, records = runner.run_app('case', document, output, 'verify', 1)
            self.assertEqual(6, len(calls))
            self.assertEqual(['approve']+[f'check-{n}' for n in range(1,6)], [r['phase'] for r in records])
            self.assertEqual([True]+[False]*5, [call[1:3] == ['snapshot', 'update'] for call in calls])
            self.assertEqual(1, records[2]['exit'])
            self.assertTrue(path.is_file())
            self.assertTrue(Path(document['app']['fixtures'][0]['from']).is_absolute())
            self.assertEqual(str(runner.SPECS), document['app']['cwd'])

    def test_failed_approval_is_not_published_and_missing_app_continues(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            specs = root/'specs'; specs.mkdir()
            for name in ('missing', 'ok'):
                (specs/(name+'.kago.yaml')).write_text('version: "1"')
            seen = []
            def prepare(name, output):
                seen.append(name)
                if name == 'missing': raise FileNotFoundError('missing executable')
                return {'app': {'command': 'app'}, 'scenarios': []}
            records = [{'exit': 1, 'timeout': False}]+[{'exit': 0, 'timeout': False}]*5
            with patch.multiple(runner, ROOT=root, SPECS=specs), patch.object(runner, 'versions', return_value={}), patch.object(runner, 'prepare', side_effect=prepare), patch.object(runner, 'run_app', return_value=(specs/'ok.kago.yaml', records)), patch.object(runner, 'publish_baselines') as publish:
                self.assertEqual(1, runner.main(['--verify']))
            self.assertEqual(['missing', 'ok'], seen)
            publish.assert_not_called()
            result=json.loads(next((root/'plan/verify').glob('*/summary.json')).read_text())
            self.assertEqual(['missing dependency', 'failed'], [row['status'] for row in result])

    def test_timeout_is_not_success_even_with_zero_exit(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); specs=root/'specs'; specs.mkdir()
            (specs/'case.kago.yaml').write_text('version: "1"')
            with patch.multiple(runner, ROOT=root, SPECS=specs), patch.object(runner, 'versions', return_value={}), patch.object(runner, 'prepare', return_value={}), patch.object(runner, 'run_app', return_value=(specs/'case.kago.yaml', [{'exit': 0, 'timeout': True}])), patch.object(runner, 'publish_baselines') as publish:
                self.assertEqual(1, runner.main(['--verify', '--app', 'case']))
                publish.assert_not_called()

    def test_bad_reports_retain_all_six_attempts(self):
        for content in (None, '{', '[]', '[{}]'):
            with self.subTest(report=content), tempfile.TemporaryDirectory() as temporary:
                output = Path(temporary)
                document = {'app': {'command': 'app'}, 'scenarios': [{'name': 'case'}]}
                def fake(argv, log, timeout, environment):
                    if content is not None:
                        artifact = Path(argv[argv.index('--artifacts-dir')+1])
                        artifact.mkdir(parents=True)
                        (artifact/'report.json').write_text(content)
                    return {'exit': 0, 'timeout': False, 'seconds': 0}
                with patch.object(runner, 'execute', side_effect=fake):
                    _, records = runner.run_app('case', document, output, 'verify', 1)
                self.assertEqual(6, len(records))
                self.assertTrue(all(not record['report_valid'] for record in records))

    def test_success_publishes_only_owned_baselines_after_five_checks(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); specs = root/'specs'; specs.mkdir()
            (specs/'case.kago.yaml').write_text('# Approved-with: pending\nversion: "1"\n')
            old = specs/'__screens__/linux-x11-100x100/case'; old.mkdir(parents=True)
            (old/'obsolete.png').write_bytes(b'old')
            unrelated = old.parent/'unrelated'; unrelated.mkdir()
            (unrelated/'retained.png').write_bytes(b'unchanged')
            calls = []
            def fake(argv, log, timeout, environment):
                calls.append(argv)
                artifact = Path(argv[argv.index('--artifacts-dir')+1]); artifact.mkdir(parents=True)
                (artifact/'report.json').write_text(json.dumps([{'name': 'case', 'duration_ns': 1}]))
                if argv[1:3] == ['snapshot', 'update']:
                    baseline = Path(argv[-1]).parent/'__screens__/linux-x11-100x100/case'
                    baseline.mkdir(parents=True); (baseline/'shot.png').write_bytes(b'new')
                self.assertFalse((old/'shot.png').exists())
                return {'exit': 0, 'timeout': False, 'seconds': 0}
            metadata = {'app': 'case', 'package': 'app 1.0'}
            document = {'app': {'command': 'app'}, 'scenarios': [{'name': 'case'}]}
            with patch.multiple(runner, ROOT=root, SPECS=specs), patch.object(runner, 'versions', return_value=metadata), patch.object(runner, 'prepare', return_value=document), patch.object(runner, 'execute', side_effect=fake):
                self.assertEqual(0, runner.main(['--verify']))
            self.assertEqual(6, len(calls))
            self.assertEqual(b'new', (old/'shot.png').read_bytes())
            self.assertFalse((old/'obsolete.png').exists())
            self.assertEqual(b'unchanged', (unrelated/'retained.png').read_bytes())
            self.assertIn('# Approved-with: app 1.0', (specs/'case.kago.yaml').read_text())

    def approve(self, root, check_error=None, approve_exit=0):
        """Run main(['--approve']) on one scenario whose shifted check fails with check_error."""
        specs = root/'specs'; specs.mkdir()
        zoneinfo = root/'zoneinfo'; (zoneinfo/runner.SHIFTED_TZ).parent.mkdir(parents=True)
        (zoneinfo/runner.SHIFTED_TZ).write_bytes(b'TZif')
        (specs/'case.kago.yaml').write_text('# Approved-with: pending\nversion: "1"\n')
        old = specs/'__screens__/linux-x11-100x100/case'; old.mkdir(parents=True)
        (old/'shot.png').write_bytes(b'host')
        calls = []
        def fake(argv, log, timeout, environment):
            spec = yaml.safe_load(Path(argv[-1]).read_text())
            calls.append((argv, dict(environment), spec))
            staged = Path(argv[-1]).parent/'__screens__'
            # kago rejects two specs of one directory that define one scenario.
            self.assertEqual([Path(argv[-1]).name], [p.name for p in Path(argv[-1]).parent.glob('*.kago.yaml')])
            artifact = Path(argv[argv.index('--artifacts-dir')+1]); artifact.mkdir(parents=True)
            if argv[1:3] == ['snapshot', 'update']:
                self.assertFalse(staged.exists())
                (artifact/'report.json').write_text(json.dumps([{'name': 'case', 'duration_ns': 1}, {'name': 'other', 'duration_ns': 1}]))
                (staged/'linux-x11-100x100/case').mkdir(parents=True)
                (staged/'linux-x11-100x100/case/shot.png').write_bytes(b'ci')
                return {'exit': approve_exit, 'timeout': False, 'seconds': 0}
            # The shifted check compares with this approval's images, not the committed ones.
            self.assertEqual(b'ci', (staged/'linux-x11-100x100/case/shot.png').read_bytes())
            (artifact/'report.json').write_text(json.dumps([{'name': 'case', 'duration_ns': 1, 'error': check_error}, {'name': 'other', 'duration_ns': 1}]))
            return {'exit': 1 if check_error else 0, 'timeout': False, 'seconds': 0}
        document = {'app': {'command': 'app', 'env': {'TZ': 'UTC', 'LANG': 'C.UTF-8'}},
                    'scenarios': [{'name': 'case', 'app': {'env': {'TZ': 'UTC'}}}, {'name': 'other', 'app': {'env': {'HOME': 'h'}}}]}
        with patch.multiple(runner, ROOT=root, SPECS=specs, ZONEINFO=zoneinfo), patch.dict(runner.os.environ, {'TZ': 'UTC'}), patch.object(runner, 'versions', return_value={'app': 'case', 'package': 'app 2.0'}), patch.object(runner, 'prepare', return_value=document), patch.object(runner, 'execute', side_effect=fake):
            code = runner.main(['--approve'])
        return code, calls, old/'shot.png', specs/'case.kago.yaml'

    def test_approve_checks_once_under_a_shifted_time_zone_and_publishes(self):
        with tempfile.TemporaryDirectory() as temporary:
            code, calls, shot, spec = self.approve(Path(temporary))
            self.assertEqual(0, code)
            self.assertEqual([['snapshot', 'update'], ['run', '--parallel']], [argv[1:3] for argv, _, _ in calls])
            self.assertEqual(['UTC', runner.SHIFTED_TZ], [environment['TZ'] for _, environment, _ in calls])
            # Every spec pins TZ in app.env, which wins over kago's environment.
            approved, shifted = calls[0][2], calls[1][2]
            self.assertEqual(('UTC', 'UTC'), (approved['app']['env']['TZ'], approved['scenarios'][0]['app']['env']['TZ']))
            self.assertEqual({'TZ': runner.SHIFTED_TZ, 'LANG': 'C.UTF-8'}, shifted['app']['env'])
            self.assertEqual({'TZ': runner.SHIFTED_TZ}, shifted['scenarios'][0]['app']['env'])
            self.assertEqual({'HOME': 'h'}, shifted['scenarios'][1]['app']['env'])
            # A clock changes few pixels, so the shifted check allows none beyond the channel delta.
            self.assertNotIn('threshold', approved)
            self.assertEqual({'percent': 0}, shifted['threshold'])
            self.assertEqual(b'ci', shot.read_bytes())
            self.assertIn('# Approved-with: app 2.0', spec.read_text())

    def test_shifted_spec_keeps_a_percentage_the_spec_sets(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary)/'spec'/'case.kago.yaml'; path.parent.mkdir()
            document = {'threshold': {'channel': 10, 'percent': 0.2}, 'app': {'command': 'app'}, 'scenarios': [{'name': 'case'}]}
            shifted = yaml.safe_load(runner.shifted_spec(path, document).read_text())
            self.assertEqual({'channel': 10, 'percent': 0.2}, shifted['threshold'])
            self.assertEqual({'TZ': runner.SHIFTED_TZ}, shifted['app']['env'])
            self.assertNotIn('env', document['app'])

    def test_approval_whose_images_change_with_the_time_zone_is_not_published(self):
        # An unmasked clock passes a check run right after the approval in the
        # same zone; under another zone it reads differently and must fail.
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            code, calls, shot, spec = self.approve(root, check_error='editor: 0.41% changed exceeds 0%')
            self.assertEqual(1, code)
            self.assertEqual(2, len(calls))
            self.assertEqual(b'host', shot.read_bytes())
            self.assertIn('# Approved-with: pending', spec.read_text())
            summary = json.loads(next((root/'plan/verify').glob('*/summary.json')).read_text())
            self.assertEqual('failed', summary[0]['status'])
            shifted = summary[0]['runs'][1]
            self.assertEqual((runner.SHIFTED_PHASE, runner.SHIFTED_TZ), (shifted['phase'], shifted['tz']))
            self.assertEqual('editor: 0.41% changed exceeds 0%', shifted['scenarios'][0]['error'])

    def test_failed_approval_skips_the_shifted_check(self):
        with tempfile.TemporaryDirectory() as temporary:
            code, calls, shot, _ = self.approve(Path(temporary), approve_exit=1)
            self.assertEqual(1, code)
            self.assertEqual([['snapshot', 'update']], [argv[1:3] for argv, _, _ in calls])
            self.assertEqual(b'host', shot.read_bytes())

    def test_approval_without_the_shifted_zone_runs_nothing(self):
        # Without the zone file the C library would run the check in UTC and prove nothing.
        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary)
            document = {'app': {'command': 'app'}, 'scenarios': [{'name': 'case'}]}
            with patch.object(runner, 'ZONEINFO', output/'none'), patch.object(runner, 'execute') as execute:
                with self.assertRaises(FileNotFoundError):
                    runner.run_app('case', document, output, 'approve', 1)
                execute.assert_not_called()

    def test_check_and_verify_keep_the_host_time_zone(self):
        with patch.dict(runner.os.environ, {'TZ': 'UTC'}):
            for mode in ('check', 'verify'):
                with self.subTest(mode=mode):
                    self.assertNotIn(runner.SHIFTED_PHASE, runner.phases(mode))
                    self.assertEqual({'UTC'}, {runner.phase_environment(phase)['TZ'] for phase in runner.phases(mode)})

    def test_check_compares_with_committed_baselines_once(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); specs = root/'specs'; specs.mkdir()
            (specs/'case.kago.yaml').write_text('version: "1"\n')
            old = specs/'__screens__/linux-x11-100x100/case'; old.mkdir(parents=True)
            (old/'shot.png').write_bytes(b'committed')
            calls = []
            def fake(argv, log, timeout, environment):
                calls.append(argv)
                self.assertTrue((Path(argv[-1]).parent/'__screens__/linux-x11-100x100/case/shot.png').is_file())
                return {'exit': 0, 'timeout': False, 'seconds': 0}
            document = {'app': {'command': 'app'}, 'scenarios': [{'name': 'case'}]}
            with patch.object(runner, 'SPECS', specs), patch.object(runner, 'execute', side_effect=fake):
                _, records = runner.run_app('case', document, root/'out', 'check', 1)
            self.assertEqual(['check'], [record['phase'] for record in records])
            self.assertEqual(['run'], calls[0][1:2])
            self.assertEqual(['--parallel', '1'], calls[0][2:4])

    def test_check_runs_the_scenarios_it_is_asked_to_at_once(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); specs = root/'specs'; specs.mkdir()
            (specs/'case.kago.yaml').write_text('version: "1"\n')
            calls = []
            def fake(argv, log, timeout, environment):
                calls.append(argv)
                return {'exit': 0, 'timeout': False, 'seconds': 0}
            document = {'app': {'command': 'app'}, 'scenarios': [{'name': 'case'}]}
            with patch.object(runner, 'SPECS', specs), patch.object(runner, 'execute', side_effect=fake):
                runner.run_app('case', document, root/'out', 'check', 1, 'x11', 4)
            self.assertEqual(['--parallel', '4'], calls[0][2:4])

    def test_known_failures_name_existing_scenarios_with_reasons(self):
        document = yaml.safe_load((runner.SPECS/'known_failures.yaml').read_text())
        self.assertEqual(1, document['version'])
        seen = set()
        for entry in document['failures']:
            with self.subTest(entry=entry):
                self.assertLessEqual(set(entry), {'app', 'scenario', 'reason', 'intermittent', 'display'})
                self.assertIn(entry.get('display', 'x11'), ('x11', 'wayland'))
                spec = runner.SPECS/(entry['app']+'.kago.yaml')
                self.assertTrue(spec.is_file(), 'no spec for '+entry['app'])
                names = [scenario['name'] for scenario in yaml.safe_load(spec.read_text())['scenarios']]
                self.assertIn(entry['scenario'], names)
                self.assertGreaterEqual(len(entry.get('reason', '').strip()), 20)
                key = (entry.get('display', 'x11'), entry['scenario'])
                self.assertNotIn(key, seen)
                seen.add(key)

    def test_known_failures_apply_to_their_display(self):
        # An entry without a display is an X11 one, so a Wayland failure needs its own entry.
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary)/'known_failures.yaml'
            path.write_text('version: 1\nfailures:\n'
                            '- {app: case, scenario: a, reason: fails under X11 for a reason}\n'
                            '- {app: case, scenario: b, display: wayland, reason: fails under Wayland for a reason}\n')
            self.assertEqual({'a'}, set(runner.known_failures(path)))
            self.assertEqual({'b'}, set(runner.known_failures(path, 'wayland')))

    def test_run_passes_the_display_to_kago(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); specs = root/'specs'; specs.mkdir()
            calls = []
            def fake(argv, log, timeout, environment):
                calls.append(argv)
                return {'exit': 0, 'timeout': False, 'seconds': 0}
            document = {'app': {'command': 'app'}, 'scenarios': [{'name': 'case'}]}
            with patch.object(runner, 'SPECS', specs), patch.object(runner, 'execute', side_effect=fake):
                runner.run_app('case', document, root/'out', 'check', 1, 'wayland')
            self.assertEqual('wayland', calls[0][calls[0].index('--display')+1])

    def test_wayland_approvals_name_specs(self):
        # thirdparty.yml runs an app on Wayland when it has a Wayland approval record.
        for path in (runner.SPECS/'__screens__'/'approval-metadata').glob('*.wayland.json'):
            with self.subTest(path.name):
                metadata = json.loads(path.read_text())
                self.assertEqual('wayland', metadata['display'])
                self.assertEqual(path.name, runner.metadata_name(metadata))
                self.assertTrue((runner.SPECS/(metadata['app']+'.kago.yaml')).is_file())

    def test_approval_metadata_is_kept_per_display(self):
        # A Wayland approval must not overwrite the X11 record of the same app.
        self.assertEqual('case.json', runner.metadata_name({'app': 'case', 'display': 'x11'}))
        self.assertEqual('case.json', runner.metadata_name({'app': 'case'}))
        self.assertEqual('case.wayland.json', runner.metadata_name({'app': 'case', 'display': 'wayland'}))

    def test_known_failures_judge_expected_stale_and_unexpected(self):
        known = {'a': {'reason': 'x'}, 'b': {'reason': 'x', 'intermittent': True}}
        cases = [
            ({'a', 'b'}, {'a', 'b'}, 'expected failure'),
            ({'a'}, {'a'}, 'expected failure'),
            ({'a'}, set(), 'failed'),          # a passed: stale entry
            ({'a', 'b'}, {'a', 'c'}, 'failed'),  # c is not listed
            ({'b'}, set(), 'passed'),            # intermittent entry may pass
            (set(), set(), 'passed'),
        ]
        for listed, failing, status in cases:
            with self.subTest(listed=listed, failing=failing):
                row = {}
                runner.judge(row, ['a', 'b', 'c'], failing, {k: known[k] for k in listed})
                self.assertEqual(status, row['status'])
        row = {}
        runner.judge(row, ['a', 'b', 'c'], set(), {'a': known['a']})
        self.assertEqual(['a'], row['stale_known_failures'])

    def test_unreadable_report_counts_every_scenario_as_failed(self):
        document = {'scenarios': [{'name': 'a'}, {'name': 'b'}]}
        self.assertEqual({'a', 'b'}, runner.failing_scenarios(document, [{'exit': 4, 'timeout': False}]))
        self.assertEqual({'a', 'b'}, runner.failing_scenarios(document, [{'exit': 0, 'timeout': True, 'scenarios': []}]))
        record = {'exit': 1, 'timeout': False, 'scenarios': [{'name': 'a', 'error': 'diff'}, {'name': 'b'}]}
        self.assertEqual({'a'}, runner.failing_scenarios(document, [record]))
        record = {'exit': 1, 'timeout': False, 'scenarios': [{'name': 'a'}]}
        self.assertEqual({'b'}, runner.failing_scenarios(document, [record]))

    def test_check_run_exits_zero_for_expected_failures_only(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); specs = root/'specs'; specs.mkdir()
            (specs/'case.kago.yaml').write_text('version: "1"')
            (specs/'known_failures.yaml').write_text('version: 1\nfailures:\n- {app: case, scenario: broken, reason: a reason long enough here}\n')
            document = {'app': {'command': 'app'}, 'scenarios': [{'name': 'broken'}, {'name': 'fine'}]}
            record = {'exit': 1, 'timeout': False, 'report_valid': False,
                      'scenarios': [{'name': 'broken', 'error': 'diff'}, {'name': 'fine'}]}
            with patch.multiple(runner, ROOT=root, SPECS=specs), patch.object(runner, 'versions', return_value={}), patch.object(runner, 'prepare', return_value=document), patch.object(runner, 'run_app', return_value=(specs/'case.kago.yaml', [record])):
                self.assertEqual(0, runner.main([]))
                record['scenarios'] = [{'name': 'broken'}, {'name': 'fine'}]
                record['exit'] = 0; record['report_valid'] = True
                self.assertEqual(1, runner.main([]))

if __name__ == '__main__': unittest.main()
