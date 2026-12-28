"""Local Linux benchmark runner. No downloads or installation.

Run only against reviewed local source trees and a trusted PHP 8.5 CLI.
Omitting --php measures Go only. All results go in a fresh ignored folder.
"""
import argparse
from collections import Counter
import csv
import os
from pathlib import Path
import re
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parent.parent
DRIVER = ROOT / 'testdata/measure.php'
ORDERS = (
    ('current', 'before', 'jit', 'opcache', 'cli'),
    ('cli', 'opcache', 'jit', 'before', 'current'),
    ('before', 'opcache', 'current', 'jit', 'cli'),
)
ON = ['-d', 'opcache.enable_cli=1', '-d', 'opcache.file_update_protection=0']
PHP = {
    'cli': ['-d', 'opcache.enable_cli=0'],
    'opcache': [*ON, '-d', 'opcache.jit=disable'],
    'jit': [*ON, '-d', 'opcache.jit=tracing', '-d', 'opcache.jit_buffer_size=64M'],
}
GO = dict(GOENV='off', GOWORK='off', GOPROXY='off', GOTOOLCHAIN='local', CGO_ENABLED='0',
          GOFLAGS='-mod=readonly -buildvcs=false')
SUITES = ('language', 'extended', 'general', 'representative', 'validation', 'mixed',
          'transfer', 'scenarios')


def require(ok, msg):
    if not ok:
        raise ValueError(msg)


def cases():
    names = {}
    for line in DRIVER.read_text(encoding='utf-8').splitlines():
        suite = re.fullmatch(r"    case '([a-z]+)':", line)
        if suite:
            group = suite[1]
            names[group] = []
        item = re.match(r"            \['(\w+)',", line)
        if item:
            names[group].append(item[1])
    require(tuple(names) == SUITES and len({n for a in names.values() for n in a}) == 50,
            'unexpected case list')
    return names


def build(folder, label, repo, service=False):
    require(repo.is_absolute() and (repo / 'go.mod').read_bytes() == (ROOT / 'go.mod').read_bytes(),
            'expected an absolute path to a reviewed local version with this go.mod')
    packages = {'root': ['.'], 'transfer': ['-tags', 'transfer,prepared', './benchmarks/transfer']}
    if service:
        packages['service'] = ['-tags', 'embedbench', './benchmarks/service']
    for target, flags in packages.items():
        subprocess.run(['go', 'test', '-c', '-o', folder / f'{label}-{target}.test', *flags],
                       cwd=repo, env={**os.environ, **GO}, check=True, timeout=300)


def parse_go(text, group):
    require(text.endswith('PASS\n'), 'Go benchmark did not pass')
    pattern = (rf'^Benchmark{group.capitalize()}/(\w+)\s+(\d+)\s+([\d.]+) ns/op'
               r'\s+(\d+) B/op\s+(\d+) allocs/op$')
    counts = Counter()
    for name, n, ns, size, allocs in re.findall(pattern, text, re.MULTILINE):
        counts[name] += 1
        yield name, counts[name], n, ns, size, allocs


def parse_php(text, engine):
    status = re.search(r'^runtime opcache=(\d+) cached_scripts=(\d+) jit_enabled=(\d+) '
                       r'jit_on=(\d+) jit_kind=(-?\d+) jit_buffer=(\d+)$', text, re.MULTILINE)
    version = re.match(r'^PHP (8[.]5[.][^ ]+) cli ', text)
    require(version and status, 'expected PHP 8.5 CLI and runtime status')
    op, cached, enabled, jit, kind, buf = map(int, status.groups())
    require(op == int(engine != 'cli') and (not op or cached >= 2) and
            jit == enabled == int(engine == 'jit') and (not jit or (kind == 5 and buf > 0)),
            'PHP runtime state mismatch: ' + status[0])
    return [version[1], *status.groups()]


def measure(args, folder, block, group, engine, names):
    env = {'LC_ALL': 'C', 'GOGC': '100', 'GOMAXPROCS': '1'}
    if engine in PHP:
        if args.library_dir:
            env['LD_LIBRARY_PATH'] = str(args.library_dir)
        base = f'open_basedir={ROOT}/testdata:{ROOT}/benchmarks/transfer'
        cmd = [args.php, '-n', '-d', base, '-d', 'allow_url_fopen=0', '-d', 'allow_url_include=0',
               *PHP[engine], DRIVER, group]
        if args.smoke:
            cmd.append('--check')
    else:
        target = 'transfer' if group in ('transfer', 'scenarios') else 'root'
        cmd = [folder / f'{engine}-{target}.test', '-test.run=^$', '-test.cpu=1', '-test.benchmem',
               f'-test.bench=^Benchmark{group.capitalize()}$',
               '-test.count=1' if args.smoke else '-test.count=5',
               '-test.benchtime=1x' if args.smoke else '-test.benchtime=240ms']
    proc = subprocess.run(['taskset', '-c', str(args.core), *cmd], cwd=ROOT, env=env, check=True,
                          stdin=subprocess.DEVNULL, capture_output=True, timeout=300, text=True)
    require(not proc.stderr, proc.stderr)
    text = proc.stdout
    (folder / f'{block}-{group}-{engine}.txt').write_text(text, encoding='utf-8')
    status = None
    if engine in PHP:
        status = parse_php(text, engine)
        rows = [(k, int(i), n, dt, '', '') for k, i, n, dt in
                re.findall(r'^(\w+) round=(\d+) n=(\d+) ([\d.]+) ns/op$', text, re.MULTILINE)]
        if args.smoke:
            require(f'{group}: {len(names)} workloads PASS' in text, 'missing PHP check')
            return [], status
    else:
        rows = list(parse_go(text, group))
    expected = [(name, i) for name in names for i in range(1, 2 if args.smoke else 6)]
    require([(x[0], x[1]) for x in rows] == expected, f'incomplete run {group} {engine}')
    return rows, status



def pairs(args, folder, names):
    """Alternate versions for one workload at a time. Keep CPU affinity identical within a pair."""
    jobs = [(group.capitalize(), name, 1) for group, work in names.items() for name in work]
    jobs.extend(('Embedding', name, 1) for name in ('Integers', 'Rows', 'Reuse', 'PairCall'))
    for p in (1, 4):
        jobs.extend(('Request', name, p) for name in ('SharedNew', 'Session'))
        jobs.extend(('Scale', name, p) for name in ('FreshSession', 'Rules', 'Bound'))
    require(len(jobs) == 64, 'unexpected paired benchmark count')
    filename, rounds, duration = 'paired.csv', 6, '185ms'
    if args.recheck:
        # The two lowest ratios in the Web revision's 64-job comparison.
        jobs = [('Request', 'Session', 4), ('Mixed', 'stockTags', 1)]
        filename, rounds, duration = 'web-repeat.csv', 24, '850ms'
    with (folder / filename).open('x', encoding='utf-8', newline='') as f:
        writer = csv.writer(f, lineterminator='\n')
        writer.writerow('round,benchmark,procs,position,version,n,ns_op,bytes_op,allocs_op'.split(','))
        for block in range(1, 2 if args.smoke else rounds+1):
            versions = ('current', 'before') if block % 2 else ('before', 'current')
            for group, name, p in jobs:
                target = 'transfer' if group in ('Transfer', 'Scenarios') else 'root'
                if group == 'Request':
                    target = 'service'
                cpus = str(args.core) if p == 1 else args.pair_cores
                benchmark = group + '/' + name
                suffix = '' if p == 1 else '-4'
                pattern = (rf'^Benchmark{benchmark}{suffix}\s+(\d+)\s+([\d.]+) ns/op'
                           r'\s+(\d+) B/op\s+(\d+) allocs/op$')
                for i, version in enumerate(versions, 1):
                    cmd = ['taskset', '-c', cpus, folder / f'{version}-{target}.test',
                           '-test.run=^$', f'-test.cpu={p}', '-test.benchmem',
                           f'-test.bench=^Benchmark{group}$/^{name}$', '-test.count=1',
                           '-test.benchtime=1x' if args.smoke else f'-test.benchtime={duration}']
                    proc = subprocess.run(cmd, env={'GOMAXPROCS': str(p), 'GOGC': '100', 'LC_ALL': 'C'},
                                          cwd=ROOT, check=True, stdin=subprocess.DEVNULL,
                                          text=True, capture_output=True, timeout=60)
                    data = re.findall(pattern, proc.stdout, re.MULTILINE)
                    require(not proc.stderr and proc.stdout.endswith('PASS\n') and len(data) == 1,
                            f'failed pair {block} {benchmark} {p} {version}')
                    writer.writerow([block, benchmark, p, i, version, *data[0]])
            f.flush()
            print('paired round', block, flush=True)


def web(args, folder):
    """Alternate all four variants. Include the HTTP handler, without a socket."""
    binary = folder / 'web.test'
    subprocess.run(['go', 'test', '-c', '-o', binary, './examples/web'],
                   cwd=ROOT, env={**os.environ, **GO}, check=True, timeout=300)
    names = ('Quote/Fresh', 'Quote/PoolReset', 'Quote/Pool', 'HTTPQuote')
    procs = (1, 2, 4, 8, 14)
    results = []
    for i in range(1 if args.smoke else 8):
        order = names[i % 4:] + names[:i % 4]
        if i >= 4:
            order = order[::-1]
        for p in (procs if i % 2 == 0 else procs[::-1]):
            pin = ['taskset', '-c', str(args.core)] if p == 1 else []
            suffix = '' if p == 1 else f'-{p}'
            for position, name in enumerate(order, 1):
                pattern = (rf'^Benchmark{name}{suffix}\s+(\d+)\s+([\d.]+) ns/op'
                           r'\s+(\d+) B/op\s+(\d+) allocs/op$')
                benchmark = '^Benchmark' + name.replace('/', '$/^') + '$'
                command = [*pin, binary, '-test.run=^$', f'-test.cpu={p}', '-test.benchmem',
                           '-test.bench=' + benchmark, '-test.count=1',
                           '-test.benchtime=1x' if args.smoke else '-test.benchtime=420ms']
                proc = subprocess.run(command, cwd=ROOT, check=True, text=True, capture_output=True,
                                      env={'GOMAXPROCS': str(p), 'GOGC': '100', 'LC_ALL': 'C'},
                                      stdin=subprocess.DEVNULL, timeout=60)
                rows = re.findall(pattern, proc.stdout, re.MULTILINE)
                require(not proc.stderr and proc.stdout.endswith('PASS\n') and len(rows) == 1,
                        f'failed web run {i+1} {name} {p}')
                results.append([i+1, p, position, name, *rows[0]])
        print('web round', i+1, flush=True)
    if not args.smoke:
        with (folder / 'web.csv').open('x', encoding='utf-8', newline='') as f:
            writer = csv.writer(f, lineterminator='\n')
            writer.writerow('round,procs,position,benchmark,n,ns_op,bytes_op,allocs_op'.split(','))
            writer.writerows(results)


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument('--recheck', action='store_true', help='repeat the two Web regression checks with --pair-cores')
    ap.add_argument('--web', action='store_true', help='benchmark the Web example in-process')
    ap.add_argument('--core', type=int, default=min(os.sched_getaffinity(0)))
    ap.add_argument('--php', type=Path, help='absolute path to trusted PHP 8.5 CLI')
    ap.add_argument('--library-dir', type=Path, help='optional trusted Linux library directory')
    ap.add_argument('--before', type=Path, help='also build this reviewed local baseline repository')
    ap.add_argument('--pair-cores', help='four comma-separated CPU numbers for a paired Go comparison')
    ap.add_argument('--smoke', action='store_true', help='check all results without collecting timings')
    args = ap.parse_args()
    if args.recheck and not args.pair_cores:
        ap.error('--recheck requires --pair-cores and --before')
    if args.web and (args.before or args.php or args.pair_cores or args.library_dir):
        ap.error('--web accepts only --core and --smoke')
    if args.core not in os.sched_getaffinity(0):
        ap.error('core not in the permitted affinity set')
    if args.php and (not args.php.is_absolute() or not args.php.is_file() or ':' in str(ROOT)):
        ap.error('--php needs an absolute local path and a project path without colons')
    lib = args.library_dir
    if lib and (not args.php or not lib.is_absolute() or not lib.is_dir() or ':' in str(lib)):
        ap.error('expected one absolute trusted library path with --php')
    if args.pair_cores is not None:
        if not args.before or args.php or not re.fullmatch(r'[0-9]+(?:,[0-9]+){3}', args.pair_cores):
            ap.error('--pair-cores requires --before, four CPU numbers, and no --php')
        cores = set(map(int, args.pair_cores.split(',')))
        if len(cores) != 4 or not cores.issubset(os.sched_getaffinity(0)):
            ap.error('expected four distinct permitted CPUs')
    output = ROOT / '.bench'
    require(not output.is_symlink(), 'refusing a symlink output directory')
    output.mkdir(mode=0o700, exist_ok=True)
    folder = Path(tempfile.mkdtemp(prefix='timing-', dir=output))
    print(folder, flush=True)
    if args.web:
        web(args, folder)
        print('PASS', folder)
        return
    build(folder, 'current', ROOT, bool(args.pair_cores))
    if args.before:
        build(folder, 'before', args.before, bool(args.pair_cores))
    names = cases()
    if args.pair_cores:
        pairs(args, folder, names)
        print('PASS', folder)
        return
    samples, runtimes = [], []
    for block, order in enumerate(ORDERS[:1] if args.smoke else ORDERS, 1):
        for group in SUITES:
            for engine in order:
                if (engine == 'before' and not args.before) or (engine in PHP and not args.php):
                    continue
                print(block, group, engine, flush=True)
                rows, runtime = measure(args, folder, block, group, engine, names[group])
                samples.extend((block, group, engine, *row) for row in rows)
                if runtime:
                    runtimes.append((block, group, engine, *runtime))
    if not args.smoke:
        for filename, header, data in [
            ('timings', 'block,group,engine,function,sample,n,ns_op,bytes_op,allocs_op', samples),
            ('php', 'block,group,engine,version,opcache,cached,jit_enabled,jit_on,jit_kind,jit_buffer', runtimes),
        ]:
            if data:
                with (folder / (filename + '.csv')).open('x', encoding='utf-8', newline='') as f:
                    writer = csv.writer(f, lineterminator='\n')
                    writer.writerow(header.split(','))
                    writer.writerows(data)
    print('PASS', folder)


if __name__ == '__main__':
    main()
