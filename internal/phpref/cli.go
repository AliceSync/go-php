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
	return RunFiles(t, harness, programFile(file), data)
}

func programFile(file []byte) map[string][]byte {
	if file == nil {
		return nil
	}
	return map[string][]byte{"program.php": file}
}

// RunFiles loads a closed set of reviewed files into a fresh directory.
// Both their names and contents must be fixed by the caller, never input.
func RunFiles(t *testing.T, harness string, sources map[string][]byte, data []byte) *json.Decoder {
	t.Helper()
	return runCLI(t, harness, sources, data, "")
}

// RunMB is Run with an explicitly reviewed, local mbstring extension.
// It is never searched for automatically.
func RunMB(t *testing.T, harness string, file, data []byte) *json.Decoder {
	t.Helper()
	return RunFilesMB(t, harness, programFile(file), data)
}

// RunFilesMB is RunFiles with the same explicit mbstring opt-in as RunMB.
func RunFilesMB(t *testing.T, harness string, sources map[string][]byte, data []byte) *json.Decoder {
	t.Helper()
	path := os.Getenv("PHP_MBSTRING")
	if path == "" {
		t.Skip("set PHP_MBSTRING to a reviewed local mbstring extension for this optional test")
	}
	info, err := os.Stat(path)
	if err != nil || !filepath.IsAbs(path) || !info.Mode().IsRegular() || strings.ContainsAny(path, "\r\n") {
		t.Fatal("expected an absolute path to a reviewed mbstring extension")
	}
	return runCLI(t, harness, sources, data, path)
}

func runCLI(t *testing.T, harness string, sources map[string][]byte, data []byte, extension string) *json.Decoder {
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
	for name, file := range sources {
		base, ok := strings.CutSuffix(name, ".php")
		if !ok || len(base) == 0 || len(base) > 48 || strings.Trim(base, "abcdefghijklmnopqrstuvwxyz") != "" {
			t.Fatal("expected a simple PHP filename")
		}
		if err := os.WriteFile(filepath.Join(dir, name), file, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args := []string{"-n"}
	if extension != "" {
		args = append(args, "-d", "extension="+extension)
	}
	args = append(args, "-d", "allow_url_fopen=0", "-d", "allow_url_include=0",
		"-d", "memory_limit=128M", "-d", "max_execution_time=10", "-d", "open_basedir="+dir, "-r", code)
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, env, bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	result, err := cmd.Output()
	if err != nil || stderr.Len() != 0 {
		t.Fatalf("PHP 8.5 CLI: %v %s", err, stderr.String())
	}
	return json.NewDecoder(bytes.NewReader(result))
}
