#!/usr/bin/env bash
# Linux, Bash and local Go only. An optional second path builds the same
# benchmark suites in a separately reviewed local checkout.
set -euo pipefail
umask 077
unset CDPATH
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
export LC_ALL=C GOGC=100 GOTOOLCHAIN=local GOPROXY=off GOENV=off GOWORK=off CGO_ENABLED=0
export GOFLAGS="-mod=readonly -buildvcs=false"
smoke=0
if [[ ${1:-} == --smoke ]]; then smoke=1; shift; fi
core=${1:-0}
before=${2:-}
[[ $core =~ ^[0-9]+$ && $# -le 2 && ! -L .bench ]] ||
    { echo 'Usage: bash scripts/bench-go.sh [--smoke] CORE [ABSOLUTE_BASELINE]' >&2; exit 1; }
if [[ -n $before ]]; then
    [[ $before == /* ]] && cmp -s go.mod "$before/go.mod" ||
        { echo 'Expected a trusted local checkout with matching go.mod' >&2; exit 1; }
fi
mkdir -p .bench
out=$(mktemp -d "$PWD/.bench/go.XXXXXXXX")
echo "$out"
build_benchmarks() (
    cd -- "$2"
    go test -c -o "$out/$1.test" .
    go test -c -tags transfer,prepared -o "$out/$1-transfer.test" ./benchmarks/transfer
    go test -c -tags embedbench -o "$out/$1-service.test" ./benchmarks/service
)
build_benchmarks current "$PWD"
if [[ -n $before ]]; then build_benchmarks before "$before"; fi
go build -o "$out/vmprobe" ./cmd/vmprobe
echo 'round,version,benchmark,procs,sample,n,ns_op,bytes_op,allocs_op,bytes_file,ns_value' > "$out/go.csv"

measure() {
    local label=$1 suite=$2 filter=$3 cpus=$4 count=$5 duration=$6
    local log="$out/$round-$label-$suite.txt"
    local pin=()
    if [[ $cpus == 1 ]]; then pin=(taskset -c "$core"); fi
    if (( smoke )); then duration=1x; count=1; fi
    echo "$round $label $suite"
    "${pin[@]}" "$out/$label.test" -test.run='^$' -test.benchmem -test.bench="$filter" \
        -test.cpu="$cpus" -test.count="$count" -test.benchtime="$duration" > "$log"
    awk -v round="$round" -v version="$version" '
        BEGIN {OFS=","}
        /^Benchmark/ {
            name=$1; p=1
            if(match(name,/-[0-9]+$/)) {p=substr(name,RSTART+1);name=substr(name,1,RSTART-1)}
            sub(/^Benchmark/,"",name)
            v["bytes/file"]="";v["ns/value"]=""
            for(i=3;i<NF;i+=2)v[$(i+1)]=$i
            print round,version,name,p,++seen[name,p],$2,v["ns/op"],v["B/op"],v["allocs/op"],v["bytes/file"],v["ns/value"]
            rows++
        }
        END {if(!rows || $0!="PASS")exit 1}
    ' "$log" >> "$out/go.csv"
}

round=0
for version in current before before current; do
    if [[ $version == before && -z $before ]]; then continue; fi
    ((round+=1))
    measure "$version" embedding '^BenchmarkEmbedding$' 1 3 230ms
    measure "$version-transfer" prepared '^BenchmarkPrepared$' 1 3 230ms
    measure "$version-service" request '^BenchmarkRequest$' 1,4 3 230ms
    measure "$version" scale '^BenchmarkScale$' 1,2,4,8,14 3 230ms
done
version=current
round=1
measure current single '^Benchmark(Compile|Run|Call|Package|Batch)$' 1 5 240ms
measure current switches '^BenchmarkSpecialization$' 1 3 180ms

probe() {
    local procs=$1 work=$2 gc=$3 rounds=$4 n=100000
    local log="$out/$work-$procs-$gc.csv"
    if (( smoke )); then rounds=1; n=100; fi
    GOMAXPROCS="$procs" GOGC="$gc" "$out/vmprobe" -workload "$work" -n "$n" -rounds "$rounds" > "$log"
    if [[ ! -e $out/gc.csv ]]; then head -n 1 "$log" > "$out/gc.csv"; fi
    tail -n +2 "$log" >> "$out/gc.csv"
}
for procs in 4 14; do
    for work in rules bound fresh; do probe "$procs" "$work" 100 5; done
done
probe 4 cycles 100 10
for gc in 50 200; do probe 4 rules "$gc" 5; done
echo "PASS $out"
