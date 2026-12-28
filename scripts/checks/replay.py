"""Optional offline PHP reference check. Use only with a trusted local CLI.

The input hashes pin these two specific files for reproducibility. Review
the script and the archive itself before running it. Nothing is fetched.
"""
import argparse
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile

FILES = Path(__file__).resolve().parent
ORACLE = "f5231aa6b6e321a316e9b59839c4cf6a3dedb7c03c69abb153982d2b8803e0ca"
VECTORS = "943db3edb91e1fcf613b528bd6d0578ec3d4667c757ab86372efec2c0058b28d"
MODULES = {"a.php", "b.php", "lib/a.php", "lib/b.php"}


def checked(path, expected):
    content = path.read_bytes()
    if hashlib.sha256(content).hexdigest() != expected:
        raise SystemExit("Unexpected fixture digest. Refusing to execute.")
    return content


def run():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--php", type=Path, required=True, help="absolute path to a reviewed PHP 8.5 CLI")
    parser.add_argument("--library-dir", type=Path, help="optional trusted Linux library directory")
    args = parser.parse_args()
    if not args.php.is_absolute() or not args.php.is_file():
        parser.error("--php requires an absolute path to a local file")
    env = {"LC_ALL": "C"}
    if args.library_dir:
        lib = args.library_dir
        if not lib.is_absolute() or not lib.is_dir() or ":" in str(lib):
            parser.error("--library-dir requires one absolute path")
        env["LD_LIBRARY_PATH"] = str(lib)
    records = json.loads(checked(FILES.parents[1] / "testdata/php85.json", VECTORS))
    oracle = checked(FILES / "reference.php", ORACLE)
    info = subprocess.run([str(args.php), "-n", "-v"], env=env, stdin=subprocess.DEVNULL,
                          capture_output=True, timeout=5, check=True)
    if not info.stdout.startswith(b"PHP 8.5.") or b"(cli)" not in info.stdout.splitlines()[0]:
        raise SystemExit("Expected PHP 8.5 CLI")
    failures = []
    with tempfile.TemporaryDirectory(prefix="gophp-vectors-") as tmp:
        if ":" in str(Path(tmp).resolve()):
            raise SystemExit("Temporary directory path must not contain colons")
        for i, record in enumerate(records):
            folder = (Path(tmp) / str(i)).resolve()
            folder.mkdir(mode=0o700)
            (folder / "reference.php").write_bytes(oracle)
            (folder / "script.php").write_bytes(("<?php " + record["source"]).encode())
            for name, src in record.get("modules", {}).items():
                if name not in MODULES:
                    raise SystemExit("Unexpected module name")
                (folder / name).parent.mkdir(exist_ok=True)
                (folder / name).write_bytes(("<?php " + src).encode())
            result = subprocess.run(
                [str(args.php), "-n", "-d", "open_basedir=" + str(folder),
                 "-d", "allow_url_fopen=0", "-d", "allow_url_include=0",
                 "-d", "memory_limit=64M", "-d", "max_execution_time=2",
                 "reference.php"],
                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                cwd=folder, env=env, timeout=5, check=True,
            )
            if json.loads(result.stdout) != [record["want"], record["output"]]:
                failures.append(record["name"])
    print(f"{len(records)-len(failures)} / {len(records)} reference results matched.")
    if failures:
        raise SystemExit("Different results for " + ", ".join(failures))


if __name__ == "__main__":
    run()
