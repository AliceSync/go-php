"""Offline paired microbenchmarks for reviewed local go-php trees (Linux).

No network, Git operations or dependency installation. Each side runs the
same driver in a private copy. See docs/PERFORMANCE_CHECKS.md.
"""
import argparse
import csv
from collections import Counter
from datetime import datetime, timezone
from hashlib import sha256
from io import StringIO
import json
import math
import os
from pathlib import Path
import platform
import re
from statistics import median
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parent.parent
DRIVER = ('performance_test.go', 'builtin_benchmark_test.go', 'testdata/builtins.php',
          'testdata/representative.php')
BENCH = {'common': 'BenchmarkPerformance', 'replace': 'BenchmarkArrayReplace'}
METRICS = ('B/op', 'allocs/op', 'steps/op', 'logicalB/op', 'depth/op')
SAMPLE = ('pair', 'case', 'first', 'side', 'iterations', 'ns-total', *METRICS)
SUMMARY = ('case', 'before_ns', 'after_ns', 'paired_pct', 'low_pct', 'high_pct',
           'status', *(f'{side}_{key}' for key in METRICS for side in ('before', 'after')))
NAME = re.compile(r'[a-z][a-z0-9_]*')


def require(ok, message):
    if not ok:
        raise ValueError(message)


def digest(data):
    return sha256(data).hexdigest()


def identity(files):
    index = ''.join(f'{digest(files[name])}  {name}\n' for name in sorted(files))
    return digest(index.encode())


def read(root, name):
    src = root / name
    require(src.resolve() == src and src.is_file(), f'expected a regular local file: {src}')
    return src.read_bytes()


def driver_files():
    return {p: read(ROOT, p) for p in DRIVER}


def sources(root):
    root = root.resolve(strict=True)
    data = {'go.mod': read(root, 'go.mod')}
    require(data['go.mod'] == read(ROOT, 'go.mod') and
            re.fullmatch(rb'module github.com/AliceSync/go-php\s+go 1\.[0-9.]+\s*', data['go.mod']),
            'expected the same dependency-free go.mod')
    for sub in ('', 'internal/hostfault', 'internal/requestctx'):
        for p in (root / sub).iterdir():
            if p.suffix in ('.go', '.s', '.h') and not p.name.endswith('_test.go'):
                name = p.relative_to(root).as_posix()
                data[name] = read(root, name)
    if (root / 'snapshot.sha256').exists():
        require(read(root, 'snapshot.sha256').decode().strip() == identity(data),
                'saved source snapshot has changed')
    return data


def materialize(dest, files):
    dest.mkdir(parents=True, exist_ok=False)
    for name, data in files.items():
        path = dest / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)


def command(cmd, cwd, env, timeout=180):
    p = subprocess.run(cmd, cwd=cwd, env=env, stdout=subprocess.PIPE,
                       stderr=subprocess.STDOUT, text=True, timeout=timeout)
    require(p.returncode == 0, f'{cmd[0]} exited {p.returncode}\n{p.stdout[-3000:]}')
    return p.stdout


def build(folder, files, driver, env, suite, cases):
    materialize(folder, {**files, **driver})
    exe = folder / 'perf.test'
    command(['go', 'test', '-c', '-trimpath', '-buildvcs=false', '-pgo=off',
             '-mod=readonly', '-o', exe, '.'], folder, env)
    # Walking the selected subtests also checks warm calls, both optimizer
    # modes and a serialized round trip before any timed samples are used.
    names = '|'.join(cases) if cases else '[a-z0-9_]+'
    prefix = f'TestPerformanceContract/{suite}/'
    out = command([exe, '-test.v', '-test.run',
                   f'^TestPerformanceContract$/^{suite}$/^({names})$'], folder, env)
    found = re.findall(r'--- PASS: ' + prefix + r'([a-z0-9_]+) ', out)
    require(found and len(found) == len(set(found)) and
            (not cases or set(found) == set(cases)), 'missing or duplicate benchmark contract')
    return exe, sorted(found)


def parse_go(out, label):
    lines = [s.split() for s in out.splitlines() if s.startswith('Benchmark')]
    require(len(lines) == 1 and 'PASS' in out.splitlines(), f'invalid benchmark: {out[-600:]}')
    row = lines[0]
    require(len(row) == 2 + 2 * (len(METRICS) + 2) and row[0] == label,
            f'unexpected row: {row}')
    metrics = dict(zip(row[3::2], row[2::2]))
    require(set(metrics) == {'ns/op', 'ns-total', *METRICS}, 'missing or duplicate metric')
    result = [int(row[1])]
    for key in ('ns-total', *METRICS):
        value = float(metrics[key])
        require(value.is_integer() and 0 <= value <= 2**53, f'invalid {key}')
        result.append(int(value))
    n, ns, _, _, steps, _, depth = result
    require(min(ns, n, steps, depth) > 0 and
            math.isclose(ns/n, float(metrics['ns/op']), rel_tol=0.001), 'invalid sample')
    return result


def measure(exe, env, suite, case, ms):
    label = BENCH[suite]
    out = command([exe, '-test.run', '^$', '-test.bench', f'^{label}$/^{case}$',
                   '-test.cpu=1', '-test.benchmem', f'-test.benchtime={ms}ms'],
                  exe.parent, env)
    return parse_go(out, label + '/' + case)


def schedule(cases, rounds, seed, paired):
    # Stable permutations even when Python's sampling algorithms change.
    def rank(tag, case, i):
        return sha256(f'{tag}/{seed}/{case}/{i}'.encode()).digest()
    before_first = {}
    for case in cases:
        order = sorted(range(rounds), key=lambda i: rank('order', case, i))
        n = (rounds + (rank('odd', case, 0)[0] & 1)) // 2
        before_first[case] = set(order[:n])
    for i in range(rounds):
        for case in sorted(cases, key=lambda c: rank('case', c, i)):
            first = 'before' if paired and i in before_first[case] else 'after'
            yield i + 1, case, first, first
            if paired:
                yield i + 1, case, first, 'after' if first == 'before' else 'before'


def interval_index(n, count):
    # Two-sided sign interval for the population median. Bonferroni over
    # all selected cases. Compute tails exactly, even for short series.
    tail = 0
    best = None
    for i in range(n // 2):
        tail += math.comb(n, i)
        if 40 * count * tail > 2**n:
            break
        best = i
    return best


def classify(low, high, threshold):
    if low is None:
        return 'insufficient'
    if low > threshold:
        return 'slower'
    if high < -threshold:
        return 'faster'
    if low >= -threshold and high <= threshold:
        return 'within'
    return 'uncertain'


def summarize(rows, paired, threshold, count):
    def times(side):
        return [r[1]/r[0] for r in rows[side]]

    after = times('after')
    values = ['', median(after), '', '', '', 'single']
    if paired:
        before = times('before')
        changes = sorted(100 * (b - a) / a for a, b in zip(before, after))
        i = interval_index(len(changes), count)
        lo, hi = (None, None) if i is None else (changes[i], changes[-i-1])
        values = [median(before), median(after), median(changes), lo, hi,
                  classify(lo, hi, threshold)]
    for i, key in enumerate(METRICS, start=2):
        for side in ('before', 'after'):
            series = [r[i] for r in rows[side]]
            if series and i >= 4:
                require(min(series) == max(series), f'{side} {key} changed across samples')
            values.append(median(series) if series else '')
    return [round(x, 5) if isinstance(x, float) else x for x in values]


def analyze(text, meta):
    stream = csv.reader(StringIO(text))
    require(next(stream, None) == list(SAMPLE), 'invalid sample columns')
    cases, rounds, paired = meta['cases'], meta['rounds'], meta['paired']
    require(type(paired) is bool and type(rounds) is int and type(meta['seed']) is int and
            isinstance(cases, list) and cases and all(NAME.fullmatch(c) for c in cases) and
            len(set(cases)) == len(cases),
            'invalid cases')
    require(1 <= rounds <= 501 and 0 <= meta['threshold_pct'] < 100, 'invalid parameters')
    by_case = {c: {'before': [], 'after': []} for c in cases}
    for pair, case, first, side in schedule(cases, rounds, meta['seed'], paired):
        row = next(stream, [])
        require(len(row) == len(SAMPLE) and row[:4] == [str(pair), case, first, side],
                f'missing or out-of-order sample at pair {pair}, {case}, {side}')
        sample = list(map(int, row[4:]))
        n, ns, _, _, steps, _, depth = sample
        require(min(sample) >= 0 and min(n, ns, steps, depth) > 0 and max(sample) <= 2**53,
                'out-of-range measurement')
        by_case[case][side].append(sample)
    require(next(stream, None) is None, 'unexpected extra samples')
    result = StringIO()
    writer = csv.writer(result, lineterminator='\n')
    writer.writerow(SUMMARY)
    for case, rows in by_case.items():
        writer.writerow([case, *summarize(rows, paired, meta['threshold_pct'], len(cases))])
    return result.getvalue()


def verify(folder, check_current=False):
    meta = json.loads((folder / 'manifest.json').read_bytes())
    if check_current:
        require(meta['source_sha256']['after'] == identity(sources(ROOT)),
                'candidate sources have changed since measurement')
        require(meta['driver_sha256'] == identity(driver_files()) and
                meta['tool_sha256'] == digest(Path(__file__).read_bytes()),
                'benchmark driver or measurement tool has changed')
    raw = (folder / 'samples.csv').read_bytes()
    require(meta['format'] == 1 and digest(raw) == meta['samples_sha256'],
            'samples do not match manifest')
    summary = analyze(raw.decode(), meta)
    require(summary.encode() == (folder / 'summary.csv').read_bytes() and
            digest(summary.encode()) == meta['summary_sha256'], 'summary does not match samples')
    return list(csv.DictReader(StringIO(summary)))


def cpu_model():
    for line in Path('/proc/cpuinfo').read_text().splitlines():
        if line.startswith('model name'):
            return line.split(':', 1)[1].strip()
    return platform.machine()


def frequency_policy(cpu):
    root = Path(f'/sys/devices/system/cpu/cpu{cpu}/cpufreq')
    policy = {}
    for key in ('scaling_driver', 'scaling_governor', 'energy_performance_preference'):
        try:
            policy[key] = (root / key).read_text().strip()
        except OSError:
            pass  # optional in containers and on virtual CPUs
    return policy


def run(args):
    require(hasattr(os, 'sched_setaffinity'), 'measurement requires Linux CPU affinity')
    cpus = os.sched_getaffinity(0)
    cpu = min(cpus) if args.cpu is None else args.cpu
    require(cpu in cpus, f'CPU {cpu} not available')
    require(1 <= args.rounds <= 501 and 1 <= args.ms <= 10000 and 0 <= args.threshold < 100,
            'rounds must be 1..501, ms 1..10000, threshold 0..<100')
    selected = args.cases.split(',') if args.cases else []
    require(all(NAME.fullmatch(n) for n in selected) and len(selected) == len(set(selected)),
            'expected distinct, comma-separated case names')
    if args.fail_on_regression:
        require(args.before is not None, 'a regression gate needs --before')
    paired = args.before is not None
    trees = {'after': sources(ROOT)}
    if paired:
        trees['before'] = sources(args.before)
    driver = driver_files()
    env = {k: os.environ[k] for k in ('HOME', 'PATH', 'TMPDIR', 'GOCACHE', 'GOROOT') if k in os.environ}
    env.update(GOENV='off', GOTOOLCHAIN='local', GOWORK='off', CGO_ENABLED='0',
               GOPROXY='off', GOSUMDB='off', GOMAXPROCS='1', GOGC='100', LC_ALL='C')
    compiler = command(['go', 'version'], ROOT, env).strip()
    args.out.mkdir(parents=True, exist_ok=False)
    with tempfile.TemporaryDirectory(prefix='go-php-perf-') as folder:
        binaries = {}
        cases = None
        for side, files in trees.items():
            exe, found = build(Path(folder) / side, files, driver, env, args.suite, selected)
            require(cases is None or cases == found, 'different cases in the two binaries')
            binaries[side], cases = exe, found
        os.sched_setaffinity(0, {cpu})
        meta = dict(format=1, paired=paired, suite=args.suite, rounds=args.rounds, ms=args.ms,
                    cases=cases, seed=args.seed, threshold_pct=args.threshold, cpu=cpu,
                    model=cpu_model(), os=platform.system(), arch=platform.machine(),
                    cpu_policy=frequency_policy(cpu), python=platform.python_version(),
                    binary_sha256={k: digest(v.read_bytes()) for k, v in binaries.items()},
                    go=compiler, gomaxprocs=1, gogc=100, cgo=False, driver_sha256=identity(driver),
                    tool_sha256=digest(Path(__file__).read_bytes()),
                    source_sha256={k: identity(v) for k, v in trees.items()},
                    started_utc=datetime.now(timezone.utc).isoformat())
        if paired and meta['source_sha256']['before'] == meta['source_sha256']['after']:
            require(len(set(meta['binary_sha256'].values())) == 1,
                    'control builds differ despite identical sources')
        if paired and interval_index(args.rounds, len(cases)) is None:
            print('Not enough pairs for a simultaneous 95% interval.', file=sys.stderr)
            require(not args.fail_on_regression, 'increase --rounds before gating')
        print(f'{compiler} | CPU {cpu} | {len(cases)} cases | {args.rounds} rounds', flush=True)
        # Every measured sample gets a fresh process. Go calibrates the
        # iteration count. Use total elapsed nanoseconds, not rounded ns/op.
        with (args.out / 'samples.csv').open('x', newline='') as f:
            writer = csv.writer(f, lineterminator='\n')
            writer.writerow(SAMPLE)
            last = 0
            for row in schedule(cases, args.rounds, args.seed, paired):
                pair, case, _, side = row
                if pair != last:
                    print(f'round {pair}/{args.rounds}', flush=True)
                    last = pair
                data = measure(binaries[side], env, args.suite, case, args.ms)
                writer.writerow([*row, *data])
                f.flush()
    raw = (args.out / 'samples.csv').read_bytes()
    summary = analyze(raw.decode(), meta)
    meta.update(samples_sha256=digest(raw), summary_sha256=digest(summary.encode()),
                finished_utc=datetime.now(timezone.utc).isoformat())
    (args.out / 'summary.csv').write_bytes(summary.encode())
    (args.out / 'manifest.json').write_text(json.dumps(meta, indent=2, sort_keys=True)+'\n')
    return verify(args.out, check_current=True)


def growth(row, key):
    # VM counters are exact. Heap metrics are medians of Go's integral
    # per-operation reports and can vary slightly with runtime activity.
    return float(row['after_' + key]) - float(row['before_' + key])


def gate(rows, timing, metrics):
    if timing:
        require(all(r['status'] not in {'single', 'insufficient'} for r in rows),
                'regression gate needs enough paired measurements')
    if metrics:
        require(all(r['status'] != 'single' for r in rows), 'growth checks need paired measurements')
    return any((timing and row['status'] == 'slower') or
               any(growth(row, key) > 0 for key in metrics) for row in rows)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    mode = p.add_mutually_exclusive_group(required=True)
    mode.add_argument('--save', type=Path, help='save the current production sources in a new directory')
    mode.add_argument('--before', type=Path, help='trusted local snapshot or checkout to compare')
    mode.add_argument('--single', action='store_true', help='measure the current version only')
    mode.add_argument('--verify', type=Path, help='recompute a completed report without running Go')
    p.add_argument('--out', type=Path, help='a new output directory')
    p.add_argument('--suite', choices=BENCH, default='common')
    p.add_argument('--cases', help='restrict to an exact comma-separated list')
    p.add_argument('--cpu', type=int, help='pin both sides to this logical CPU')
    p.add_argument('--seed', type=int, default=715)
    p.add_argument('--rounds', type=int, default=25)
    p.add_argument('--ms', type=int, default=120)
    p.add_argument('--threshold', type=float, default=3, help='practical difference in percent')
    p.add_argument('--check-current', action='store_true',
                   help='when verifying, also match candidate sources, driver and tool')
    p.add_argument('--fail-on-regression', action='store_true')
    p.add_argument('--fail-on-growth', choices=METRICS, action='append', default=[],
                   help='fail on an increase of this counter or median, repeatable')
    args = p.parse_args()
    if args.check_current and not args.verify:
        p.error('--check-current requires --verify')
    if (args.save or args.single) and (args.fail_on_growth or args.fail_on_regression):
        p.error('gates require --before or --verify')
    if args.save:
        files = sources(ROOT)
        materialize(args.save, files)
        (args.save / 'snapshot.sha256').write_text(identity(files)+'\n')
        print('saved', identity(files))
        return 0
    if not args.verify and not args.out:
        p.error('provide --out for measurements')
    rows = verify(args.verify, args.check_current) if args.verify else run(args)
    failed = gate(rows, args.fail_on_regression, args.fail_on_growth)
    single = rows[0]['status'] == 'single'
    labels = [key if single else 'd' + key for key in METRICS]
    print(f'{"case":<24} {"before ns":>10} {"after ns":>10} {"delta %":>10} {"low %":>10} {"high %":>10}',
          *(f'{key:>12}' for key in labels), ' status')
    for row in rows:
        numbers = [f'{float(row[k]):.2f}' if row[k] else '-' for k in SUMMARY[1:6]]
        changes = [row['after_' + k] if single else f'{growth(row, k):+.10g}' for k in METRICS]
        print(f'{row["case"]:<24}', *(f'{n:>10}' for n in numbers),
              *(f'{n:>12}' for n in changes), ' '+row['status'])
    counts = Counter(row['status'] for row in rows)
    print(' '.join(f'{k}={counts[k]}' for k in sorted(counts)))
    return int(failed)


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (ValueError, OSError, TypeError, KeyError, csv.Error, subprocess.TimeoutExpired) as exc:
        print(f'perf: {exc}', file=sys.stderr)
        sys.exit(2)
