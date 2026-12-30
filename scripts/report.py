"""Validate and summarize saved benchmark CSV files. No executables run."""
from collections import Counter, defaultdict
import csv
import itertools
import math
import re
from pathlib import Path
from statistics import median
import sys

DATA = Path(__file__).resolve().parent.parent / 'docs/bench'
GROUPS = dict(language=3, extended=10, general=6, representative=4, validation=6,
              mixed=8, transfer=8, scenarios=5)
NATIVE = {'cli', 'opcache', 'jit'}
ORDERS = (
    ('current', 'before', 'jit', 'opcache', 'cli'),
    ('cli', 'opcache', 'jit', 'before', 'current'),
    ('before', 'opcache', 'current', 'jit', 'cli'),
)


def require(condition, reason):
    if not condition:
        raise ValueError(reason)


def read(path):
    with path.open(encoding='utf-8', newline='') as f:
        for row in csv.DictReader(f):
            require(None not in row and None not in row.values(), f'malformed row in {path}')
            yield row


def runtime(path, sequence):
    modes, versions = [], set()
    for r in read(path):
        engine = r['engine']
        versions.add(r['version'])
        modes.append((int(r['block']), r['group'], engine))
        require(re.fullmatch(r'8[.]5[.][0-9]+(?:[-+][a-zA-Z0-9.-]+)?', r['version']) and
                int(r['opcache']) == int(engine != 'cli') and
                (engine == 'cli' or int(r['cached']) >= 2) and
                int(r['jit_enabled']) == int(r['jit_on']) == int(engine == 'jit') and
                (engine != 'jit' or (r['jit_kind'] == '5' and int(r['jit_buffer']) > 0)), r)
    require(len(versions) == 1 and modes == [x for x in sequence if x[2] in NATIVE],
            'missing or out-of-order PHP configuration')


def timings(folder, initial=False, *, builtin=False):
    prefix = 'initial-' if initial else ''
    groups = {'scenarios': 5} if initial else {'builtins': 11} if builtin else GROUPS
    data, names, iterations = defaultdict(list), {}, {}
    order, engines = [], set()
    for r in read(folder / (prefix + 'timings.csv')):
        block, group, mode, name = int(r['block']), r['group'], r['engine'], r['function']
        if builtin:
            require(mode in NATIVE or mode in ('planned', 'generic'), r)
            mode = {'planned': 'current', 'generic': 'before'}.get(mode, mode)
        key = block, group, mode
        if not order or key != order[-1]:
            order.append(key)
        engines.add(mode)
        require(names.setdefault(name, group) == group and group in groups, r)
        series = data[name, mode, block]
        dt, n = float(r['ns_op']), int(r['n'])
        require(len(series) + 1 == int(r['sample']) and math.isfinite(dt) and dt > 0 and n > 0, r)
        if mode in NATIVE:
            require(iterations.setdefault(name, n) == n and not r['bytes_op'] and not r['allocs_op'], r)
        else:
            require(int(r['bytes_op']) >= 0 and int(r['allocs_op']) >= 0, r)
        series.append(dt)
    require(Counter(names.values()) == groups and 'current' in engines, 'missing work or wrong groups')
    expected = [(b, group, mode) for b, seq in enumerate(ORDERS, 1)
                for group in groups for mode in seq if mode in engines]
    require(order == expected, 'unexpected process order')
    if engines & NATIVE:
        require(engines >= NATIVE, 'missing PHP mode')
        runtime(folder / (prefix + 'php.csv'), order)
    result = {}
    for name in names:
        for mode in engines:
            parts = [data[name, mode, b] for b in (1, 2, 3)]
            require(all(len(p) == 5 for p in parts), (name, mode))
            result[name, mode] = [median(p) for p in parts]
    return names, result, [e for e in ('current', 'before', 'cli', 'opcache', 'jit') if e in engines]


def compare(names, times, engine):
    ratios = []
    faster = slower = 0
    for name in names:
        current, other = times[name, 'current'], times[name, engine]
        ratios.append(median(other) / median(current))
        faster += all(x <= 0.9 * y for x, y in zip(current, other))
        slower += all(x >= 1.1 * y for x, y in zip(current, other))
    return sum(x > 1 for x in ratios), faster, slower, median(ratios)


def check_go(folder, published):
    groups = Counter()
    series = defaultdict(list)
    for r in read(folder / 'go.csv'):
        key = r['version'], r['benchmark'], int(r['procs']), int(r['round'])
        s = series[key]
        dt = float(r['ns_op'])
        require(len(s) + 1 == int(r['sample']) and math.isfinite(dt) and dt > 0 and
                int(r['n']) > 0 and int(r['bytes_op']) >= 0 and int(r['allocs_op']) >= 0, r)
        require(key[0] in ('before', 'current') and key[2] > 0 and key[3] > 0, r)
        if key[1].startswith('Batch/') and int(r['n']) >= 5:
            require(float(r['ns_value']) > 0 and abs(1024 * float(r['ns_value']) / dt - 1) < 0.02, r)
        if key[1].startswith('Package/'):
            require(float(r['bytes_file']) > 0, r)
        s.append(dt)
        groups[key[0], key[1].split('/')[0]] += 1
    require(series, 'empty Go results')
    if published:
        expected = {(v, suite): size * 6 for v in ('before', 'current') for suite, size in
                    [('Scale', 20), ('Request', 14), ('Prepared', 10), ('Embedding', 4)]}
        for suite, size in [('Compile', 1), ('Run', 10), ('Call', 1), ('Batch', 3), ('Package', 12)]:
            expected['current', suite] = size * 5
        expected['current', 'Specialization'] = 37 * 3 * 3
        require(groups == expected, groups)
        comparable = set()
        for (v, name, p, block), d in series.items():
            suite = name.split('/')[0]
            repeated = suite in {'Scale', 'Request', 'Prepared', 'Embedding'}
            require(len(d) == (3 if repeated or suite == 'Specialization' else 5), (v, name, p, block))
            if repeated:
                require(block in ((1, 4) if v == 'current' else (2, 3)), name)
                comparable.add((name, p))
            else:
                require(block == 1 and v == 'current' and p == 1, name)
        require(len(comparable) == 48 and
                all((v, name, p, i) in series for name, p in comparable
                    for i, v in enumerate(('current', 'before', 'before', 'current'), 1)),
                'incomplete comparisons')
        for suite, cpus in [('Scale', {1, 2, 4, 8, 14}), ('Request', {1, 4}),
                            ('Embedding', {1}), ('Prepared', {1})]:
            tasks = {n for n, _ in comparable if n.startswith(suite + '/')}
            for name in tasks:
                require({p for n, p in comparable if n == name} == cpus, name)
    tests = Counter()
    operations = 0
    for r in read(folder / 'gc.csv'):
        key = r['workload'], int(r['procs']), int(r['gogc'])
        tests[key] += 1
        require(tests[key] == int(r['round']) and int(r['workers']) == key[1] and
                0 < int(r['p50_ns']) <= int(r['p95_ns']) <= int(r['p99_ns']) and
                int(r['ops_s']) > 0 and int(r['n']) > 0, r)
        require((not published or int(r['n']) == 100000) and
                all(0 <= float(r[k]) < math.inf for k in
                    ('bytes_op', 'allocs_op', 'auto_gc', 'pause_us', 'live_bytes', 'live_objects')), r)
        operations += int(r['n'])
    if published:
        expected = {(w, p, 100): 5 for p in (4, 14) for w in ('bound', 'rules', 'fresh')}
        expected.update({('cycles', 4, 100): 10, ('rules', 4, 50): 5, ('rules', 4, 200): 5})
        require(tests == expected and operations == 5_000_000, tests)
    print('Go samples', sum(groups.values()), 'GC operations', operations)


def paired(folder, names=None, filename='paired.csv'):
    repeat = filename in ('web-repeat.csv', 'repeat.csv', 'focused.csv')
    rounds = 24 if repeat else 6
    scaling = filename == 'runtime-scale.csv'
    if scaling:
        rounds = 16
    elif filename == 'runtime.csv':
        rounds = 8
    pairs = defaultdict(dict)
    seen = []
    for r in read(folder / filename):
        block, pos = int(r['round']), int(r['position'])
        job = r['benchmark'], int(r['procs'])
        versions = ('current', 'before') if block % 2 else ('before', 'current')
        require(1 <= block <= rounds and pos in (1, 2) and r['version'] == versions[pos-1] and
                r['version'] not in pairs[block, job] and int(r['n']) > 0 and
                int(r['bytes_op']) >= 0 and int(r['allocs_op']) >= 0 and
                0 < float(r['ns_op']) < math.inf, r)
        pairs[block, job][r['version']] = float(r['ns_op'])
        seen.append((block, job, pos))
    jobs = [job for block, job in pairs if block == 1]
    if scaling:
        expected = [(name + '/' + mode, 4) for name in ('ShowcaseParallel', 'Quote/Pool', 'HTTPQuote')
                    for mode in ('free', 'fixed')]
        require(jobs == expected, 'unexpected four-worker workloads')
    elif filename == 'runtime.csv':
        expected = [('MethodCalls/'+n, 1) for n in ('units', 'row', 'pair', 'batch')]
        expected.extend(('ShowcaseVM/'+g, 1) for g in ('ranking', 'stream', 'review', 'freight', 'build', 'stock'))
        expected.extend(('ShowcaseParallel', p) for p in (1, 2, 4, 8, 14))
        expected.extend((n, p) for p in (1, 4) for n in ('Quote/Pool', 'HTTPQuote'))
        require(jobs == expected, 'unexpected runtime workloads')
    else:
        require(1 <= len(jobs) <= 64 if repeat else len(jobs) == 64, 'wrong number of paired jobs')
    require(seen == [(b, j, p) for b in range(1, rounds+1)
                     for j in jobs for p in (1, 2)], 'incomplete pairs')
    if filename == 'web-repeat.csv':
        require(jobs == [('Request/Session', 4), ('Mixed/stockTags', 1)], 'unexpected repeat jobs')
    elif names:
        expected = {(g.capitalize() + '/' + n, 1) for n, g in names.items()}
        expected.update(('Embedding/' + n, 1) for n in ['Integers', 'Rows', 'Reuse', 'PairCall'])
        for p in (1, 4):
            expected.update((n, p) for n in ['Request/SharedNew', 'Request/Session',
                            'Scale/FreshSession', 'Scale/Rules', 'Scale/Bound'])
        require((set(jobs) <= expected if repeat else set(jobs) == expected), 'unexpected paired jobs')
    return {job: [pairs[b, job]['before'] / pairs[b, job]['current'] for b in range(1, rounds+1)]
            for job in jobs}


def pgo(folder):
    series = defaultdict(list)
    for row in read(folder / 'pgo.csv'):
        n, job, mode = int(row['round']), row['benchmark'], row['mode']
        require(1 <= n <= 4 and mode == ('off', 'on', 'on', 'off')[n - 1], row)
        samples = series[job, n]
        dt = float(row['ns_op'])
        require(int(row['sample']) == len(samples) + 1 and 0 < dt < math.inf and
                int(row['n']) > 0 and int(row['bytes_op']) >= 0 and int(row['allocs_op']) >= 0, row)
        samples.append(dt)
    jobs = sorted({job for job, block in series})
    require(Counter(job.split('/')[0] for job in jobs) ==
            {'Transfer': 8, 'Scenarios': 5, 'Request': 2}, 'incomplete PGO suites')
    for job in jobs:
        require(all(len(series[job, i]) == 3 for i in range(1, 5)), job)
    return {job: (median(series[job, 1] + series[job, 4]), median(series[job, 2] + series[job, 3]))
            for job in jobs}


def capacity(folder):
    sizes = [(1, 1024), (64, 16384), (64, 131072), (124, 262144)]
    samples = defaultdict(list)
    boxes = {}
    for row in read(folder / 'large.csv'):
        r = {k: int(v) for k, v in row.items()}
        group = r['modules'], r['literal_bytes_each']
        require(group in sizes and r['iteration'] == len(samples[group]) + 1 and
                r['box_bytes'] == boxes.setdefault(group, r['box_bytes']) and
                r['box_bytes'] > group[0] * group[1] and
                min(r['open_ns'], r['alloc_bytes'], r['alloc_count']) > 0, row)
        samples[group].append(r['open_ns'])
    require(list(samples) == sizes and all(len(v) == 5 for v in samples.values()),
            'incomplete large package measurements')
    status = (folder / 'large.txt').read_text(encoding='utf-8').splitlines()
    require(len(status) == 2 and all(s.endswith(' PASS') for s in status), 'missing boundary checks')
    for (count, size), values in samples.items():
        print('Open modules', count, 'bytes/constant', size, 'median ns', median(values))
    for name, updates, workers in [('reload.txt', 4096, 32), ('reload-race.txt', 512, 16)]:
        lines = (folder / name).read_text(encoding='utf-8').splitlines()
        require(lines and lines[-1] == 'PASS', 'incomplete reload check')
        rows = list(csv.DictReader(lines[:-1]))
        require(len(rows) * 128 == updates, 'missing reload samples')
        for block, row in enumerate(rows, 1):
            r = {k: int(v) for k, v in row.items()}
            require(r['updates'] == block * 128 and
                    r['checked_requests'] == block * 128 * workers * 2 and
                    r['goroutines'] > 0, row)
        print(name, 'updates', updates, 'requests', updates * workers * 2)


def calls(folder, published):
    groups = ('ranking', 'stream', 'review', 'freight', 'build', 'stock')
    all_modes = ('current', 'before', 'cli', 'opcache', 'jit')
    samples = defaultdict(list)
    seen = []
    for row in read(folder / 'calls.csv'):
        block, pos = int(row['round']), int(row['position'])
        group, engine = row['group'], row['engine']
        ns, count = float(row['ns_op']), int(row['n'])
        require(0 < ns < math.inf and count > 0, row)
        if engine in NATIVE:
            require(count >= 9000 and count % 3 == 0 and not row['bytes_op'] and not row['allocs_op'], row)
        else:
            require(int(row['bytes_op']) >= 0 and int(row['allocs_op']) >= 0, row)
        seen.append((block, group, pos, engine))
        samples[group, engine].append(ns)
    present = {engine for _, engine in samples}
    require('current' in present and (not present & NATIVE or NATIVE <= present), 'missing engine')
    modes = [engine for engine in all_modes if engine in present or published]
    expected = []
    for i in range(8):
        offset = (i % 4) % len(modes)
        order = modes[offset:] + modes[:offset]
        if i >= 4:
            order.reverse()
        for group in groups[i % len(groups):] + groups[:i % len(groups)]:
            expected.extend((i+1, group, pos, mode) for pos, mode in enumerate(order, 1))
    require(seen == expected, 'unexpected function samples or run order')
    if present & NATIVE:
        runtime(folder / 'calls-php.csv', [(b, g, e) for b, g, _, e in expected])
    print('Warm function samples', len(seen))
    print('median_ns', *modes)
    for group in groups:
        print(group, *(round(median(samples[group, e]), 4) for e in modes))
    if 'before' in present:
        print('warm_function median_before_over_current faster_pairs')
        for group in groups:
            ratios = [a / b for a, b in zip(samples[group, 'before'], samples[group, 'current'])]
            print(group, f'{median(ratios):.4f}', sum(x > 1 for x in ratios))


def showcase(folder, published=False):
    groups = ('ranking', 'stream', 'review', 'freight', 'build', 'stock')
    procs = (1, 2, 4, 8, 14)
    expected, seen, samples = [], [], defaultdict(list)
    for row in read(folder / 'showcase.csv'):
        name, p, version = row['benchmark'], int(row['procs']), row['version']
        ns, size, allocs = float(row['ns_op']), int(row['bytes_op']), int(row['allocs_op'])
        require(int(row['n']) > 0 and 0 < ns < math.inf and size >= 0 and allocs >= 0, row)
        seen.append((int(row['round']), name, p, int(row['position']), version))
        samples[name, p, version].append((ns, size, allocs))
    both = published or any(version == 'before' for _, _, version in samples)
    for i in range(8):
        versions = ('current', 'before') if i % 2 == 0 else ('before', 'current')
        for group in groups[i % len(groups):] + groups[:i % len(groups)]:
            for pos, version in enumerate(versions if both else ('current',), 1):
                expected.append((i+1, 'ShowcaseVM/' + group, 1, pos, version))
            expected.append((i+1, 'Showcase/' + group, 1, 1, 'current'))
        for p in (procs if i % 2 == 0 else procs[::-1]):
            expected.append((i+1, 'ShowcaseParallel', p, 1, 'current'))
        methods = ('Pairs', 'PairAt')
        for pos, method in enumerate(methods if i % 2 == 0 else methods[::-1], 1):
            expected.append((i+1, 'ArrayIteration/' + method, 1, pos, 'current'))
    require(seen == expected, 'unexpected showcase samples or run order')
    print('Showcase samples', len(seen))
    print('benchmark procs version median_ns median_bytes median_allocs')
    for key, series in samples.items():
        print(*key, *(median(column) for column in zip(*series)))
    if both:
        print('VM workload paired_median_before_over_current faster_pairs')
        for group in groups:
            key = 'ShowcaseVM/' + group
            ratios = [a[0] / b[0] for a, b in zip(samples[key, 1, 'before'], samples[key, 1, 'current'])]
            print(group, f'{median(ratios):.4f}', sum(x > 1 for x in ratios))


def web(folder):
    variants = ('Quote/Fresh', 'Quote/PoolReset', 'Quote/Pool', 'HTTPQuote')
    procs = (1, 2, 4, 8, 14)
    expected, seen, samples = [], [], defaultdict(list)
    for i in range(8):
        names = variants[i % 4:] + variants[:i % 4]
        for p in (procs if i % 2 == 0 else procs[::-1]):
            for pos, name in enumerate(names if i < 4 else names[::-1], 1):
                expected.append((i+1, p, pos, name))
    for row in read(folder / 'web.csv'):
        name, p = row['benchmark'], int(row['procs'])
        ns, size, allocs = float(row['ns_op']), int(row['bytes_op']), int(row['allocs_op'])
        require(int(row['n']) > 0 and 0 < ns < math.inf and size > 0 and allocs > 0, row)
        seen.append((int(row['round']), p, int(row['position']), name))
        samples[p, name].append((ns, size, allocs))
    require(seen == expected, 'unexpected web samples or run order')
    print('Web samples', len(seen))
    print('procs benchmark median_ns median_bytes median_allocs')
    for p in procs:
        for name in variants:
            print(p, name, *(median(column) for column in zip(*samples[p, name])))


def preview(folder):
    rows = list(read(folder / 'preview.csv'))
    require(len(rows) == 6 * 3 * 4 * 2, 'unexpected number of preview samples')
    samples = defaultdict(list)
    for n, row in enumerate(rows):
        i, left = divmod(n, 24)
        j, left = divmod(left, 8)
        k, pos = divmod(left, 2)
        case = 'Preview/' + ('short', 'mixed', 'escaped')[j]
        p = (1, 4, 8, 14)[k]
        label = ('go', 'simd')[(i+j+k+pos) % 2]
        ns = float(row['ns_op'])
        size, alloc = int(row['bytes_op']), int(row['allocs_op'])
        require((int(row['round']), row['benchmark'], int(row['procs']), int(row['position']), row['version'])
                == (i+1, case, p, pos+1, label) and int(row['n']) > 1 and math.isfinite(ns)
                and ns > 0 and size >= 0 and alloc >= 0, row)
        samples[case, p, label].append((ns, size, alloc))
    print('preview workers build ns/op B/op allocs/op')
    for job, series in sorted(samples.items()):
        print(*job, *(round(median(col), 1) for col in zip(*series)))


def latency(folder):
    samples = defaultdict(list)
    expected = [(i+1, (4, 8, 16)[(i+k) % 3], (50, 100, 200)[(i+k+(j if i < 3 else -j)) % 3])
                for i in range(6) for k in range(3) for j in range(3)]
    seen = []
    for row in read(folder / 'latency.csv'):
        b, clients, goal = map(int, (row['round'], row['clients'], row['gogc']))
        seen.append((b, clients, goal))
        n, elapsed = int(row['calls']), int(row['elapsed_ns'])
        ns = [int(row[f + '_ns']) for f in ('p50', 'p95', 'p99', 'p999', 'max')]
        wait, vm = int(row['wait99_ns']), int(row['vm99_ns'])
        gc, pause = int(row['gc']), int(row['pause_ns'])
        require(n == 103680 and ns[0] > 0 and ns == sorted(ns) and ns[-1] <= elapsed and
                0 <= wait <= ns[2] and 0 <= vm <= ns[2] and gc >= 0 and 0 <= pause <= elapsed, row)
        samples[clients, goal].append([n * 1e9 / elapsed, *ns, wait, vm, gc, pause])
    require(seen == expected, 'unexpected latency cases or order')
    print('Showcase latency samples', len(seen))
    print('clients GOGC rps p50_ns p95_ns p99_ns p999_ns max_ns wait99_ns vm99_ns gc pause_ns')
    for job, series in sorted(samples.items()):
        print(*job, *(round(median(col), 1) for col in zip(*series)))


def loopback(folder):
    samples = []
    for row in read(folder / 'web-loopback.csv'):
        turns, elapsed = int(row['calls']), int(row['elapsed_ns'])
        ns = [int(row[field + '_ns']) for field in ['p50', 'p95', 'p99', 'max']]
        require(int(row['round']) == len(samples)+1 and int(row['clients']) == 16 and
                turns == 16384 and 0 < ns[0] and ns == sorted(ns) and ns[-1] <= elapsed, row)
        samples.append([turns * 1e9 / elapsed, *ns])
    require(len(samples) == 8, 'incomplete loopback samples')
    print('Loopback: medians of 8 runs, rps p50_ns p95_ns p99_ns max_ns')
    print(*(round(median(column), 1) for column in zip(*samples)))


def checked_sample(row):
    require(int(row['n']) > 0 and 0 < float(row['ns_op']) < math.inf, row)
    if row.get('engine') == 'php':
        require(not row['bytes_op'] and not row['allocs_op'], row)
        return (float(row['ns_op']),)
    result = float(row['ns_op']), int(row['bytes_op']), int(row['allocs_op'])
    require(min(result[1:]) >= 0, row)
    return result


def builtin_samples(folder, published=False):
    names, times, engines = timings(folder, builtin=True)
    expected = ('map', 'reduce', 'filters', 'sum', 'range', 'fields', 'labels', 'text',
                'columns', 'export', 'invoice')
    require(tuple(names) == tuple('batch_' + name for name in expected), 'unexpected builtin inputs')
    require('before' in engines and (not published or len(engines) == 5), 'missing builtin mode')
    alloc = defaultdict(list)
    for row in read(folder / 'timings.csv'):
        if row['engine'] == 'planned':
            alloc[row['function']].append((int(row['bytes_op']), int(row['allocs_op'])))
    print('Builtin samples', len(times) * 15)
    print('workload planned generic', *engines[2:], 'generic_over_planned bytes allocs')
    for name in names:
        values = [median(times[name, mode]) for mode in engines]
        print(name, *values, round(values[1] / values[0], 3), *map(median, zip(*alloc[name])))
    for mode in engines[1:]:
        wins, fast, slow, ratio = compare(names, times, mode)
        print('generic' if mode == 'before' else mode, f'{wins}/{len(names)}', fast, slow, round(ratio, 3))

    sizes, seen, samples = (1, 4, 8, 14), [], defaultdict(list)
    for row in read(folder / 'pool.csv'):
        p = int(row['procs'])
        seen.append((int(row['round']), p))
        samples[p].append(checked_sample(row))
    require(seen == [(i, p) for i in range(1, 9) for p in (sizes if i % 2 else sizes[::-1])],
            'unexpected builtin pool order')
    base = median(x[0] for x in samples[1])
    print('pool ns_op ops_sec speedup min_ops_sec max_ops_sec bytes allocs')
    for p in sizes:
        ns, sizes_b, counts = zip(*samples[p])
        t = median(ns)
        print(p, t, round(1e9/t), round(base/t, 3), round(1e9/max(ns)), round(1e9/min(ns)),
              median(sizes_b), median(counts))
    if published or (folder / 'gc.csv').exists() or (folder / 'gc-long.csv').exists():
        builtin_gc(folder)
        builtin_gc(folder, long_run=True)
    if published or (folder / 'paired.csv').exists():
        legacy, _, _ = timings(DATA / 'embedding')
        print('Paired regressions, v0.1.0 / current')
        slowest = []
        for filename in ('paired.csv', 'repeat.csv', 'focused.csv'):
            if filename != 'paired.csv' and not published and not (folder / filename).exists():
                continue
            ratios = paired(folder, legacy, filename)
            results = sorted((median(v), k) for k, v in ratios.items())
            if filename == 'paired.csv':
                slowest = [job for _, job in results[:3]]
            elif filename == 'focused.csv':
                require(list(ratios) == [('Extended/labels', 1), ('Embedding/Integers', 1),
                                         ('Scale/FreshSession', 1), ('Extended/totalItems', 1)],
                        'unexpected focused workloads')
            elif published:
                require(list(ratios) == slowest, 'expected repeat of the three lowest paired ratios')
            print(filename, 'samples', 2 * sum(map(len, ratios.values())),
                  'faster', sum(r > 1 for r, _ in results), 'of', len(results),
                  'median', round(median(r for r, _ in results), 3))
            print('benchmark procs median min max')
            for ratio, job in results:
                values = ratios[job]
                print(*job, round(ratio, 3), round(min(values), 3), round(max(values), 3))


def builtin_gc(folder, long_run=False):
    last, seen = {}, []
    filename = 'gc-long.csv' if long_run else 'gc.csv'
    settings, interval = ((100,), 20) if long_run else ((50, 100, 200), 1)
    for row in read(folder / filename):
        gc, n = int(row['gogc']), int(row['requests'])
        seen.append((gc, n))
        stops = (n // 20004 * 20000 + 126) // 127
        cycles = int(row['gc_cycles'])
        allocated, pause = int(row['allocated_bytes']), int(row['pause_ns'])
        require(allocated >= int(row['heap_bytes']) and pause >= 0 and
                (gc not in last or allocated > last[gc][-2] and pause >= last[gc][-1]), row)
        require(int(row['stopped']) == int(row['rebuilt']) == stops and
                int(row['ok']) == n - stops and 0 < int(row['objects']) <= int(row['heap_bytes']) and
                int(row['goroutines']) > 0 and (gc not in last or cycles >= last[gc][-3] + 2), row)
        last[gc] = (n, stops, int(row['heap_bytes']), int(row['objects']), cycles, allocated, pause)
    require(seen == [(gc, i * interval * 20004) for gc in settings for i in range(51)],
            f'unexpected samples in {filename}')
    print('GOGC requests stopped heap_bytes objects gc_cycles allocated_bytes pause_ns')
    for gc, values in last.items():
        print(gc, *values)


def embedding(folder):
    labels = {
        'Run': 'Sum10K Append1K Update1K Foreach1K Sort1K SortShuffled1K CustomSort1K CustomShuffled1K GoNative GoBind',
        'HostControls': 'Plain Request RequestHandle Diagnostics Profile Breakpoint',
        'LoopCheckpoints': ' '.join(f'{case}/{mode}' for case in ('sum', 'stream', 'append', 'each', 'rows')
                                    for mode in ('plain', 'cancel', 'deadline')),
        'TypedHost': 'Int Price Value Context ContextRead ContextValue ContextLoop',
        'ObjectLayout': 'Mutable Readonly',
        'Arguments': 'positional namedArgs referenceArgs callback method handleChannels',
        'EnumSeries': 'n5 n8 n12 n16 n256 n5000 cancel256 cancel5000',
    }
    jobs = ['ClassState64'] + [group+'/'+name for group, names in labels.items() for name in names.split()]
    jobs += [f'Polymorphic/classes{n}/adaptive{v}' for n in (1, 2, 4, 8) for v in ('false', 'true')]
    expected = []
    variants = ['independent', 'session', 'php']
    for i in range(8):
        order = ('current', 'before') if i % 2 == 0 else ('before', 'current')
        for job in jobs[i:] + jobs[:i]:
            expected.extend((i+1, job, 1, pos, v) for pos, v in enumerate(order, 1))
        expected.append((i+1, 'Invoice', 1, 1, 'invoice'))
        for p in (1, 4, 8):
            order = variants[i % 3:] + variants[:i % 3]
            expected.extend((i+1, 'PoolSession/'+name, p, pos, 'session') for pos, name in enumerate(order, 1))
    seen, data = [], defaultdict(list)
    for row in read(folder / 'embedding.csv'):
        job, p, v = row['benchmark'], int(row['procs']), row['version']
        seen.append((int(row['round']), job, p, int(row['position']), v))
        metrics = checked_sample(row)
        counts = row['installs_op'], row['method_hits_op']
        if job.startswith('Polymorphic/'):
            require(all(0 <= float(n) < math.inf for n in counts), row)
            metrics += tuple(map(float, counts))
        else:
            require(counts == ('', ''), row)
        data[job, p, v].append(metrics)
    require(seen == expected, 'wrong embedding samples or execution order')
    print('Embedding samples', len(seen))
    print('job p version ns B allocs [installs method_hits] [paired_before_over_current faster_pairs]')
    for (job, p, v), rows in data.items():
        summary = [median(col) for col in zip(*rows)]
        if v == 'current':
            ratios = [a[0]/b[0] for a, b in zip(data[job, p, 'before'], rows)]
            summary += [f'{median(ratios):.4f}', sum(x > 1 for x in ratios)]
        print(job, p, v, *summary)


def text_functions(folder, published, go_only=False, no_avx2=None):
    cases = {'JSON/'+name+'/'+fn for name in (
        'escapedunicode', 'nested', 'small', 'records', 'integers', 'scalars', 'ascii',
        'chinese', 'escaped', 'mixed', 'messages', 'unicodebreaks', 'paragraphs', 'separators')
             for fn in ('encode', 'decode', 'object', 'validate')}
    cases.update(f'MBLength/{name}/{n}' for name in ('ascii', 'chinese', 'mixed', 'invalid', 'utf16be', 'utf16le')
                 for n in (16, 1024, 65536))
    cases.update(f'StringCase/{name}/{n}' for name in ('ascii', 'mixed', 'unchanged')
                 for n in (24, 1024, 65536))
    cases.update(f'MBSubstring/{name}/{part}' for name in ('ascii', 'mixed')
                 for part in ('prefix', 'middle', 'end', 'full'))
    text_samples(folder / 'text.csv', cases, published, go_only, no_avx2)


def text_samples(path, cases, published, go_only=False, no_avx2=None):
    seen, values = [], defaultdict(list)
    configs = set()
    for row in read(path):
        configs.add((row.get('godebug'), row.get('simd_bytes')))
        key = int(row['block']), row['engine']
        if not seen or seen[-1] != key:
            seen.append(key)
        require(row['case'] in cases, row)
        samples = values[row['case'], row['engine']]
        require(len(samples)+1 == key[0], 'duplicate or missing text sample')
        samples.append(checked_sample(row))
    modes = [e for e in ('go', 'simd', 'php') if published or any(e == v for _, v in seen)]
    require('go' in modes, 'missing default Go build')
    require(len(configs) == 1, 'inconsistent CPU configuration in text samples')
    debug, width = configs.pop()
    if no_avx2 is not None or published:
        require((debug is not None) == bool(no_avx2), 'unexpected CPU configuration')
    if debug is not None or width is not None:
        require(debug == 'cpu.avx2=off' and width in ('16', '32', '64'), 'invalid vector metadata')
        print('GODEBUG', debug, 'SIMD bytes', width)
        go_only = True
    if go_only:
        require(modes == ['go', 'simd'], 'expected default and SIMD runs')
    orders = list(itertools.permutations(modes))
    require(seen == [(i+1, e) for i in range(6) for e in orders[i % len(orders)]], 'unexpected text run order')
    title = 'Single CPU preview samples' if path.name == 'preview-single.csv' else 'Text samples'
    print(title, len(cases)*len(modes)*6)
    print('case', *(f'{m}_ns' for m in modes), *(f'paired_go_over_{m}' for m in modes[1:]))
    for name in sorted(cases):
        series = [[r[0] for r in values[name, m]] for m in modes]
        require(all(len(seq) == 6 for seq in series), 'incomplete text samples')
        ratios = [median(a/b for a, b in zip(series[0], seq)) for seq in series[1:]]
        print(name, *(median(seq) for seq in series), *(f'{r:.4f}' for r in ratios))


def soak(folder):
    seen, latest = [], {}
    for row in read(folder / 'soak.csv'):
        key = row['build'], row['workload']
        calls = int(row['completed'])
        failures = calls // 10000 * 4 if key[1] == 'json' else 0
        seen.append((*key, calls))
        gc = int(row['gc_cycles'])
        require(0 < int(row['heap_objects']) <= int(row['heap_bytes']) and
                int(row['expected_failures']) == int(row['rebuilt']) == failures and
                (key not in latest or gc > latest[key][-1]), row)
        latest[key] = (calls, int(row['heap_bytes']), int(row['heap_objects']), gc)
    plans = [('json', 10000, range(1, 11)), ('web', 1000000, range(1, 11)), ('rules', 129600, range(9))]
    require(seen == [(mode, name, i * count) for mode in ('go', 'simd')
                     for name, count, indices in plans for i in indices], 'wrong collection samples')
    print('build workload completed heap_bytes heap_objects gc_cycles')
    for key, row in latest.items():
        print(*key, *row)


def retention(folder):
    groups = defaultdict(list)
    for r in read(folder / 'retention.csv'):
        key = r['build'], r['client_mode']
        series = groups[key]
        i = len(series) + 1
        require(int(r['completed']) == i * 10000 and
                int(r['expected_failures']) == int(r['rebuilt']) == i * 4, r)
        heap, allocated = int(r['heap_bytes']), int(r['total_alloc'])
        gc, live = int(r['gc_cycles']), int(r['live_markers'])
        require(0 < int(r['heap_objects']) <= heap <= allocated and int(r['goroutines']) > 0, r)
        require(0 <= live <= 12 and gc >= 2 * i, r)
        if series:
            require(allocated > series[-1][1] and gc >= series[-1][2] + 2, r)
        series.append((heap, allocated, gc, live))
    require(set(groups) == set(itertools.product(('go', 'simd'), ('persistent', 'fresh'))),
            'missing retention group')
    print('build client_mode first16_bytes middle16_bytes last16_bytes live_markers')
    for key, series in groups.items():
        require(len(series) == 128, 'incomplete retention samples')
        heap = [x[0] for x in series]
        print(*key, median(heap[:16]), median(heap[56:72]), median(heap[-16:]), sum(x[3] for x in series))


def main():
    if len(sys.argv) > 2:
        raise SystemExit('Usage: python3 -I scripts/report.py [RESULT_FOLDER]')
    published = len(sys.argv) == 1
    root = DATA if published else Path(sys.argv[1])
    summarize(root, published)
    if published:
        print('Showcase revision compared with dd294ce')
        summarize(root / 'showcase', False, True)
        current = root / 'optimization'
        for file in ('runtime.csv', 'calls.csv', 'calls-php.csv', 'latency.csv', 'paired.csv', 'repeat.csv'):
            require((current / file).is_file(), f'missing optimization/{file}')
        print('Runtime revision compared with 0039fb0')
        summarize(current, False, optimization=True)
        latest = root / 'embedding'
        for file in ('embedding.csv', 'runtime.csv', 'calls.csv', 'calls-php.csv', 'text.csv', 'soak.csv',
                     'retention.csv', 'preview-single.csv', 'timings.csv', 'php.csv', 'go126/text.csv', 'noavx2/text.csv',
                     'paired.csv', 'repeat.csv',
                     'latency.csv', 'preview.csv', 'runtime-scale.csv'):
            require((latest / file).is_file(), f'missing embedding/{file}')
        print('Embedding revision compared with 83c7515')
        summarize(latest, False, optimization=True, embedded=True)
        print('Go 1.26 text comparison')
        text_functions(latest / 'go126', False, go_only=True, no_avx2=False)
        print('Go 1.27 text comparison with AVX2 disabled')
        text_functions(latest / 'noavx2', False, no_avx2=True)
        print('Builtin and pool comparison, warm functions against v0.1.0')
        builtin_samples(root / 'builtins', True)
        calls(root / 'builtins', True)
    print('PASS')


def summarize(root, published, latest=False, optimization=False, embedded=False):
    if latest:
        for file in ('timings.csv', 'php.csv', 'paired.csv', 'web.csv', 'showcase.csv',
                     'calls.csv', 'calls-php.csv', 'web-loopback.csv', 'repeat.csv', 'latency.csv'):
            require((root / file).is_file(), f'missing {file}')
    if (root / 'pool.csv').exists():
        builtin_samples(root)
        if (root / 'calls.csv').exists():
            calls(root, False)
        return
    # The legacy host suite has its own gc.csv, alongside go.csv.
    if (root / 'gc-long.csv').exists():
        builtin_gc(root)
        builtin_gc(root, long_run=True)
        return
    names = None
    if published or (root / 'timings.csv').exists():
        names, times, engines = timings(root)
        if published or latest or embedded:
            require(len(engines) == 5, 'incomplete published comparison')
        print('Timing samples', len(times) * 15)
        print('workload', *engines)
        for name in names:
            print(name, *(median(times[name, e]) for e in engines))
        print('set engine lower all_blocks_lower_10pct all_blocks_higher_10pct median_ratio')
        for category in ('scenarios', 'tuned', 'all'):
            jobs = [n for n, g in names.items() if category == 'all' or
                    (category == 'scenarios') == (g == 'scenarios')]
            for mode in engines[1:]:
                wins, fast, slow, ratio = compare(jobs, times, mode)
                print(category, mode, f'{wins}/{len(jobs)}', fast, slow, f'{ratio:.3f}')
    elif not any((root / f).exists() for f in ('go.csv', 'paired.csv', 'pgo.csv', 'initial-timings.csv',
                                                               'web.csv', 'web-paired.csv', 'web-loopback.csv', 'web-repeat.csv', 'repeat.csv', 'showcase.csv',
                                                               'calls.csv', 'latency.csv', 'runtime.csv', 'runtime-scale.csv',
                                                               'embedding.csv', 'text.csv', 'soak.csv',
                                                               'retention.csv', 'preview-single.csv', 'preview.csv')):
        raise SystemExit('No supported benchmark CSV file found.')
    if published or (root / 'initial-timings.csv').exists():
        earlier, trials, options = timings(root, initial=True)
        require(len(options) == 5 and (not names or all(names.get(n) == 'scenarios' for n in earlier)),
                'wrong initial workloads')
        print('Initial evaluation', len(trials) * 15, 'samples')
        for n in earlier:
            print(n, *(median(trials[n, e]) for e in options))
    if published or (root / 'paired.csv').exists():
        if optimization:
            names, _, _ = timings(DATA / 'showcase')
        ratios = paired(root, names)
        medians = [median(series) for series in ratios.values()]
        print('faster jobs', sum(r > 1 for r in medians), 'median', round(median(medians), 4))
        print('Paired samples', len(ratios) * 12)
        print('job procs median_before_over_current faster_pairs')
        for (n, p), values in ratios.items():
            print(n, p, f'{median(values):.3f}', sum(x > 1 for x in values))
    if published or (root / 'go.csv').exists():
        check_go(root, published)
    if (root / 'pgo.csv').exists() or published:
        results = pgo(root)
        print('PGO samples', len(results) * 12)
        for job, (base, opt) in results.items():
            print(job, base, opt, f'{base / opt:.3f}')
    if published or (root / 'web.csv').exists():
        web(root)
    if published or (root / 'web-loopback.csv').exists():
        loopback(root)
    if published or (root / 'web-paired.csv').exists():
        ratios = paired(root, names, 'web-paired.csv')
        print('Web revision vs 40ca659, paired samples', len(ratios) * 12)
        print('job procs median_before_over_current faster_pairs')
        for (n, p), values in ratios.items():
            print(n, p, f'{median(values):.3f}', sum(x > 1 for x in values))
        medians = [median(v) for v in ratios.values()]
        print('faster jobs', sum(r > 1 for r in medians), 'median', round(median(medians), 4))
    if published or (root / 'web-repeat.csv').exists():
        checks = paired(root, filename='web-repeat.csv')
        print('Follow-up job procs median_before_over_current faster_pairs')
        for (n, p), values in checks.items():
            print(n, p, f'{median(values):.4f}', sum(x > 1 for x in values))
    if (root / 'repeat.csv').exists():
        checks = paired(root, names, 'repeat.csv')
        if optimization:
            slowest = sorted(ratios, key=lambda job: median(ratios[job]))[:3]
            require(list(checks) == slowest, 'expected the three slowest pairs to be retested')
        print('Follow-up job procs median_before_over_current faster_pairs')
        for (n, p), values in checks.items():
            print(n, p, f'{median(values):.4f}', sum(x > 1 for x in values))
    for file in ('runtime.csv', 'runtime-scale.csv'):
        if not (root / file).exists():
            continue
        ratios = paired(root, filename=file)
        data = defaultdict(list)
        deadlines, masks = set(), set()
        for r in read(root / file):
            if file == 'runtime-scale.csv':
                if r['benchmark'].endswith('/fixed'):
                    cpus = r['cpus']
                    require(re.fullmatch(r'[0-9]+(?:,[0-9]+){3}', cpus) and
                            len(set(map(int, cpus.split(',')))) == 4, r)
                    masks.add(cpus)
                else:
                    require(r['cpus'] == '', r)
            deadlines.add(r['deadline_factor'] if embedded or file == 'runtime-scale.csv'
                          else r.get('deadline_factor', '1'))
            data[r['benchmark'], int(r['procs']), r['version']].append(
                (float(r['ns_op']), int(r['bytes_op']), int(r['allocs_op'])))
        require(deadlines in ({'1'}, {'10'}), 'mismatched example deadlines')
        if file == 'runtime-scale.csv':
            require(len(masks) == 1, 'expected one CPU set')
            print('Four-worker affinity comparison, fixed CPUs', masks.pop())
        print('Runtime samples', 2*sum(map(len, ratios.values())), 'example deadline factor', deadlines.pop())
        print('job procs old_ns old_B old_allocs new_ns new_B new_allocs median_ratio faster_pairs')
        for (job, p), values in ratios.items():
            metrics = [round(median(col), 4) for v in ('before', 'current') for col in zip(*data[job, p, v])]
            print(job, p, *metrics, f'{median(values):.4f}', sum(x > 1 for x in values))
    if (root / 'retention.csv').exists():
        retention(root)
    if (root / 'preview-single.csv').exists():
        cases = {'Preview/' + name for name in ('short', 'mixed', 'escaped')}
        text_samples(root / 'preview-single.csv', cases, True)
    if (root / 'soak.csv').exists():
        soak(root)
    if (root / 'embedding.csv').exists():
        embedding(root)
    if (root / 'text.csv').exists():
        text_functions(root, embedded)
    if (root / 'preview.csv').exists():
        preview(root)
    if (root / 'latency.csv').exists():
        latency(root)
    if (root / 'calls.csv').exists():
        calls(root, latest or optimization)
    if (root / 'showcase.csv').exists():
        showcase(root, latest)
    if published:
        capacity(root)


if __name__ == '__main__':
    main()
