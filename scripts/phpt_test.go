//go:build phpt

// Optional, reviewed php-src examples. Only the Go VM sees their source.
// There is deliberately no native PHP, shell, network or host binding here.
package scripts_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

func readCase(t *testing.T, digest string) string {
	t.Helper()
	file := filepath.Join("..", ".phpt-cache", digest+".phpt")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 {
		t.Fatal("missing or invalid cache entry", file, err)
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(data) > 16384 || fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		t.Fatal("invalid digest", file, err)
	}
	return string(data)
}

func TestPHPSource(t *testing.T) {
	info, err := os.Lstat(filepath.Join("..", ".phpt-cache"))
	if err != nil || !info.IsDir() {
		t.Fatal("missing or unsafe cache directory", err)
	}
	for _, match := range manifest(t) {
		t.Run(match[2], func(t *testing.T) {
			src, want, ok := splitPHPT(readCase(t, match[1]))
			if !ok {
				t.Fatal("unsupported PHPT sections")
			}
			for _, fast := range []bool{false, true} {
				var out bytes.Buffer
				vm := php.New(php.WithOutput(&out), php.WithOptimizations(fast), php.WithLimits(php.Limits{
					Timeout: time.Second, MaxSteps: 100000, MaxDepth: 32, MaxMemory: 4 << 20, MaxArray: 2048, MaxOutput: 16384,
				}))
				if _, err := vm.Eval(context.Background(), src); err != nil {
					t.Fatalf("optimized=%v: %v", fast, err)
				}
				if got := strings.TrimSuffix(out.String(), "\n"); got != want {
					t.Fatalf("optimized=%v: got %q, want %q", fast, got, want)
				}
			}
		})
	}
}
