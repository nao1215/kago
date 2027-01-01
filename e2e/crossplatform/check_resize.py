"""Run the broken list in both modes and check the failed comparison's evidence."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile


def check(mode, flags):
    with tempfile.TemporaryDirectory() as directory:
        # Even a regression in snapshot update can only touch this empty suite.
        root = Path(directory)
        trace = root / 'trace'
        spec = root / 'wx-resize.kago.yaml'
        for name in (spec.name, 'wx_resize.py'):
            shutil.copyfile(Path(__file__).with_name(name), root / name)
        # Windows looks for kago.exe when asked to start bin/kago, which has no extension.
        kago = 'bin/kago'
        if os.name == 'nt':
            kago = str(shutil.copyfile(kago, root / 'kago.exe'))
        command = [kago, *mode, *flags, '--artifacts-dir', str(trace), str(spec)]
        result = subprocess.run(command, env=dict(os.environ, KAGO_RESET_SCROLL='1'),
                                capture_output=True, text=True)
        if result.returncode != 1:
            raise SystemExit(f'{command} returned {result.returncode}\n{result.stdout}{result.stderr}')
        scenario, = json.loads((trace / 'report.json').read_text(encoding='utf-8'))
        step = scenario['steps'][-1]
        if (step['step'].get('same_as') != 'scrolled' or not step.get('error')
                or scenario.get('execution_error') or scenario.get('snapshots_updated')
                or step.get('approved') or step['changed_percent'] <= step['threshold_percent']):
            raise SystemExit(f'Unexpected failure in {mode}: {scenario}')
        images = [(trace / step[role]).read_bytes() for role in ('reference', 'actual', 'diff')]
        if len(set(images)) != 3 or not all(data.startswith(b'\x89PNG\r\n\x1a\n') for data in images):
            raise SystemExit(f'Expected three different PNGs in {mode}')
        html = (trace / 'report.html').read_text(encoding='utf-8')
        if '>Reference</a>' not in html or '>Approved</a>' in html:
            raise SystemExit(f'Expected a reference in the {mode} report')
        if any(root.glob('**/__screens__/**/*.png')):
            raise SystemExit(f'Unexpected approval copies in {mode}')
        print(f'{" ".join(mode)} detected the lost scroll position and saved all three images')


for action in (['run'], ['snapshot', 'update']):
    check(action, sys.argv[1:])
