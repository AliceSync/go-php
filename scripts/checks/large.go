//go:build ignore

// Memory-intensive optional check for local, isolated benchmarking.
// No files, network access, external inputs or installed PHP required.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	php "github.com/AliceSync/go-php"
)

var aad = []byte("size-check/release/3")

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func assert(ok bool) {
	if !ok {
		panic("size check failed")
	}
}

func moduleName(i int) string { return fmt.Sprintf("pack/module-%03d.php", i) }
func content(i, size int) string {
	return fmt.Sprintf("%06d", i) + strings.Repeat(string(rune('a'+i%26)), size-6)
}

func compile(count, size int) *php.Modules {
	files := make(map[string]string, count)
	for i := 0; i < count; i++ {
		files[moduleName(i)] = "return '" + content(i, size) + "';"
	}
	m, err := php.CompileModules(files)
	must(err)
	return m
}
func current() runtime.MemStats {
	var s runtime.MemStats
	runtime.ReadMemStats(&s)
	return s
}
func afterGC() uint64 { runtime.GC(); return current().HeapAlloc }

// Reopen the same authenticated package repeatedly. Compare bytes returned by
// every individual module, including after clearing the ciphertext buffer.
// The input package stays live until after the post-release GC measurement.
func measure(count, size int) {
	key, err := php.GenerateKey()
	must(err)
	defer clear(key)
	box, err := compile(count, size).Seal(key, aad)
	must(err)
	defer clear(box)
	assert(len(box) <= php.MaxSealedSize)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m, err := php.OpenModulesContext(ctx, key, box, aad)
	assert(m == nil && errors.Is(err, context.Canceled))
	box[len(box)-1] ^= 1
	m, err = php.OpenModules(key, box, aad)
	assert(m == nil && errors.Is(err, php.ErrAuthentication))
	box[len(box)-1] ^= 1
	base := afterGC()
	for j := 1; j <= 5; j++ {
		start := current()
		begin := time.Now()
		opened, err := php.OpenModulesContext(context.Background(), key, box, aad)
		took := time.Since(begin)
		finish := current()
		must(err)
		live := afterGC()
		if j == 5 {
			clear(box)
			clear(key)
		}
		check(opened, count, size)
		released := afterGC()
		fmt.Printf("%d,%d,%d,%d,%d,%d,%d,%d,%d\n", count, size, len(box), j, took.Nanoseconds(),
			finish.TotalAlloc-start.TotalAlloc, finish.Mallocs-start.Mallocs,
			int64(live)-int64(base), int64(released)-int64(base))
		runtime.KeepAlive(box)
		runtime.KeepAlive(key)
	}
}
func check(m *php.Modules, count, size int) {
	vm := php.New(php.WithModules(m), php.WithTimeout(time.Second))
	for i := 0; i < count; i++ {
		result, err := vm.RunFile(context.Background(), moduleName(i))
		must(err)
		assert(result.Kind() == php.KindString && result.String() == content(i, size))
	}
}

// Payload alone fills the 32 MiB image limit. Additional metadata and
// the header must cause both packagers to fail, without a partial result.
func oversized() {
	key, err := php.GenerateKey()
	must(err)
	defer clear(key)
	m := compile(128, 256<<10)
	raw, err := m.MarshalBinary()
	assert(raw == nil && errors.Is(err, php.ErrOpcode))
	box, err := m.Seal(key, aad)
	assert(box == nil && errors.Is(err, php.ErrOpcode))
	p, err := php.LoadModules(make([]byte, php.MaxOpcodeSize+1))
	assert(p == nil && errors.Is(err, php.ErrOpcode))
	p, err = php.OpenModules(key, make([]byte, php.MaxSealedSize+1), aad)
	assert(p == nil && errors.Is(err, php.ErrAuthentication))
	src := strings.Repeat("a", 1<<20)
	sealed, err := php.SealSource(key, src, aad)
	must(err)
	got, err := php.OpenSource(key, sealed, aad)
	must(err)
	assert(got == src)
	clear(sealed)
	sealed, err = php.SealSource(key, src+"x", aad)
	assert(sealed == nil && errors.Is(err, php.ErrLimit))
}

func main() {
	large := flag.Bool("large", false, "also test 8/31 MiB and size rejections (allow at least 1 GiB of available memory)")
	flag.Parse()
	fmt.Println("modules,literal_bytes_each,box_bytes,iteration,open_ns,alloc_bytes,alloc_count,opened_heap_delta,released_heap_delta")
	measure(1, 1024)
	measure(64, 16<<10)
	if *large {
		measure(64, 128<<10)
		measure(124, 256<<10)
		oversized()
		fmt.Fprintln(os.Stderr, "1 MiB source boundary, oversized plain and sealed modules PASS")
	}
	fmt.Fprintln(os.Stderr, "All module bytes, early cancellation, changed tag and cleared input checks PASS")
}
