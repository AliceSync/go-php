package rules

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"strings"
	"testing"
)

//go:embed testdata/native.sha256
var hashes string

//go:embed testdata/timing.php
var timing []byte

// Both native reference tests and optional benchmarks use the same
// reviewed bytes. The native-only timing driver is never a VM module.
func nativeSources(t *testing.T) map[string][]byte {
	t.Helper()
	filesOnDisk, err := files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	src := make(map[string][]byte)
	for _, entry := range filesOnDisk {
		b, e := files.ReadFile(entry.Name())
		if e != nil {
			t.Fatal(e)
		}
		src[entry.Name()] = b
	}
	lines := strings.Split(strings.TrimSuffix(hashes, "\n"), "\n")
	if len(lines) != len(src)+1 {
		t.Fatal("review native PHP source list")
	}
	for i, line := range lines {
		name, body := "testdata/timing.php", timing
		if i < len(filesOnDisk) {
			name = filesOnDisk[i].Name()
			body = src[name]
		}
		if fmt.Sprintf("%x  %s", sha256.Sum256(body), name) != line {
			t.Fatalf("review %s before running PHP CLI", name)
		}
	}
	return src
}

func TestNativeSourcePins(t *testing.T) { nativeSources(t) }
