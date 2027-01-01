"""Deterministic tests for the paired performance report. No timing or build."""
import csv
import importlib.util
from io import StringIO
import json
import math
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('perf', Path(__file__).with_name('perf.py'))
perf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(perf)


def dataset(pair, cases=('example',), paired=True, threshold=3):
    meta = dict(cases=list(cases), rounds=len(pair), paired=paired, seed=19, threshold_pct=threshold)
    stream = StringIO()
    writer = csv.writer(stream, lineterminator='\n')
    writer.writerow(perf.SAMPLE)
    for row in perf.schedule(cases, len(pair), 19, paired):
        i, name, first, side = row
        ns = pair[i - 1][side == 'after']
        writer.writerow([*row, 10, ns * 10, 128, 1, 90, 4192, 2])
    return stream.getvalue(), meta


def summary(*args, **kwargs):
    return list(csv.DictReader(StringIO(perf.analyze(*dataset(*args, **kwargs)))))


class Statistics(unittest.TestCase):
    def test_sign_interval(self):
        self.assertIsNone(perf.interval_index(5, 1))
        self.assertEqual(perf.interval_index(6, 1), 0)
        self.assertEqual(perf.interval_index(9, 1), 1)
        self.assertIsNone(perf.interval_index(11, 100))
        self.assertEqual(perf.interval_index(12, 100), 0)
        self.assertLess(perf.interval_index(25, 100), perf.interval_index(25, 1))

    def test_interval_coverage(self):
        # Enumerate every fair sign pattern for small samples. The accepted
        # rank must meet the family error budget, and be the tightest such rank.
        for n in range(1, 19):
            outcomes = [0] * (n + 1)
            for pattern in range(1 << n):
                outcomes[bin(pattern).count('1')] += 1
            for count in (1, 2, 7, 10, 25, 100):
                valid = [i for i in range(n // 2)
                         if 20 * count * (sum(outcomes[:i+1]) + sum(outcomes[n-i:])) <= (1 << n)]
                self.assertEqual(perf.interval_index(n, count), max(valid, default=None))

    def test_interval_with_long_series(self):
        for n in (25, 35, 101, 500, 501):
            for count in (1, 100):
                i = perf.interval_index(n, count)
                tail = sum(math.comb(n, j) for j in range(i+1))
                self.assertLessEqual(40 * count * tail, 1 << n)
                self.assertGreater(40 * count * (tail + math.comb(n, i+1)), 1 << n)

    def test_classification(self):
        for after, expected in [(90, 'faster'), (96, 'faster'), (97, 'within'),
                                (100, 'within'), (103, 'within'), (104, 'slower'), (125, 'slower')]:
            with self.subTest(after=after):
                row = summary([(100, after)] * 25)[0]
                self.assertEqual(row['status'], expected)
                for field in ('low_pct', 'high_pct', 'paired_pct'):
                    self.assertEqual(float(row[field]), after-100)
        self.assertEqual(summary([(100, 200)] * 5)[0]['status'], 'insufficient')
        self.assertEqual(summary([(100, 200)] * 5, paired=False)[0]['status'], 'single')
        self.assertEqual(summary([(100, 101), (100, 120)] * 10)[0]['status'], 'uncertain')

    def test_pairing_and_outliers(self):
        # The ratio of the two medians is 1, but every pair changed.
        row = summary([(100, 200), (200, 100), (50, 100)] * 11)[0]
        self.assertEqual(float(row['before_ns']), float(row['after_ns']))
        self.assertEqual(float(row['paired_pct']), 100)
        self.assertEqual(summary([(100, 100)] * 24 + [(100, 9000)])[0]['status'], 'within')
        self.assertEqual(summary([(100, 96)] * 20, threshold=5)[0]['status'], 'within')

    def test_balance_and_replay(self):
        cases = ['aa', 'bb', 'cc']
        for rounds in range(1, 60):
            rows = list(perf.schedule(cases, rounds, 7, True))
            self.assertEqual(rows, list(perf.schedule(cases, rounds, 7, True)))
            self.assertEqual(len(rows), len(cases) * rounds * 2)
            for a, b in zip(rows[::2], rows[1::2]):
                self.assertEqual(a[:3], b[:3])
                self.assertEqual(a[2], a[3])
                self.assertNotEqual(a[3], b[3])
            for case in cases:
                num = sum(r[1] == case and r[3] == 'after' for r in rows[::2])
                self.assertLessEqual(abs(num * 2 - rounds), 1)

    def test_invalid_rows(self):
        text, info = dataset([(100, 100)] * 20)
        lines = text.splitlines(keepends=True)
        for bad in ('', ''.join(lines[:-1]), text+lines[-1], text+text,
                    ''.join([lines[0], *reversed(lines[1:])]),
                    text.replace('example', 'other', 1), text.replace(',90,', ',91,', 1),
                    text.replace(',4192,', ',0,', 1), text.replace(',10,', ',-1,', 1),
                    text.replace(',1000,', ',nan,', 1), text.replace(',1000,', ',0,', 1)):
            with self.assertRaises(ValueError):
                perf.analyze(bad, info)

    def test_metadata_and_precision(self):
        raw, meta = dataset([(1_111_111, 1_000_000)] * 35, cases=('first', 'second'))
        for invalid in (dict(cases=[]), dict(cases=['bad name']), dict(cases=['first', 'first']),
                        dict(paired=1), dict(seed='19'), dict(rounds=0), dict(rounds=501.5),
                        dict(threshold_pct=float('nan')), dict(threshold_pct=100)):
            with self.assertRaises(ValueError):
                perf.analyze(raw, {**meta, **invalid})
        for row in csv.DictReader(StringIO(perf.analyze(raw, meta))):
            self.assertEqual(row['status'], 'faster')
            self.assertAlmostEqual(float(row['paired_pct']), -9.99999, places=5)
        # A noisy integral Go allocation report can vary. An interpreter
        # counter is exact and must reject the same change.
        perf.analyze(raw.replace(',128,', ',144,', 1), meta)
        with self.assertRaises(ValueError):
            perf.analyze(raw.replace(',4192,', ',4193,', 1), meta)

    def test_regression_gates(self):
        self.assertTrue(perf.gate(summary([(100, 110)] * 21), True, []))
        self.assertFalse(perf.gate(summary([(100, 90)] * 21), True, perf.METRICS))
        self.assertFalse(perf.gate(summary([(100, 96), (100, 105)] * 10), True, []))
        with self.assertRaises(ValueError):
            perf.gate(summary([(100, 110)] * 2), True, [])
        with self.assertRaises(ValueError):
            perf.gate(summary([(100, 110)] * 12, paired=False), False, ['steps/op'])
        for key in perf.METRICS:
            rows = summary([(100, 100)] * 3)
            rows[0]['after_' + key] = str(int(rows[0]['after_' + key]) + 1)
            self.assertTrue(perf.gate(rows, False, [key]))
            self.assertFalse(perf.gate(rows, False, [k for k in perf.METRICS if k != key]))

    def test_verify(self):
        raw, meta = dataset([(100, 85)] * 25)
        table = perf.analyze(raw, meta)
        meta.update(format=1, samples_sha256=perf.digest(raw.encode()),
                    summary_sha256=perf.digest(table.encode()))
        with tempfile.TemporaryDirectory() as name:
            folder = Path(name)
            (folder / 'manifest.json').write_text(json.dumps(meta))
            (folder / 'samples.csv').write_text(raw)
            (folder / 'summary.csv').write_text(table)
            self.assertEqual(perf.verify(folder)[0]['status'], 'faster')
            meta.update(source_sha256={'after': perf.identity(perf.sources(perf.ROOT))},
                        driver_sha256=perf.identity(perf.driver_files()),
                        tool_sha256=perf.digest(Path(perf.__file__).read_bytes()))
            (folder / 'manifest.json').write_text(json.dumps(meta))
            self.assertEqual(perf.verify(folder, check_current=True)[0]['status'], 'faster')
            for key in ('source_sha256', 'driver_sha256', 'tool_sha256'):
                stale = {**meta, key: {'after': 'old'} if key == 'source_sha256' else 'old'}
                (folder / 'manifest.json').write_text(json.dumps(stale))
                with self.assertRaises(ValueError):
                    perf.verify(folder, check_current=True)
                perf.verify(folder)
            (folder / 'manifest.json').write_text(json.dumps(meta))
            (folder / 'summary.csv').write_text(table.replace('faster', 'within'))
            with self.assertRaises(ValueError):
                perf.verify(folder)
            (folder / 'samples.csv').write_text(raw[:-1])
            with self.assertRaises(ValueError):
                perf.verify(folder)


class Measurement(unittest.TestCase):
    def test_go_line(self):
        label = 'BenchmarkPerformance/plain'
        line = label+' 246 500.0 ns/op 1.00 depth/op 32 logicalB/op 123000 ns-total 15 steps/op 32 B/op 1 allocs/op\nPASS\n'
        self.assertEqual(perf.parse_go(line, label), [246, 123000, 32, 1, 15, 32, 1])
        for bad in ('', line + line, line.replace('PASS', 'FAIL'), line.replace('plain', 'other'),
                    line.replace('steps/op', 'B/op'), line.replace('246', '0'),
                    line.replace('1.00', 'nan'), line.replace('500.0', '501'),
                    line.replace('123000', '123001.5'), line.replace('1.00', 'inf')):
            with self.assertRaises(ValueError):
                perf.parse_go(bad, label)

    def test_elapsed_total(self):
        # A large but correct integral total must not inherit the rounding
        # of the displayed (four significant digits) per-operation field.
        label = 'BenchmarkPerformance/plain'
        line = (label + ' 500001 201.0 ns/op 1 depth/op 80 logicalB/op 100500222 ns-total'
                        ' 22 steps/op 32 B/op 1 allocs/op\nPASS\n')
        self.assertEqual(perf.parse_go(line, label)[1], 100500222)

    def test_snapshot(self):
        with tempfile.TemporaryDirectory() as name:
            folder = Path(name) / 'local'
            files = perf.sources(perf.ROOT)
            perf.materialize(folder, files)
            checksum = perf.identity(files)
            self.assertEqual(perf.identity(perf.sources(folder)), checksum)
            self.assertNotIn('performance_test.go', files)
            with self.assertRaises(FileExistsError):
                perf.materialize(folder, files)
            (folder/'snapshot.sha256').write_text(checksum)
            extra = folder / 'extra.go'
            extra.symlink_to(folder / 'vm.go')
            with self.assertRaises(ValueError):
                perf.sources(folder)
            extra.unlink()
            (folder/'vm.go').write_text('// modified')
            with self.assertRaises(ValueError):
                perf.sources(folder)


if __name__ == '__main__':
    unittest.main()
