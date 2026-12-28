//go:build phpref

// Package phpref runs reviewed fixtures on an explicitly selected PHP CLI.
// It is available only for the optional local reference tests.
package phpref

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run accepts a fixed test harness and an optional reviewed PHP file.
// Supply test data as JSON on stdin, never in harness or file.
func Run(t *testing.T, harness string, file, data []byte) *json.Decoder {
	t.Helper()
	exe := os.Getenv("PHP_CLI")
	info, err := os.Stat(exe)
	if err != nil || !filepath.IsAbs(exe) || !info.Mode().IsRegular() {
		t.Fatal("set PHP_CLI to a reviewed PHP 8.5 CLI using an absolute path")
	}
	env := []string{"LC_ALL=C"}
	if lib := os.Getenv("PHP_LIBRARY_DIR"); lib != "" {
		fi, e := os.Stat(lib)
		if !filepath.IsAbs(lib) || strings.Contains(lib, ":") || e != nil || !fi.IsDir() {
			t.Fatal("expected one absolute library directory")
		}
		env = append(env, "LD_LIBRARY_PATH="+lib)
	}
	dir := t.TempDir()
	if !filepath.IsAbs(dir) || strings.Contains(dir, ":") {
		t.Fatal("expected one absolute temporary directory")
	}
	code := `
if (PHP_VERSION_ID < 80500 || PHP_VERSION_ID >= 80600 || PHP_INT_SIZE !== 8 || PHP_SAPI !== 'cli') exit(1);
` + harness
	if file != nil {
		if err := os.WriteFile(filepath.Join(dir, "program.php"), file, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-n", "-d", "allow_url_fopen=0", "-d", "allow_url_include=0",
		"-d", "memory_limit=128M", "-d", "max_execution_time=10", "-d", "open_basedir="+dir, "-r", code)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, env, bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	result, err := cmd.Output()
	if err != nil || stderr.Len() != 0 {
		t.Fatalf("PHP 8.5 CLI: %v %s", err, stderr.String())
	}
	return json.NewDecoder(bytes.NewReader(result))
}
