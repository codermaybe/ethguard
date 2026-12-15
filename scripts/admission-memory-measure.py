#!/usr/bin/env python3
"""Compare prebuilt memorybench test binaries, one scenario per process."""
import argparse
import json
import os
from pathlib import Path
import subprocess

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--baseline-binary', type=Path, required=True)
parser.add_argument('--current-binary', type=Path, required=True)
parser.add_argument('--output', type=Path, required=True)
parser.add_argument('--repeat', type=int, default=1)
shapes = ['receipts-data', 'receipts-dense', 'logs-data', 'logs-dense', 'hashblock', 'feehistory']
modes = ['source1', 'public1', 'public3', 'overlap3']
delivery_modes = ['native', 'native-evidence', 'native-head', 'geth', 'geth-head', 'geth-head-evidence']
parser.add_argument('--shapes', nargs='+', choices=shapes + ['fullblock', 'fullblock-conflict', 'fullblock-delivery'], default=shapes)
parser.add_argument('--modes', nargs='+', choices=modes + ['public3-capture'] + delivery_modes, default=modes)
args = parser.parse_args()
if args.repeat < 1:
    parser.error('--repeat must be positive')
for shape in args.shapes:
    if any((shape == 'fullblock-delivery') != (mode in delivery_modes) for mode in args.modes):
        parser.error('use delivery modes only with --shapes fullblock-delivery')
root = Path(__file__).resolve().parents[1]
workdir = root / 'internal/verification/memorybench'
binaries = [('baseline', args.baseline_binary.resolve()), ('current', args.current_binary.resolve())]
test = 'TestDeliveryMemory' if 'fullblock-delivery' in args.shapes else 'TestAdmissionMemory'
for version, binary in binaries:
    result = subprocess.run([str(binary), '-test.list', f'^{test}$'], cwd=workdir,
                            text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if result.returncode or test not in result.stdout.splitlines():
        raise SystemExit(f'{version} binary {binary} did not list {test}\n{result.stdout}')

args.output.mkdir(parents=True, exist_ok=True)
records = []
for shape in args.shapes:
    for mode in args.modes:
        for repeat in range(args.repeat):
            for version, binary in binaries:
                env = dict(os.environ, GOMAXPROCS='5', ETHGUARD_ADMISSION_SHAPE=shape, ETHGUARD_ADMISSION_MODE=mode)
                result = subprocess.run(
                    [str(binary), '-test.run', f'^{test}$', '-test.v', '-test.timeout', '4m'],
                    cwd=workdir, env=env, text=True,
                    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=False,
                )
                log = args.output / f'{version}-{shape}-{mode}-{repeat}.log'
                log.write_text(result.stdout)
                print(version, shape, mode, repeat, result.returncode, flush=True)
                if result.returncode:
                    raise SystemExit(f'{log}:\n{result.stdout}')
                lines = [line.split('ADMISSION_MEASUREMENT ', 1)[1]
                         for line in result.stdout.splitlines() if 'ADMISSION_MEASUREMENT ' in line]
                if len(lines) != 1:
                    raise SystemExit(f'{log}: expected exactly one measurement')
                row = json.loads(lines[0])
                row.update(Shape=shape, Version=version, Repeat=repeat)
                records.append(row)
                (args.output / 'measurements.json').write_text(json.dumps(records, indent=2) + '\n')
