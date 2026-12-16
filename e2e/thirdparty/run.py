#!/usr/bin/env python3
"""Build and run third-party specs; GUI execution is always explicit."""
import argparse
import copy
import datetime
import hashlib
import json
import os
from pathlib import Path
import shlex
import shutil
import signal
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.request

import yaml

ROOT = Path(__file__).resolve().parents[2]
SPECS = Path(__file__).resolve().parent
BIN = ROOT / 'bin/thirdparty'
PACKAGES = {
    'gtk4-demo': 'gtk-4-examples', 'gtk3-demo': 'gtk-3-examples',
    'qt6-gallery': 'qt6-base-examples', 'qt6-dialogs': 'qt6-base-examples',
    'qt6-widget-gallery': 'qt6-base-examples',
    'tk-widgets': 'tk8.6-doc', 'wxpython': 'python3-wxgtk4.0',
    'swing': 'default-jdk', 'sdl2': 'libsdl2-dev', 'sdl2-testmouse': 'libsdl2-tests',
    'sdl2-testime': 'libsdl2-tests',
    'gnome-calculator': 'gnome-calculator', 'gnome-text-editor': 'gnome-text-editor',
    'gedit': 'gedit', 'featherpad': 'featherpad', 'xeyes': 'x11-apps',
    'code': 'code', 'google-chrome': 'google-chrome-stable', 'gimp': 'gimp',
    'jedit': 'jedit', 'libreoffice-writer': 'libreoffice-writer', 'inkscape': 'inkscape',
    'kate': 'kate',
}
# The apps built with cargo from a pinned crate rather than installed by apt.
CRATES = {'egui': 'egui 0.31.1 / eframe 0.31.1', 'iced': 'iced 0.13.1'}
# The apps taken from a vendor's release, pinned by its digest, and put under
# bin/thirdparty/<app>: a .tar.gz is unpacked there, and a lone executable is
# saved as its 'executable' path. They run on CI only.
DOWNLOADS = {
    'halloy': {
        'version': 'halloy 2026.10.1',
        'url': 'https://github.com/squidowl/halloy/releases/download/2026.10.1/halloy-2026.10.1-x86_64-linux.tar.gz',
        'sha256': '98c24a195bcb8c5f1038a1f275f282b63f67842589d3c624c5a4b996c047bf15',
    },
    'rerun': {
        'version': 'rerun 0.46.0',
        'url': 'https://github.com/rerun-io/rerun/releases/download/0.46.0/rerun-cli-0.46.0-x86_64-unknown-linux-gnu',
        'sha256': '84f97ca27ca8b9089568586d524a16864d187d700b03882e4d8a7953a19ed8eb',
        'executable': 'bin/rerun',
    },
}


# The check that follows an approval runs the application under this time zone,
# 12:45 or 13:45 ahead of the runner's UTC and so off by both hours and
# minutes: a clock or date left outside the masks reads differently and fails
# the approval while it runs, not hours later in an unrelated pull request.
# The approval itself keeps the spec's zone. Every spec pins TZ in app.env,
# which kago applies over its own environment, so the check runs a copy of
# the staged spec whose app.env names this zone (see shifted_spec).
SHIFTED_TZ = 'Pacific/Chatham'
SHIFTED_PHASE = 'check-shifted-tz'
ZONEINFO = Path('/usr/share/zoneinfo')


def argv_of(app):
    """Tokenize an app command as kago does, with ${specdir} resolved."""
    return shlex.split(app['command'].replace('${specdir}', str(SPECS)))


def available(command):
    if '/' in command:
        path = Path(command)
        if not path.is_absolute(): path = SPECS / path
        return path.is_file() and os.access(path, os.X_OK)
    return shutil.which(command) is not None


def execute(argv, log, timeout, environment=None):
    log.parent.mkdir(parents=True, exist_ok=True)
    start = time.monotonic()
    timed_out = False
    with log.open('w') as output:
        child = subprocess.Popen([str(x) for x in argv], cwd=ROOT, env=environment,
                                 stdout=output, stderr=subprocess.STDOUT, start_new_session=True)
        try:
            code = child.wait(timeout=timeout)
        except (subprocess.TimeoutExpired, KeyboardInterrupt) as error:
            # This process group belongs to this invocation, never to the host session.
            os.killpg(child.pid, signal.SIGINT)
            try:
                code = child.wait(timeout=20)
            except subprocess.TimeoutExpired:
                os.killpg(child.pid, signal.SIGKILL)
                code = child.wait()
            if isinstance(error, KeyboardInterrupt): raise
            timed_out = True
    return {'argv': [str(x) for x in argv], 'exit': code, 'timeout': timed_out,
            'seconds': time.monotonic()-start, 'log': str(log)}


def query(argv):
    return subprocess.run(argv, capture_output=True, text=True, timeout=30, check=True).stdout.strip()


def versions(name, display='x11'):
    result = {'app': name, 'approved': False, 'platform': sys.platform, 'display': display,
              'locale': 'C.UTF-8', 'gtk_theme': 'Adwaita:light', 'qt_style': 'Fusion'}
    package = PACKAGES.get(name)
    if package:
        try:
            result['package'] = query(['dpkg-query', '-W', '-f=${Package} ${Version}', package])
        except (OSError, subprocess.SubprocessError):
            result['package'] = 'not installed: ' + package
    elif name in CRATES:
        result['package'] = CRATES[name]
    elif name in DOWNLOADS:
        result['package'] = DOWNLOADS[name]['version']
    else:
        raise SystemExit(f'{name}: add its package to PACKAGES, CRATES or DOWNLOADS in run.py')
    if name == 'swing':
        try: result['compiler'] = query(['javac', '-version'])
        except (OSError, subprocess.SubprocessError): result['compiler'] = 'unavailable'
    result['spec_sha256'] = hashlib.sha256((SPECS / (name+'.kago.yaml')).read_bytes()).hexdigest()
    compositor = ['labwc', 'xwayland'] if display == 'x11' else ['sway']
    try:
        result['rendering_packages'] = query(['dpkg-query', '-W', '-f=${Package} ${Version}\n',
                                             *compositor, 'fonts-noto-cjk', 'libgl1-mesa-dri'])
    except (OSError, subprocess.SubprocessError):
        result['rendering_packages'] = 'unavailable'
    return result


def build_commands(name):
    fixture = SPECS / 'fixtures'
    if name == 'swing':
        return [['javac', '-d', BIN, fixture / 'SwingProbe.java', fixture / 'SwingSplash.java']]
    if name == 'sdl2':
        flags = shlex.split(query(['sdl2-config', '--cflags', '--libs']))
        return [['cc', '-std=c11', '-Wall', '-Wextra', '-Werror', fixture / 'sdl.c', '-o', BIN / 'sdl2', *flags]]
    if name == 'qt6-gallery':
        flags = shlex.split(query(['pkg-config', '--cflags', '--libs', 'Qt6Widgets']))
        gallery = Path('/usr/lib/x86_64-linux-gnu/qt6/examples/widgets/gallery')
        moc = Path(query(['qtpaths6', '--query', 'QT_HOST_LIBEXECS'])) / 'moc'
        generated = BIN / 'moc_widgetgallery.cpp'
        return [[moc, gallery / 'widgetgallery.h', '-o', generated],
                ['c++', '-std=c++17', '-Wall', '-Wextra', '-Werror', '-I'+str(gallery),
                 fixture / 'qt6.cpp', gallery / 'widgetgallery.cpp', generated,
                 '-o', BIN / 'qt6-probe', *flags]]
    if name in CRATES:
        return [['cargo', 'build', '--locked', '--release', '--manifest-path', fixture / 'rust/Cargo.toml', '-j', '4']]
    if name == 'wxpython':
        return [['/usr/bin/python3', '-c', f'import sys; sys.path.insert(0, {str(fixture)!r}); import wx; print(wx.version())']]
    if name in ('gtk4-demo', 'gtk3-demo'):
        version = '4.0' if name == 'gtk4-demo' else '3.0'
        return [['/usr/bin/python3', '-c', f'import gi; gi.require_version("Gtk", "{version}"); from gi.repository import Gtk']]
    if name == 'tk-widgets':
        return [['/usr/bin/python3', '-c', 'import tkinter']]
    return []


def fetch(name):
    """Unpack the pinned release archive of name under BIN, once its digest matches."""
    download = DOWNLOADS[name]
    destination = BIN / name
    stamp = destination / '.sha256'
    if stamp.is_file() and stamp.read_text().strip() == download['sha256']: return
    if not download['url'].startswith('https://'): raise ValueError(name+': the archive URL must use https')
    with tempfile.TemporaryFile() as archive:
        # Hash while writing, so a large executable is held on disk once, never in memory.
        digest = hashlib.sha256()
        with urllib.request.urlopen(download['url'], timeout=120) as response:
            while chunk := response.read(1 << 20):
                digest.update(chunk); archive.write(chunk)
        digest = digest.hexdigest()
        if digest != download['sha256']:
            raise RuntimeError(f'{name}: archive sha256 {digest} does not match the pinned {download["sha256"]}')
        archive.seek(0)
        shutil.rmtree(destination, ignore_errors=True)
        destination.mkdir(parents=True)
        if 'executable' in download:
            executable = destination / download['executable']
            executable.parent.mkdir(parents=True, exist_ok=True)
            with executable.open('wb') as output:
                shutil.copyfileobj(archive, output)
            executable.chmod(0o755)
        else:
            with tarfile.open(fileobj=archive, mode='r:gz') as tar:
                tar.extractall(destination, filter='data')
    stamp.write_text(digest+'\n')


def prepare(name, output):
    BIN.mkdir(parents=True, exist_ok=True)
    if name not in ('sdl2', 'xeyes') and not Path('/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc').is_file():
        raise FileNotFoundError('install fonts-noto-cjk for Japanese glyph coverage')
    if name == 'featherpad' and not query(['dpkg-query', '-W', '-f=${Version}', 'featherpad']).startswith('1.6.3'):
        raise RuntimeError('this spec requires FeatherPad 1.6.3')
    commands = build_commands(name)
    for number, argv in enumerate(commands):
        environment = dict(os.environ)
        environment['CARGO_HOME'] = str(Path(os.environ.get('CARGO_HOME', Path.home()/'.cache/kago-thirdparty-cargo')))
        environment['CARGO_TARGET_DIR'] = str(BIN / 'rust')
        record = execute(argv, output / f'build-{number}.log', 1200, environment)
        (output / f'build-{number}.json').write_text(json.dumps(record, indent=2)+'\n')
        if record['exit'] or record['timeout']:
            raise RuntimeError(f'build failed; see {record["log"]}')
    # After the cheap checks, so a host that cannot run the app downloads nothing.
    if name in DOWNLOADS: fetch(name)
    document = yaml.safe_load((SPECS / (name+'.kago.yaml')).read_text())
    apps = [document['app']] + [scenario['app'] for scenario in document['scenarios'] if 'app' in scenario]
    missing = [argv_of(app)[0] for app in apps if not available(argv_of(app)[0])]
    for app in apps:
        args = argv_of(app)[1:]
        if '--child' in args:
            command = args[args.index('--')+1]
            if not available(command): missing.append(command)
    if missing: raise FileNotFoundError('missing executable(s): '+', '.join(sorted(set(missing))))
    if name == 'tk-widgets' and not Path('/usr/share/tcltk/tk8.6/demos/widget').is_file():
        raise FileNotFoundError('install tk8.6-doc: widget demo is missing')
    return document


def phases(mode):
    """Name the kago invocations of one mode.

    check compares once; approve approves, then compares once under SHIFTED_TZ;
    verify approves, then compares five times.
    """
    return {'check': ['check'], 'approve': ['approve', SHIFTED_PHASE],
            'verify': ['approve'] + [f'check-{n}' for n in range(1, 6)]}[mode]


def phase_environment(phase):
    """Return the environment of one kago invocation.

    The shifted check gets TZ=SHIFTED_TZ too, for kago and for any process a
    spec starts without TZ in app.env; the application's zone is set in the
    staged spec (shifted_spec).
    """
    environment = dict(os.environ)
    if phase == SHIFTED_PHASE:
        if not (ZONEINFO / SHIFTED_TZ).is_file():
            # Without the zone file the C library falls back to UTC and the check proves nothing.
            raise FileNotFoundError(f'install tzdata: {ZONEINFO / SHIFTED_TZ} is missing')
        environment['TZ'] = SHIFTED_TZ
    return environment


def resolve_specdir(value):
    """Replace ${specdir} with the directory of the committed specs, in every string."""
    if isinstance(value, dict): return {key: resolve_specdir(item) for key, item in value.items()}
    if isinstance(value, list): return [resolve_specdir(item) for item in value]
    if isinstance(value, str): return value.replace('${specdir}', str(SPECS))
    return value


def staged_spec(name, document, output, fresh):
    # Resolve only paths relative to the committed specs; the workdir paths and all steps are preserved.
    document.update(resolve_specdir(document))
    for app in [document['app']] + [s['app'] for s in document['scenarios'] if 'app' in s]:
        for fixture in app.get('fixtures', []):
            if 'from' in fixture: fixture['from'] = str((SPECS / fixture['from']).resolve())
    path = output / 'spec' / (name+'.kago.yaml')
    path.parent.mkdir(parents=True, exist_ok=True)
    write_spec(path, document)
    # An approval starts from no baselines, so the staged images are this run's alone.
    if not fresh and (SPECS / '__screens__').exists():
        shutil.copytree(SPECS / '__screens__', path.parent / '__screens__')
    return path


def write_spec(path, document):
    yaml.SafeDumper.ignore_aliases = lambda self, value: True
    path.write_text(yaml.safe_dump(document, sort_keys=False, allow_unicode=True))


def shifted_spec(path, document):
    """Stage a copy of document whose application runs under SHIFTED_TZ, with path's images.

    app.env wins over kago's own environment and a scenario's env merges over
    the suite's, so the zone replaces TZ in the suite's env and in every
    scenario env that names it. A clock is a few characters: one time drew
    106 changed pixels over another in a 821x374 dialog, 0.035 percent, under
    the default 0.05, so the copy allows no changed pixel beyond the channel
    delta unless the spec sets its own percentage. The copy lives in a
    directory of its own, as kago rejects two spec files of one directory
    defining one scenario, and holds a copy of the images path approved.
    """
    shifted = copy.deepcopy(document)
    shifted.setdefault('threshold', {}).setdefault('percent', 0)
    shifted['app'].setdefault('env', {})['TZ'] = SHIFTED_TZ
    for scenario in shifted['scenarios']:
        env = scenario.get('app', {}).get('env', {})
        if 'TZ' in env: env['TZ'] = SHIFTED_TZ
    destination = path.parent.with_name(path.parent.name+'-'+SHIFTED_PHASE) / path.name
    destination.parent.mkdir(parents=True, exist_ok=True)
    write_spec(destination, shifted)
    if (path.parent / '__screens__').exists():
        shutil.copytree(path.parent / '__screens__', destination.parent / '__screens__')
    return destination


def run_app(name, document, output, mode, timeout, display='x11', parallel=1):
    selected = phases(mode)
    # Before the approval, so a host without the shifted zone spends no run on it.
    environments = {phase: phase_environment(phase) for phase in selected}
    path = staged_spec(name, document, output, selected[0] == 'approve')
    records = []
    for phase in selected:
        # The shifted check compares with this approval's images; without them it has nothing to say.
        if phase == SHIFTED_PHASE and not all(passed_record(record) for record in records): break
        artifact = output / phase
        command = ['snapshot', 'update'] if phase == 'approve' else ['run']
        spec = shifted_spec(path, document) if phase == SHIFTED_PHASE else path
        argv = [ROOT / 'bin/kago', *command, '--parallel', str(parallel), '--keep-shots', '--debug-steps', '--display', display, '--artifacts-dir', artifact, spec]
        environment = environments[phase]
        # Keep both application profiles and their singleton sockets below Unix path limits.
        with tempfile.TemporaryDirectory(prefix='kago-tp-', dir='/tmp') as temporary:
            environment['TMPDIR'] = temporary
            record = execute(argv, output / (phase+'.log'), timeout, environment)
        record['phase'] = phase
        if 'TZ' in environment: record['tz'] = environment['TZ']
        record['report_valid'] = False
        report = artifact / 'report.json'
        if report.is_file():
            try:
                results = json.loads(report.read_text())
                record['scenarios'] = [{'name': r['name'], 'error': r.get('error'), 'duration_ns': r['duration_ns']} for r in results]
                expected = sorted(scenario['name'] for scenario in document['scenarios'])
                record['report_valid'] = bool(expected) and sorted(r['name'] for r in results) == expected and all(not r.get('error') for r in results)
            except (OSError, ValueError, KeyError, TypeError) as error:
                record['report_error'] = str(error)
        records.append(record)
        (output / 'commands.json').write_text(json.dumps(records, indent=2)+'\n')
        print(f'{name} {phase}: exit={record["exit"]}, timeout={record["timeout"]}, {record["seconds"]:.2f}s', flush=True)
        if phase == SHIFTED_PHASE and not passed_record(record):
            for scenario in record.get('scenarios', []):
                if scenario['error']:
                    print(f'{name} {phase}: {scenario["name"]}: under TZ={SHIFTED_TZ}: {scenario["error"]}', flush=True)
            print(f'{name}: the approved images changed under another time zone: mask the time or date they show, '
                  'or, for a frame that differs from run to run, give the shot its own threshold', flush=True)
    return path, records


def passed_record(record):
    """Report whether one kago invocation ended in time, with success and a complete report."""
    return record['exit'] == 0 and not record['timeout'] and record.get('report_valid', False)


def publish_baselines(path, metadata):
    source = path.parent / '__screens__'
    if not source.exists(): raise RuntimeError('approval created no baseline images')
    for scenario in source.glob('*/*'):
        if not scenario.is_dir(): continue
        destination = SPECS / '__screens__' / scenario.relative_to(source)
        destination.mkdir(parents=True, exist_ok=True)
        for old in destination.glob('*.png'):
            if not (scenario / old.name).exists(): old.unlink()
        shutil.copytree(scenario, destination, dirs_exist_ok=True)
    metadata['approved'] = True
    destination = SPECS / '__screens__' / 'approval-metadata'
    destination.mkdir(parents=True, exist_ok=True)
    (destination / metadata_name(metadata)).write_text(json.dumps(metadata, indent=2)+'\n')
    spec = SPECS / (metadata['app']+'.kago.yaml')
    lines = spec.read_text().splitlines()
    spec.write_text('\n'.join('# Approved-with: '+metadata['package'] if line.startswith('# Approved-with:') else line for line in lines)+'\n')


def metadata_name(metadata):
    """Name the approval metadata of one app on one display; X11 keeps the bare name."""
    display = metadata.get('display', 'x11')
    return metadata['app']+('.json' if display == 'x11' else '.'+display+'.json')


def known_failures(path, display='x11'):
    """Map each scenario expected to fail in check mode on display to its entry.

    An entry without a display applies to x11.
    """
    if not path.is_file(): return {}
    document = yaml.safe_load(path.read_text()) or {}
    return {entry['scenario']: entry for entry in document.get('failures') or []
            if entry.get('display', 'x11') == display}


def failing_scenarios(document, records):
    """Name the scenarios that failed; without a readable report every scenario counts as failed."""
    names = {scenario['name'] for scenario in document['scenarios']}
    if len(records) != 1 or records[0]['timeout'] or 'scenarios' not in records[0]:
        return names
    reported = {result['name']: result for result in records[0]['scenarios']}
    failed = {name for name in names if name not in reported or reported[name].get('error')}
    return failed if failed or records[0]['exit'] == 0 else names


def judge(row, scenarios, failing, known):
    """Set a check-mode status from the failing scenarios and the known-failure list.

    A known failure that fails is expected; one that passes is stale unless it is
    marked intermittent, so the list cannot outlive the problem it records.
    """
    expected = {name for name in scenarios if name in known}
    unexpected = sorted(failing - expected)
    stale = sorted(name for name in expected - failing if not known[name].get('intermittent'))
    if unexpected: row['unexpected_failures'] = unexpected
    if stale: row['stale_known_failures'] = stale
    if failing & expected: row['expected_failures'] = sorted(failing & expected)
    if unexpected or stale: row['status'] = 'failed'
    elif failing: row['status'] = 'expected failure'
    else: row['status'] = 'passed'
    for name in stale:
        print(f'{name}: passed; remove it from known_failures.yaml', flush=True)
    for name in unexpected:
        print(f'{name}: unexpected failure', flush=True)


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument('--app', default='', help='one spec stem, or all specs when empty')
    modes = parser.add_mutually_exclusive_group()
    modes.add_argument('--verify', action='store_true', help='approve in staging, then run five checks')
    modes.add_argument('--approve', action='store_true', help='approve in staging, compare once under a shifted time zone, then publish (CI approval image)')
    parser.add_argument('--prepare-only', action='store_true', help='build/check dependencies without a display')
    parser.add_argument('--list', action='store_true', help='list selected specs and package versions without launching')
    parser.add_argument('--timeout', type=int, default=600, help='seconds per kago invocation')
    parser.add_argument('--display', choices=('x11', 'wayland'), default='x11', help='the Linux display server kago drives')
    parser.add_argument('--parallel', type=int, default=1, help='scenarios of one spec kago runs at a time')
    args = parser.parse_args(argv)
    specs = {p.stem.removesuffix('.kago'): p for p in SPECS.glob('*.kago.yaml')}
    if args.app and args.app not in specs: parser.error('unknown application: '+args.app)
    names = [args.app] if args.app else sorted(specs)
    mode = 'verify' if args.verify else 'approve' if args.approve else 'check'
    if args.list:
        print(json.dumps([versions(name, args.display) for name in names], indent=2)); return 0
    parent = ROOT / 'plan/verify'; parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix=datetime.datetime.now().strftime('thirdparty-%Y%m%d-%H%M%S-'), dir=parent))
    print('Artifacts: '+str(output), flush=True)
    known = known_failures(SPECS / 'known_failures.yaml', args.display) if mode == 'check' else {}
    summary = []
    for name in names:
        app_output = output / name; app_output.mkdir()
        metadata = versions(name, args.display); row = {'app': name, 'versions': metadata}
        try:
            document = prepare(name, app_output)
            if args.prepare_only:
                row['status'] = 'prepared (GUI not run)'
            else:
                path, records = run_app(name, document, app_output, mode, args.timeout, args.display, args.parallel)
                passed = len(records) == len(phases(mode)) and all(passed_record(record) for record in records)
                row.update(status='passed' if passed else 'failed', runs=records)
                if mode != 'check' and passed: publish_baselines(path, metadata)
                if mode == 'check':
                    scenarios = [scenario['name'] for scenario in document['scenarios']]
                    judge(row, scenarios, set() if passed else failing_scenarios(document, records), known)
        except (FileNotFoundError, subprocess.CalledProcessError) as error:
            row.update(status='missing dependency', error=str(error))
        except (OSError, RuntimeError, ValueError) as error:
            row.update(status='failed', error=str(error))
        summary.append(row)
        (output / 'summary.json').write_text(json.dumps(summary, indent=2)+'\n')
        print(name+': '+row['status']+(' — '+row['error'] if 'error' in row else ''), flush=True)
    return int(any(row['status'] not in ('passed', 'expected failure', 'prepared (GUI not run)') for row in summary))


if __name__ == '__main__':
    raise SystemExit(main())
