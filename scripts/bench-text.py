"""Time text functions in a Go VM, with optional SIMD and trusted PHP 8.5.

Linux only. No downloads. Pass absolute paths to reviewed local binaries.
"""
import argparse
import csv
import hashlib
import itertools
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
GO = dict(GOENV='off', GOWORK='off', GOPROXY='off', GOTOOLCHAIN='local',
          CGO_ENABLED='0', GOFLAGS='-mod=readonly -buildvcs=false')
PATTERN = r'^Benchmark(JSON|MBLength|MBSubstring|StringCase)$'
PHP_SETUP = r'''
if (PHP_VERSION_ID < 80500 || PHP_VERSION_ID >= 80600 || PHP_INT_SIZE !== 8 ||
    PHP_SAPI !== 'cli' || !extension_loaded('mbstring') ||
    !mb_internal_encoding('UTF-8') || ini_get('opcache.enable_cli')) exit(1);
echo PHP_VERSION,"\n";
$target=(int)$argv[1];'''
PHP = PHP_SETUP + r'''
while (($line=fgets(STDIN))!==false) {
    [$name,$fn,$encoded,$expected,$a,$b]=json_decode($line,true,8,JSON_THROW_ON_ERROR);
    $s=base64_decode($encoded,true);
    $flags=$a;
    $v=($fn==='encode')?json_decode($s,true,512,JSON_THROW_ON_ERROR):null;
    for ($n=1; ; $n*=2) {
        $t=hrtime(true);
        switch ($fn) {
            case 'mb_strlen': for ($i=0;$i<$n;$i++) $x=mb_strlen($s); break;
            case 'mb_strlen/UTF-16BE': for ($i=0;$i<$n;$i++) $x=mb_strlen($s,'UTF-16BE'); break;
            case 'mb_strlen/UTF-16LE': for ($i=0;$i<$n;$i++) $x=mb_strlen($s,'UTF-16LE'); break;
            case 'mb_substr': for ($i=0;$i<$n;$i++) $x=mb_substr($s,$a,$b); break;
            case 'strtolower': for ($i=0;$i<$n;$i++) $x=strtolower($s); break;
            case 'encode': for ($i=0;$i<$n;$i++) $x=json_encode($v,$flags); break;
            case 'decode': for ($i=0;$i<$n;$i++) $x=json_decode($s,true); break;
            case 'object': for ($i=0;$i<$n;$i++) $x=json_decode($s,false); break;
            case 'validate': for ($i=0;$i<$n;$i++) $x=json_validate($s); break;
            default: exit(2);
        }
        $elapsed=hrtime(true)-$t;
        $result=($fn==='decode'||$fn==='object')?json_encode($x,$flags):(string)$x;
        if ($x===false || $x===null || base64_encode($result)!==$expected) {
            fwrite(STDERR,"Unexpected output from ".$name."\n");exit(3);
        }
        if ($elapsed>=$target) break;
        if ($n>=268435456) exit(4);
    }
    echo json_encode([$name,$n,$elapsed/$n],JSON_THROW_ON_ERROR),"\n";
}
'''


PREVIEW = r'''
while (($line=fgets(STDIN))!==false) {
    [$name,$in,$out]=json_decode($line,true,8,JSON_THROW_ON_ERROR);
    if (count($in)!==4 || count($out)!==4) exit(2);
    for ($n=4; ; $n*=2) {
        $t=hrtime(true);
        for ($i=0;$i<$n;$i++) {
            $j=$i&3;
            if (preview($in[$j])!==$out[$j]) exit(3);
        }
        $elapsed=hrtime(true)-$t;
        if ($elapsed>=$target) break;
        if ($n>=268435456) exit(4);
    }
    echo json_encode([$name,$n,$elapsed/$n],JSON_THROW_ON_ERROR),"\n";
}
'''


def preview_program():
    # Use the same reviewed bytes as TestNativeJSONPreview. Keep class
    # declarations outside the timed function. Inputs never become code.
    src = (ROOT / 'examples/json/preview.php').read_bytes()
    if hashlib.sha256(src).hexdigest() != 'a9f5b8d5753025c538a4afc3838cd97c0c78d955646731ded8bde2dcca1b9500':
        raise ValueError('review preview.php and its digest before running PHP')
    code = src.decode('utf-8').removeprefix('<?php')
    pos = code.index('$message = json_decode(')
    return code[:pos] + 'function preview(string $input) {\n' + code[pos:] + '\n}\n' + PHP_SETUP + PREVIEW


def execute(cmd, env, data=None, cwd=ROOT):
    result = subprocess.run(cmd, input=data, cwd=cwd, env=env, stdout=subprocess.PIPE,
                            text=True, check=True, timeout=300)
    return result.stdout


def build(folder, label, runtime_env, preview):
    path = folder / f'{label}.test'
    env = {**os.environ, **GO, 'GOEXPERIMENT': '' if label == 'go' else 'simd'}
    package = './examples/json' if preview else '.'
    execute(['go', 'test', '-c', '-tags', 'textbench', '-o', path, package], env)
    build_info = execute(['go', 'version', '-m', path], env)
    if ('GOEXPERIMENT=simd' in build_info) != (label == 'simd'):
        raise ValueError('unexpected experimental features in benchmark binary')
    out = execute([path, '-test.run=^TestTextBenchmarkCases$'], runtime_env)
    if not out.endswith('\nPASS\n'):
        raise ValueError('expected a complete fixture list')
    return out[:-5], build_info.splitlines()[0].rsplit(': ', 1)[-1]


def portable_width(folder, runtime_env):
    result = execute([folder / 'simd.test', '-test.run=^Test(AVX2|VectorCase|VectorUTF16|VectorMB|VectorPrefix|VectorUTF8)Dispatch$',
                      '-test.v'], runtime_env)
    width = re.search(r'emulated=false width=(\d+)', result)
    checks = ('Case', 'UTF16', 'UTF8', 'MB', 'Prefix')
    if (not width or 'AVX2=false' not in result or
            any(f'PASS: TestVector{name}Dispatch' not in result for name in checks)):
        raise ValueError('expected Go 1.27+ on amd64 with AVX2 off and hardware vector support')
    return int(width[1])


def go_rows(path, smoke, runtime_env, preview):
    pattern = '^BenchmarkPreview$' if preview else PATTERN
    cmd = [path, '-test.run=^$', '-test.cpu=1', '-test.bench=' + pattern,
           '-test.benchmem', '-test.benchtime=' + ('1x' if smoke else '160ms')]
    text = execute(cmd, {**runtime_env, 'GOGC': '100', 'GOMAXPROCS': '1'})
    if not text.endswith('PASS\n'):
        raise ValueError('Go benchmark failed')
    return re.findall(r'^Benchmark(\S+)\s+(\d+)\s+([\d.]+) ns/op(?:\s+[\d.]+ MB/s)?'
                      r'\s+(\d+) B/op\s+(\d+) allocs/op$', text, re.MULTILINE)


def php_rows(a, folder, data, program):
    target = '160000000' if a.preview_php else '70000000'
    env = {'LC_ALL': 'C'}
    if a.library_dir:
        env['LD_LIBRARY_PATH'] = str(a.library_dir)
    cmd = [a.php, '-n', '-d', 'extension=' + str(a.mbstring), '-d', 'allow_url_fopen=0',
           '-d', 'allow_url_include=0', '-d', 'opcache.enable_cli=0', '-d', 'memory_limit=128M',
           '-d', 'max_execution_time=120', '-d', 'open_basedir=' + str(folder),
           '-r', program, '--', '0' if a.smoke else target]
    lines = execute(cmd, env, data, folder).splitlines()
    if not re.fullmatch(r'8\.5\.[0-9]+(?:[-+~].*)?', lines[0]):
        raise ValueError('unexpected PHP version or extra output')
    return [(*json.loads(row), '', '') for row in lines[1:]], lines[0]


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument('--core', type=int, default=min(os.sched_getaffinity(0)))
    ap.add_argument('--simd', action='store_true', help='also compile with GOEXPERIMENT=simd')
    ap.add_argument('--preview-php', action='store_true',
                    help='compare both Go builds of the preview pool with a warm PHP function on one CPU')
    ap.add_argument('--no-avx2', action='store_true',
                    help='compare Go builds with GODEBUG=cpu.avx2=off (Go 1.27+ amd64, --simd)')
    ap.add_argument('--php', type=Path)
    ap.add_argument('--mbstring', type=Path, help='trusted mbstring extension matching --php')
    ap.add_argument('--library-dir', type=Path)
    ap.add_argument('--smoke', action='store_true', help='check every result without collecting timings')
    a = ap.parse_args()
    if a.core not in os.sched_getaffinity(0):
        ap.error('choose a permitted CPU')
    if bool(a.php) != bool(a.mbstring) or (a.library_dir and not a.php):
        ap.error('specify both --php and --mbstring for PHP measurements')
    if a.no_avx2 and (not a.simd or a.php):
        ap.error('--no-avx2 needs --simd and excludes PHP measurements')
    if a.preview_php:
        if not a.php:
            ap.error('--preview-php requires --php and --mbstring')
        a.simd = True
    program = preview_program() if a.preview_php else PHP
    runtime_env = {'LC_ALL': 'C'}
    if a.no_avx2:
        runtime_env['GODEBUG'] = 'cpu.avx2=off'
    for p in (a.php, a.mbstring, a.library_dir):
        if p and (not p.is_absolute() or any(c in str(p) for c in ':\r\n') or
                  not (p.is_dir() if p is a.library_dir else p.is_file())):
            ap.error('use a trusted local file or library directory with an absolute path')
    output = ROOT / '.bench'
    if output.is_symlink() or ':' in str(output):
        ap.error('invalid output directory')
    output.mkdir(mode=0o700, exist_ok=True)
    folder = Path(tempfile.mkdtemp(prefix='text-', dir=output))
    print(folder, flush=True)
    fixtures, go = build(folder, 'go', runtime_env, a.preview_php)
    engines = ['go']
    versions = {'go': go}
    if a.simd:
        other, versions['simd'] = build(folder, 'simd', runtime_env, a.preview_php)
        if fixtures != other:
            raise ValueError('Go builds disagree on reference bytes')
        engines.append('simd')
    metadata = {}
    if a.no_avx2:
        metadata = {'godebug': runtime_env['GODEBUG'], 'simd_bytes': portable_width(folder, runtime_env)}
        print(metadata)
    if a.php:
        engines.append('php')
    names = [json.loads(line)[0] for line in fixtures.splitlines()]
    if not names or len(set(names)) != len(names):
        raise ValueError('empty or duplicate fixture names')
    orders = list(itertools.permutations(engines))
    os.sched_setaffinity(0, {a.core})
    results = []
    for i in range(1 if a.smoke else 6):
        for engine in orders[i % len(orders)]:
            print(i + 1, engine, flush=True)
            if engine == 'php':
                rows, versions['php'] = php_rows(a, folder, fixtures, program)
            else:
                rows = go_rows(folder / f'{engine}.test', a.smoke, runtime_env, a.preview_php)
            if sorted(r[0] for r in rows) != sorted(names):
                raise ValueError(f'{engine} returned an unexpected case list')
            results.extend((i + 1, engine, *row, *metadata.values()) for row in rows)
    print(versions)
    if not a.smoke:
        csv_name = 'preview-single.csv' if a.preview_php else 'text.csv'
        with (folder / csv_name).open('x', encoding='utf-8', newline='') as fd:
            writer = csv.writer(fd, lineterminator='\n')
            writer.writerow(['block', 'engine', 'case', 'n', 'ns_op', 'bytes_op', 'allocs_op', *metadata])
            writer.writerows(results)
    print('PASS', len(results), folder)


if __name__ == '__main__':
    main()
