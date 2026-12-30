"""Local Linux benchmark runner. No downloads or installation.

Run only against reviewed local source trees and a trusted PHP 8.5 CLI.
Omitting --php measures Go only. All results go in a fresh ignored folder.
"""
import argparse
from collections import Counter
import csv
import json
import hashlib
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
    require(len(set(names.get('builtins', []))) == 11, 'unexpected builtin cases')
    require(tuple(names) == (*SUITES, 'builtins') and len({n for a in names.values() for n in a}) == 61,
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
    selector = group.capitalize()
    if engine in PHP:
        if args.library_dir:
            env['LD_LIBRARY_PATH'] = str(args.library_dir)
        base = f'open_basedir={ROOT}/testdata:{ROOT}/benchmarks/transfer'
        cmd = [args.php, '-n', '-d', base, '-d', 'allow_url_fopen=0', '-d', 'allow_url_include=0',
               '-d', 'memory_limit=128M', '-d', 'max_execution_time=120', *PHP[engine], DRIVER, group]
        if args.smoke:
            cmd.append('--check')
    else:
        target = 'transfer' if group in ('transfer', 'scenarios') else 'root'
        binary = engine
        if group == 'builtins':
            binary = 'current'
            selector += '/' + engine
        pattern = '^Benchmark' + selector.replace('/', '$/^') + '$'
        cmd = [folder / f'{binary}-{target}.test', '-test.run=^$', '-test.cpu=1', '-test.benchmem',
               f'-test.bench={pattern}',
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
        rows = list(parse_go(text, selector))
    expected = [(name, i) for name in names for i in range(1, 2 if args.smoke else 6)]
    require([(x[0], x[1]) for x in rows] == expected, f'incomplete run {group} {engine}')
    return rows, status



def pairs(args, folder, names):
    """Alternate versions for one workload at a time. Keep CPU affinity identical within a pair."""
    # These fixtures also run on revisions predating the builtin suite.
    jobs = [(group.capitalize(), name, 1) for group in SUITES for name in names[group]]
    jobs.extend(('Embedding', name, 1) for name in ('Integers', 'Rows', 'Reuse', 'PairCall'))
    for p in (1, 4):
        jobs.extend(('Request', name, p) for name in ('SharedNew', 'Session'))
        jobs.extend(('Scale', name, p) for name in ('FreshSession', 'Rules', 'Bound'))
    require(len(jobs) == 64, 'unexpected paired benchmark count')
    filename, rounds, duration = 'paired.csv', 6, '185ms'
    if args.repeat:
        by_id = {f'{group}/{name}/{procs}': (group, name, procs)
                 for group, name, procs in jobs}
        require(len(set(args.repeat)) == len(args.repeat) and set(args.repeat) <= set(by_id),
                'use distinct Group/name/procs identifiers from the paired workload list')
        jobs = [by_id[job] for job in args.repeat]
        filename, rounds, duration = 'repeat.csv', 24, '850ms'
    elif args.recheck:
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


def sample(folder, binary, name, p, core, smoke, methods=False, *, affinity=None, duration='420ms'):
    cpus = str(core) if p == 1 else affinity
    pin = ['taskset', '-c', cpus] if cpus else []
    suffix = '' if p == 1 else f'-{p}'
    extras = r'\s+(\S+) installs/op\s+(\S+) method_hits/op' if methods else ''
    pattern = (rf'^Benchmark{name}{suffix}\s+(\d+)\s+([\d.]+) ns/op{extras}'
               r'\s+(\d+) B/op\s+(\d+) allocs/op$')
    benchmark = '^Benchmark' + name.replace('/', '$/^') + '$'
    command = [*pin, folder / binary, '-test.run=^$', f'-test.cpu={p}', '-test.benchmem',
               '-test.bench=' + benchmark, '-test.count=1',
               '-test.benchtime=1x' if smoke else f'-test.benchtime={duration}']
    proc = subprocess.run(command, cwd=ROOT, text=True, capture_output=True,
                          env={'GOMAXPROCS': str(p), 'GOGC': '100', 'LC_ALL': 'C'},
                          stdin=subprocess.DEVNULL, timeout=60)
    rows = re.findall(pattern, proc.stdout, re.MULTILINE)
    require(proc.returncode == 0 and not proc.stderr and proc.stdout.endswith('PASS\n') and len(rows) == 1,
            f'failed {binary} {name} {p}\n{proc.stdout[-2000:]}\n{proc.stderr[-2000:]}')
    return rows[0]


def build_engine(folder, label, repo):
    """Use identical sources and inputs in a private module. Never patch either checkout."""
    require(repo.is_absolute() and (repo / 'go.mod').read_bytes() == (ROOT / 'go.mod').read_bytes(),
            'expected an absolute path to a reviewed local version with this go.mod')
    source = ROOT / 'examples/showcase/rules'
    with tempfile.TemporaryDirectory(dir=folder) as tmp:
        work = Path(tmp)
        module = 'github.com/AliceSync/go-php'
        directive = re.findall(r'^go ([0-9]+\.[0-9]+(?:\.[0-9]+)?)$', (ROOT / 'go.mod').read_text(), re.M)
        require(len(directive) == 1, 'expected one Go language version')
        path = json.dumps(str(repo.resolve()), ensure_ascii=False)
        (work / 'go.mod').write_text(
            f'module local.test/showcase\n\ngo {directive[0]}\n\nrequire {module} v0.0.0\n'
            f'replace {module} => {path}\n', encoding='utf-8')
        for src in [source / 'suite.go', source / 'cases.go', source / 'engine_test.go',
                    *source.glob('*.php')]:
            require(src.is_file() and not src.is_symlink(), f'expected regular file {src.name}')
            (work / src.name).write_bytes(src.read_bytes())
        subprocess.run(['go', 'test', '-c', '-o', folder / f'{label}-engine.test', '.'],
                       cwd=work, env={**os.environ, **GO}, check=True, timeout=300)


def native_cases(folder, groups):
    """Copy only the checked bytes, then pass JSON presets through stdin."""
    root = ROOT / 'examples/showcase/rules'
    names = [f'{g}.php' for g in groups] + ['state.php', 'dispatch.php', 'testdata/timing.php']
    pins = (root / 'testdata/native.sha256').read_text(encoding='ascii').splitlines()
    require(len(names) == len(pins), 'unexpected PHP source list')
    for name, line in zip(sorted(names), pins):
        source = root / name
        require(source.is_file() and source.resolve() == source, name)
        data = source.read_bytes()
        require(hashlib.sha256(data).hexdigest() + '  ' + name == line, f'review {name} first')
        (folder / source.name).write_bytes(data)
    proc = subprocess.run(['go', 'run', './examples/showcase', '-json'], cwd=ROOT, timeout=300,
                          env={**os.environ, **GO}, check=True, capture_output=True)
    records = [json.loads(line) for line in proc.stdout.splitlines()]
    require(not proc.stderr and len({r['id'] for r in records}) == len(records) == 18, 'invalid presets')
    result = {}
    for group in groups:
        subset = [r for r in records if r['id'].startswith(group + '/')]
        require(len(subset) == 3, 'need three presets per rule')
        result[group] = json.dumps(subset)
    return result


def native_call(args, root, engine, group, data):
    env = {'LC_ALL': 'C'}
    if args.library_dir:
        env['LD_LIBRARY_PATH'] = str(args.library_dir)
    cmd = ['taskset', '-c', str(args.core), args.php, '-n', '-d', f'open_basedir={root}',
           '-d', 'allow_url_fopen=0', '-d', 'allow_url_include=0', '-d', 'memory_limit=128M',
           '-d', 'max_execution_time=10', *PHP[engine], root / 'timing.php', group]
    if args.smoke:
        cmd.append('--check')
    proc = subprocess.run(cmd, cwd=root, env=env, check=True, capture_output=True,
                          text=True, input=data, timeout=20)
    status = parse_php(proc.stdout, engine)
    result = re.findall(rf'^{group} n=(\d+) ([\d.]+) ns/op$', proc.stdout, re.MULTILINE)
    require(not proc.stderr and len(result) == 1, f'unexpected PHP output for {group}')
    return (*result[0], '', ''), status


def calls(args, folder):
    """Warm functions, rotate three inputs, check full results before and after each sample."""
    groups = ('ranking', 'stream', 'review', 'freight', 'build', 'stock')
    engines = ['current']
    build_engine(folder, 'current', ROOT)
    if args.before:
        build_engine(folder, 'before', args.before)
        engines.append('before')
    rows, runtimes = [], []
    with tempfile.TemporaryDirectory(dir=folder) as tmp:
        if args.php:
            engines.extend(PHP)
            inputs = native_cases(Path(tmp), groups)
        for i in range(1 if args.smoke else 8):
            offset = (i % 4) % len(engines)
            order = engines[offset:] + engines[:offset]
            if i >= 4:
                order.reverse()
            for group in groups[i % len(groups):] + groups[:i % len(groups)]:
                for pos, engine in enumerate(order, 1):
                    if engine in PHP:
                        row, status = native_call(args, Path(tmp), engine, group, inputs[group])
                        runtimes.append([i+1, group, engine, *status])
                    else:
                        row = sample(folder, engine + '-engine.test', 'ShowcaseCall/' + group,
                                     1, args.core, args.smoke)
                    rows.append([i+1, group, pos, engine, *row])
            print('call round', i+1, flush=True)
    if not args.smoke:
        for filename, fields, values in [
            ('calls', 'round,group,position,engine,n,ns_op,bytes_op,allocs_op', rows),
            ('calls-php', 'block,group,engine,version,opcache,cached,jit_enabled,jit_on,jit_kind,jit_buffer',
             runtimes),
        ]:
            if values:
                with (folder / (filename + '.csv')).open('x', newline='', encoding='utf-8') as f:
                    writer = csv.writer(f, lineterminator='\n')
                    writer.writerow(fields.split(','))
                    writer.writerows(values)


def showcase(args, folder):
    """Pair identical VM workloads. Time display encoding and mixed parallel requests separately."""
    build_engine(folder, 'current', ROOT)
    if args.before:
        build_engine(folder, 'before', args.before)
    for binary, package in [('encoded.test', './examples/showcase/rules'), ('array.test', '.')]:
        subprocess.run(['go', 'test', '-c', '-o', folder / binary, package],
                       cwd=ROOT, env={**os.environ, **GO}, check=True, timeout=300)
    groups = ('ranking', 'stream', 'review', 'freight', 'build', 'stock')
    procs = (1, 2, 4, 8, 14)
    results = []

    def record(name, binary, p=1, pos=1, label='current'):
        row = sample(folder, binary, name, p, args.core, args.smoke)
        results.append([i+1, name, p, pos, label, *row])

    for i in range(1 if args.smoke else 8):
        versions = ('current', 'before') if i % 2 == 0 else ('before', 'current')
        order = groups[i % len(groups):] + groups[:i % len(groups)]
        for group in order:
            for position, version in enumerate(versions if args.before else ('current',), 1):
                record('ShowcaseVM/' + group, version + '-engine.test', pos=position, label=version)
            record('Showcase/' + group, 'encoded.test')
        for p in (procs if i % 2 == 0 else procs[::-1]):
            record('ShowcaseParallel', 'encoded.test', p)
        methods = ('Pairs', 'PairAt')
        for position, method in enumerate(methods if i % 2 == 0 else methods[::-1], 1):
            record('ArrayIteration/' + method, 'array.test', pos=position)
        print('showcase round', i+1, flush=True)
    if not args.smoke:
        with (folder / 'showcase.csv').open('x', encoding='utf-8', newline='') as f:
            writer = csv.writer(f, lineterminator='\n')
            writer.writerow('round,benchmark,procs,position,version,n,ns_op,bytes_op,allocs_op'.split(','))
            writer.writerows(results)


def embedding(args, folder):
    """Use identical benchmark sources against both reviewed local modules."""
    groups = {
        'Run': 'Sum10K Append1K Update1K Foreach1K Sort1K SortShuffled1K CustomSort1K CustomShuffled1K GoNative GoBind',
        'HostControls': 'Plain Request RequestHandle Diagnostics Profile Breakpoint',
        'LoopCheckpoints': ' '.join(f'{case}/{mode}' for case in ('sum', 'stream', 'append', 'each', 'rows')
                                    for mode in ('plain', 'cancel', 'deadline')),
        'TypedHost': 'Int Price Value Context ContextRead ContextValue ContextLoop',
        'ObjectLayout': 'Mutable Readonly',
        'Arguments': 'positional namedArgs referenceArgs callback method handleChannels',
        'EnumSeries': 'n5 n8 n12 n16 n256 n5000 cancel256 cancel5000',
        'Polymorphic': ' '.join(f'classes{n}/adaptive{s}' for n in (1, 2, 4, 8) for s in ('false', 'true')),
    }
    jobs = ['ClassState64'] + [f'{key}/{item}' for key, values in groups.items() for item in values.split()]
    drivers = ['benchmark_test.go'] + [f'{key}_benchmark_test.go' for key in
                                      ('request', 'arguments', 'binding', 'class', 'polymorphic', 'checkpoint')]
    require(args.before.is_absolute() and (args.before/'go.mod').read_bytes() == (ROOT/'go.mod').read_bytes(),
            'expected an absolute path to a reviewed local module with the same go.mod')
    overlay = folder / 'drivers.json'
    overlay.write_text(json.dumps({'Replace': {str(args.before/name): str(ROOT/name) for name in drivers}}),
                       encoding='utf-8')
    for label, repo, package in [('before', args.before, '.'), ('current', ROOT, '.'),
                                 ('session', ROOT, './pool'), ('invoice', ROOT, './examples/session')]:
        option = ['-overlay', overlay] if label == 'before' else []
        subprocess.run(['go', 'test', '-c', *option, '-o', folder / f'{label}.test', package],
                       cwd=repo, env={**os.environ, **GO}, check=True, timeout=300)
    rows = []

    def record(label, name, procs, pos):
        methods = name.startswith('Polymorphic/')
        row = sample(folder, label + '.test', name, procs, args.core, args.smoke, methods)
        n, ns, *extra, size, allocs = row
        rows.append([i + 1, name, procs, pos, label, n, ns, size, allocs, *(extra or ['', ''])])

    for i in range(1 if args.smoke else 8):
        versions = ('current', 'before') if i % 2 == 0 else ('before', 'current')
        for name in jobs[i:] + jobs[:i]:
            for pos, version in enumerate(versions, 1):
                record(version, name, 1, pos)
        record('invoice', 'Invoice', 1, 1)
        variants = ['independent', 'session', 'php']
        for p in (1, 4, 8):
            for pos, variant in enumerate(variants[i % 3:] + variants[:i % 3], 1):
                record('session', 'PoolSession/' + variant, p, pos)
        print('embedding round', i+1, flush=True)
    if not args.smoke:
        with (folder / 'embedding.csv').open('x', encoding='utf-8', newline='') as f:
            writer = csv.writer(f, lineterminator='\n')
            writer.writerow(('round,benchmark,procs,position,version,n,ns_op,bytes_op,allocs_op,'
                             'installs_op,method_hits_op').split(','))
            writer.writerows(rows)


def timing_deadlines(repo, folder, label):
    """Only for opt-in timing on shared machines with long scheduling stalls."""
    changes = {
        'examples/showcase/rules/suite.go': ('100 * time.Millisecond', '1000 * time.Millisecond', 1),
        'examples/web/pricing.go': ('100 * time.Millisecond', '1000 * time.Millisecond', 1),
        'examples/web/http.go': ('250*time.Millisecond', '2500*time.Millisecond', 2),
    }
    overlay = {}
    for name, (old, new, count) in changes.items():
        source = repo / name
        body = source.read_text(encoding='utf-8')
        require(body.count(old) == count, f'unexpected deadline in {source}')
        target = folder / f'{label}-{source.name}'
        target.write_text(body.replace(old, new), encoding='utf-8')
        overlay[str(source)] = str(target)
    config = folder / f'{label}-deadlines.json'
    config.write_text(json.dumps({'Replace': overlay}), encoding='utf-8')
    return ['-overlay', config]


def runtime_pairs(args, folder):
    """Compare method calls, VM runs and concurrent requests on unchanged inputs."""
    groups = ('ranking', 'stream', 'review', 'freight', 'build', 'stock')
    jobs = [('methods', 'MethodCalls/'+n, 1) for n in ('units', 'row', 'pair', 'batch')]
    jobs.extend(('rules', 'ShowcaseVM/'+g, 1) for g in groups)
    jobs.extend(('rules', 'ShowcaseParallel', p) for p in (1, 2, 4, 8, 14))
    jobs.extend(('web', work, p) for p in (1, 4) for work in ('Quote/Pool', 'HTTPQuote'))
    # Isolate the effect of affinity without changing slot or worker counts.
    followup = bool(args.pair_cores)
    if followup:
        jobs = [job for job in jobs if job[2] == 4]
    rounds, duration = (16, '850ms') if followup else (8, '420ms')
    masks = (None, args.pair_cores) if followup else (None,)
    for label, repo in [('before', args.before), ('current', ROOT)]:
        require(repo.is_absolute() and (repo/'go.mod').read_bytes() == (ROOT/'go.mod').read_bytes(),
                'expected a reviewed local repository with matching go.mod')
        flags = timing_deadlines(repo, folder, label) if args.long_deadlines else []
        for target, package in [('methods', ROOT/'method_benchmark_test.go'),
                                ('rules', './examples/showcase/rules'), ('web', './examples/web')]:
            if target == 'methods' and followup:
                continue
            if target != 'methods' and label == 'before':
                def inputs(base):
                    return {p.relative_to(base): p.read_bytes() for p in (base/package).rglob('*')
                            if p.is_file() and p.suffix in ('.go', '.php', '.html', '.js', '.css', '.svg')}
                require(inputs(repo) == inputs(ROOT), f'example mismatch: {package}')
            subprocess.run(['go', 'test', '-c', *flags, '-o', folder/f'{label}-{target}.test', package],
                           cwd=repo, env={**os.environ, **GO}, check=True, timeout=300)
    rows = []
    for i in range(1 if args.smoke else rounds):
        versions = ('current', 'before') if i % 2 == 0 else ('before', 'current')
        for target, name, p in jobs:
            for mask in masks:
                label = name
                if followup:
                    label += '/fixed' if mask else '/free'
                for pos, version in enumerate(versions, 1):
                    row = sample(folder, f'{version}-{target}.test', name, p, args.core, args.smoke,
                                 affinity=mask, duration=duration)
                    fields = [i+1, label, p, pos, version, *row, 10 if args.long_deadlines else 1]
                    if followup:
                        fields.append(mask or '')
                    rows.append(fields)
        print('runtime round', i+1, flush=True)
    if not args.smoke:
        file = 'runtime-scale.csv' if followup else 'runtime.csv'
        header = 'round,benchmark,procs,position,version,n,ns_op,bytes_op,allocs_op,deadline_factor'
        with (folder / file).open('x', encoding='utf-8', newline='') as f:
            writer = csv.writer(f, lineterminator='\n')
            writer.writerow((header + (',cpus' if followup else '')).split(','))
            writer.writerows(rows)


def preview(args, folder):
    """Keep the same four slots and limits for both builds and all worker counts."""
    for label, experiment in [('go', ''), ('simd', 'simd')]:
        binary = folder / (label + '.test')
        subprocess.run(['go', 'test', '-c', '-o', binary, './examples/json'],
                       cwd=ROOT, env={**os.environ, **GO, 'GOEXPERIMENT': experiment},
                       check=True, timeout=300)
    rows = []
    for i in range(1 if args.smoke else 6):
        for j, name in enumerate(('short', 'mixed', 'escaped')):
            case = 'Preview/' + name
            for k, p in enumerate((1, 4, 8, 14)):
                order = ('go', 'simd') if (i+j+k) % 2 == 0 else ('simd', 'go')
                for pos, label in enumerate(order, 1):
                    row = sample(folder, label + '.test', case, p, args.core, args.smoke)
                    rows.append([i+1, case, p, pos, label, *row])
        print('preview round', i+1, flush=True)
    if not args.smoke:
        with (folder / 'preview.csv').open('x', encoding='utf-8', newline='') as f:
            writer = csv.writer(f, lineterminator='\n')
            writer.writerow('round benchmark procs position version n ns_op bytes_op allocs_op'.split())
            writer.writerows(rows)


def latency(args, folder):
    """Use a fresh four-P process for each client count and GC setting."""
    binary = folder / 'latency.test'
    subprocess.run(['go', 'test', '-c', '-tags=soak', '-o', binary, './examples/showcase/rules'],
                   cwd=ROOT, env={**os.environ, **GO}, check=True, timeout=300)
    fields = 'clients calls elapsed_ns p50_ns p95_ns p99_ns p999_ns max_ns wait99_ns vm99_ns gc pause_ns'.split()
    pattern = ' '.join(field + r'=(\d+)' for field in fields)
    results = []
    for i in range(1 if args.smoke else 6):
        for k in range(3):
            clients = (4, 8, 16)[(i+k) % 3]
            for j in range(3):
                goal = (50, 100, 200)[(i+k+(j if i < 3 else -j)) % 3]
                cmd = [binary, '-test.v', '-test.cpu=4', f'-test.run=^TestShowcaseLatency$/^{clients}$']
                if args.smoke:
                    cmd.append('-test.short')
                p = subprocess.run(cmd, cwd=ROOT, env={'GOMAXPROCS': '4', 'GOGC': str(goal), 'LC_ALL': 'C'},
                                   check=True, capture_output=True, text=True, timeout=90)
                rows = re.findall(pattern, p.stdout)
                require(not p.stderr and p.stdout.endswith('PASS\n') and len(rows) == 1 and
                        int(rows[0][0]) == clients and int(rows[0][1]) == (288 if args.smoke else 103680),
                        f'invalid latency run {i+1} {clients} {goal}')
                results.append([i+1, goal, *rows[0]])
        print('latency round', i+1, flush=True)
    if not args.smoke:
        with (folder / 'latency.csv').open('x', encoding='utf-8', newline='') as f:
            writer = csv.writer(f, lineterminator='\n')
            writer.writerow(['round', 'gogc', *fields])
            writer.writerows(results)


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
            for position, name in enumerate(order, 1):
                row = sample(folder, binary.name, name, p, args.core, args.smoke)
                results.append([i+1, p, position, name, *row])
        print('web round', i+1, flush=True)
    if not args.smoke:
        with (folder / 'web.csv').open('x', encoding='utf-8', newline='') as f:
            writer = csv.writer(f, lineterminator='\n')
            writer.writerow('round,procs,position,benchmark,n,ns_op,bytes_op,allocs_op'.split(','))
            writer.writerows(results)


def builtin_pool(args, folder):
    """Exercise the same reset, callback, autoload and JSON checks at every pool size."""
    subprocess.run(['go', 'test', '-c', '-o', folder / 'pool.test', './pool'],
                   cwd=ROOT, env={**os.environ, **GO}, check=True, timeout=300)
    rows = []
    for i in range(1 if args.smoke else 8):
        counts = [1, 4, 8, 14]
        for p in counts if i % 2 == 0 else counts[::-1]:
            row = sample(folder, 'pool.test', 'BuiltinPool', p, args.core, args.smoke)
            rows.append([i + 1, p, *row])
        print('pool round', i+1, flush=True)
    if not args.smoke:
        with (folder / 'pool.csv').open('x', encoding='utf-8', newline='') as f:
            writer = csv.writer(f, lineterminator='\n')
            writer.writerow('round,procs,n,ns_op,bytes_op,allocs_op'.split(','))
            writer.writerows(rows)


def builtin_gc(folder, smoke):
    """Repeat the same isolation checks with a fixed pool through forced collections."""
    binary = folder / 'pool-soak.test'
    subprocess.run(['go', 'test', '-tags=soak', '-c', '-o', binary, './pool'],
                   cwd=ROOT, env={**os.environ, **GO}, check=True, timeout=300)

    def execute(test, gc):
        name = 'TestBuiltinPool' + test
        proc = subprocess.run([binary, '-test.run=^' + name + '$', '-test.cpu=8', '-test.v'],
                              cwd=ROOT, env={'GOMAXPROCS': '8', 'GOGC': str(gc), 'LC_ALL': 'C'},
                              text=True, capture_output=True, stdin=subprocess.DEVNULL,
                              check=True, timeout=1200)
        require(not proc.stderr and f'--- PASS: {name} ' in proc.stdout and
                proc.stdout.endswith('PASS\n'), f'failed {name} GOGC={gc}')
        (folder / f'{test}-{gc}.txt').write_text(proc.stdout, encoding='utf-8')
        print(test, 'GOGC', gc, flush=True)
        return proc.stdout

    if smoke:
        execute('Isolation', 100)
        return
    fields = ('requests ok stopped rebuilt heap_bytes objects gc_cycles '
              'goroutines allocated_bytes pause_ns').split()
    pattern = re.compile(' '.join(key + r'=(\d+)' for key in fields) + '$', re.MULTILINE)
    for filename, test, settings, interval in [('gc.csv', 'Soak', (50, 100, 200), 1),
                                                ('gc-long.csv', 'Retention', (100,), 20)]:
        with (folder / filename).open('x', encoding='utf-8', newline='') as f:
            writer = csv.writer(f, lineterminator='\n')
            writer.writerow(['gogc', *fields])
            for gc in settings:
                values = pattern.findall(execute(test, gc))
                require([int(v[0]) for v in values] == [i * interval * 20004 for i in range(51)],
                        f'incomplete {test} samples for GOGC={gc}')
                writer.writerows((gc, *v) for v in values)


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument('--recheck', action='store_true', help='repeat the two Web regression checks with --pair-cores')
    ap.add_argument('--repeat', action='append', metavar='Group/name/procs',
                    help='repeat one paired job for 24 rounds, can be specified more than once')
    ap.add_argument('--builtin-gc', action='store_true', help='measure VM pool heap retention in four runs')
    ap.add_argument('--builtins', action='store_true', help='compare builtin calls, native PHP and VM pools')
    ap.add_argument('--calls', action='store_true', help='benchmark the six warm functions, optionally with PHP')
    ap.add_argument('--showcase', action='store_true', help='benchmark all six PHP examples and array iteration')
    ap.add_argument('--embedding', action='store_true', help='compare host calls, classes and sessions')
    ap.add_argument('--runtime', action='store_true', help='compare methods, VM and requests with --before. Add --pair-cores to retest 4-P jobs only')
    ap.add_argument('--long-deadlines', action='store_true',
                    help='--runtime only: 10x example deadlines for both benchmark builds via go -overlay')
    ap.add_argument('--preview', action='store_true', help='compare default and SIMD builds of the JSON example')
    ap.add_argument('--latency', action='store_true', help='measure queue and VM latency on four shared slots')
    ap.add_argument('--web', action='store_true', help='benchmark the Web example in-process')
    ap.add_argument('--core', type=int)
    ap.add_argument('--php', type=Path, help='absolute path to trusted PHP 8.5 CLI')
    ap.add_argument('--library-dir', type=Path, help='optional trusted Linux library directory')
    ap.add_argument('--before', type=Path, help='also build this reviewed local baseline repository')
    ap.add_argument('--pair-cores', help='four comma-separated CPU numbers for a paired Go comparison')
    ap.add_argument('--smoke', action='store_true', help='check all results without collecting timings')
    args = ap.parse_args()
    if args.builtin_gc and any(v is not None and v is not False for k, v in vars(args).items()
                               if k not in ('builtin_gc', 'smoke')):
        ap.error('--builtin-gc accepts only --smoke')
    if args.core is None:
        args.core = min(os.sched_getaffinity(0))
    if args.builtins and (args.calls or args.showcase or args.before or args.repeat or args.recheck or
                          args.web or args.latency or args.embedding or args.runtime or args.preview or args.pair_cores):
        ap.error('--builtins accepts only --core, --php, --library-dir and --smoke')
    if args.long_deadlines and not args.runtime:
        ap.error('--long-deadlines is only valid with --runtime')
    if args.embedding and args.runtime:
        ap.error('choose --embedding or --runtime')
    if (args.runtime or args.embedding) and (
            not args.before or args.calls or args.showcase or args.latency or args.web or args.repeat or
            args.recheck or args.php or args.library_dir or (args.embedding and args.pair_cores)):
        ap.error('--runtime and --embedding require --before and cannot be combined with another benchmark or PHP flags')
    if args.recheck and args.repeat:
        ap.error('choose either --repeat or --recheck')
    if (args.recheck or args.repeat) and not args.pair_cores:
        ap.error('--repeat and --recheck require --pair-cores and --before')
    if args.preview and (args.latency or args.calls or args.web or args.showcase or args.before or
                         args.php or args.pair_cores or args.library_dir or args.embedding or args.runtime):
        ap.error('--preview accepts only --core and --smoke')
    if args.latency and (args.calls or args.web or args.showcase or args.before or args.php or
                         args.pair_cores or args.library_dir):
        ap.error('--latency runs independently of other benchmarks')
    if args.calls and (args.web or args.showcase or args.pair_cores):
        ap.error('--calls cannot be combined with --web, --showcase or --pair-cores')
    if args.showcase and (args.web or args.php or args.pair_cores or args.library_dir):
        ap.error('--showcase accepts only --core, --before and --smoke')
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
    if args.builtin_gc:
        builtin_gc(folder, args.smoke)
        print('PASS', folder)
        return
    if args.showcase or args.web or args.calls or args.latency or args.runtime or args.embedding or args.preview:
        if args.embedding:
            embedding(args, folder)
        elif args.runtime:
            runtime_pairs(args, folder)
        elif args.preview:
            preview(args, folder)
        elif args.latency:
            latency(args, folder)
        elif args.calls:
            calls(args, folder)
        elif args.showcase:
            showcase(args, folder)
        else:
            web(args, folder)
        print('PASS', folder)
        return
    if args.builtins:
        subprocess.run(['go', 'test', '-c', '-o', folder / 'current-root.test', '.'],
                       cwd=ROOT, env={**os.environ, **GO}, check=True, timeout=300)
    else:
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
        for group in ('builtins',) if args.builtins else SUITES:
            for engine in order:
                if args.builtins:
                    engine = {'current': 'planned', 'before': 'generic'}.get(engine, engine)
                if (engine == 'before' and not args.before) or (engine in PHP and not args.php):
                    continue
                print(block, group, engine, flush=True)
                rows, runtime = measure(args, folder, block, group, engine, names[group])
                samples.extend((block, group, engine, *row) for row in rows)
                if runtime:
                    runtimes.append((block, group, engine, *runtime))
    if args.builtins:
        builtin_pool(args, folder)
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
