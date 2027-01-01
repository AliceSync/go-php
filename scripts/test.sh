#!/usr/bin/env bash
# All checks are offline except the two explicit download modes.
set -euo pipefail
umask 077
unset CDPATH
export LC_ALL=C
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
export GOTOOLCHAIN=local GOPROXY=off GOWORK=off GOENV=off CGO_ENABLED=0
export GOFLAGS="-mod=readonly -buildvcs=false"

die() { printf '%s\n' "$*" >&2; exit 1; }
usage() { die 'Usage: bash scripts/test.sh [check|race|upstream|fetch|offline|reference]'; }
(( $# <= 1 )) || usage
mode=${1-check}
tags=transfer,prepared,embedbench

case "$mode" in
    -h|--help)
        printf '%s\n' \
            'Usage: bash scripts/test.sh [check|race|upstream|fetch|offline|reference]' \
            'check (default), race and offline never fetch data.' \
            'fetch downloads missing pinned PHPT files. upstream also runs them in Go.' \
            'offline requires a complete cache. reference needs a local, trusted PHP_CLI.'
        exit 0 ;;
    check)
        go vet -tags "$tags,phpt,fetchtest,phpref,loopback,soak,textbench,perfcheck" ./...
        go test -count=1 -shuffle=on -tags "$tags,fetchtest,perfcheck" ./...
        exec go run scripts/checks/inputs.go ;;
    race)
        export CGO_ENABLED=1
        exec go test -race -count=1 -tags "$tags" ./... ;;
    reference)
        [[ ${PHP_CLI:-} == /* && -f $PHP_CLI && -x $PHP_CLI ]] ||
            die 'Set PHP_CLI to an absolute path to a reviewed local PHP 8.5 CLI.'
        args=(--php "$PHP_CLI")
        if [[ -n ${PHP_LIBRARY_DIR:-} ]]; then args+=(--library-dir "$PHP_LIBRARY_DIR"); fi
        python3 -I scripts/checks/replay.py "${args[@]}"
        go test -count=1 -tags phpref -run '^TestNativeBuiltin' -v . ./examples/builtins
        exec go test -count=1 -tags phpref -run '^TestNative(Sort|Pricing|Showcase|Integers|LinearSums|EnumStream|Autoload|Imports|Types|Strings|MBString|JSON|JSONBoundaries|JSONVectors|JSONDepth|JSONNumbers|JSONObjects|JSONMutation|JSONScope|JSONOptions|JSONEscapes|JSONPreview|Unpack|Runtime)$' -v ./scripts ./examples/json ./examples/web ./examples/showcase/rules ;;
    upstream|fetch|offline) ;;
    *) usage ;;
esac

# Only fixed paths and reviewed content hashes from the project's lock file.
cache=.phpt-cache
lock=scripts/php-src.lock
# Validate the entire manifest before allowing the first network request.
[[ -f $lock && ! -L $lock && $(wc -c < "$lock") -le 65536 ]] || die 'Invalid lock file'
mapfile -t lines < "$lock"
header='^([0-9a-f]{40}) ([1-9][0-9]{0,2})$'
entry='^([0-9a-f]{64})  (([A-Za-z0-9_-]+/)+[A-Za-z0-9_-]+[.]phpt)$'
[[ ${lines[0]-} =~ $header ]] || die 'Invalid php-src header'
rev=${BASH_REMATCH[1]}
total=${BASH_REMATCH[2]}
(( ${#lines[@]} == total + 1 )) && [[ $(wc -l < "$lock") -eq ${#lines[@]} ]] ||
    die 'Truncated php-src lock file'
# Bash strings cannot represent NUL bytes. Check the byte count too,
# so a truncated line never becomes an accepted URL.
bytes=$(( ${#lines[0]} + 1 ))
declare -A seen=() hashes=()
for line in "${lines[@]:1}"; do
    [[ $line =~ $entry ]] || die 'Invalid php-src lock entry'
    digest=${BASH_REMATCH[1]}
    path=${BASH_REMATCH[2]}
    [[ ! ${seen[$path]+yes} && ! ${hashes[$digest]+yes} ]] || die 'Duplicate php-src path or digest'
    seen[$path]=1
    hashes[$digest]=1
    (( bytes += ${#line} + 1 ))
done
(( bytes == $(wc -c < "$lock") )) || die 'Invalid bytes in php-src lock'

[[ ! -L $cache ]] || die "Refusing symlink: $cache"
if [[ $mode != offline ]]; then mkdir -p "$cache"; fi
[[ -d $cache && ! -L $cache && -O $cache ]] || die 'Missing or unowned cache. Run bash scripts/test.sh fetch first.'
tmp=
cleanup() { if [[ -n $tmp ]]; then rm -f -- "$tmp"; fi; }
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

verify() {
    [[ -f $1 && ! -L $1 ]] || die "Expected regular file: $1"
    [[ $(wc -c < "$1") -le 16384 ]] || die "File too large: $1"
    local actual
    actual=$(sha256sum < "$1")
    [[ ${actual%% *} == "$2" ]] || die "SHA-256 mismatch: $1"
}

downloads=0
for line in "${lines[@]:1}"; do
    digest=${line:0:64}
    path=${line:66}
    file=$cache/$digest.phpt
    if [[ ! -e $file && ! -L $file ]]; then
        [[ $mode != offline ]] || die "Missing checked file: $path"
        tmp=$(mktemp "$cache/.partial.XXXXXXXX")
        status=$(ulimit -f 16; curl -q --proto '=https' --silent --show-error --fail \
            --connect-timeout 8 --max-time 30 --retry 2 --max-filesize 16384 \
            -o "$tmp" --write-out '%{http_code}' \
            "https://raw.githubusercontent.com/php/php-src/$rev/$path") || die "Download failed: $path"
        [[ $status == 200 ]] || die "Unexpected HTTP $status: $path"
        verify "$tmp" "$digest"
        # A racing fetch may already have published this digest.
        ln -T "$tmp" "$file" 2>/dev/null || [[ -f $file ]] || die "Cache write failed: $path"
        cleanup
        tmp=
        ((downloads+=1))
    fi
    verify "$file" "$digest"
done
printf 'php-src %s: %d verified, %d downloaded\n' "$rev" "$total" "$downloads"
if [[ $mode != fetch ]]; then
    exec go test -tags phpt -count=1 -v ./scripts
fi
