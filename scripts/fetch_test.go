//go:build linux && (fetchtest || phpt)

package scripts_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the real Bash script under an isolated PATH. The only curl is
// a local stub. Neither the network nor a PHP interpreter is accessible to it.
func TestFetchPolicy(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"bash", "dirname", "mkdir", "rm", "wc", "mktemp", "ln", "sha256sum"} {
		bin, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.Symlink(bin, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "scripts"), 0700); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("test.sh")
	if err != nil {
		t.Fatal(err)
	}
	write("scripts/test.sh", string(script))
	write("curl", `#!/bin/bash
set -eu
[[ $1 == -q && $2 == --proto && $3 == '=https' && ${!#} == "https://raw.githubusercontent.com/php/php-src/${REV}/tests/lang/001.phpt" ]]
while [[ $1 != -o ]];do shift;done
printf x >> calls
printf %s "$BODY" > "$2"
printf %s "$STATUS"
`)
	rev := strings.Repeat("a", 40)
	content := "mock input"
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	line := hash + "  tests/lang/001.phpt\n"
	valid := rev + " 1\n" + line
	command := func(mode, body, status string) *exec.Cmd {
		c := exec.Command(filepath.Join(dir, "bash"), "scripts/test.sh", mode)
		c.Dir = dir
		c.Env = []string{"PATH=" + dir, "STATUS=" + status, "BODY=" + body, "REV=" + rev}
		return c
	}
	run := func(mode, body, status string, pass bool, calls int) {
		t.Helper()
		out, err := command(mode, body, status).CombinedOutput()
		if (err == nil) != pass {
			t.Fatalf("mode %s, exit %v, %s", mode, err, out)
		}
		got, _ := os.ReadFile(filepath.Join(dir, "calls"))
		if len(got) != calls {
			t.Fatalf("mode %s: expected %d cumulative calls, got %d", mode, calls, len(got))
		}
		if files, _ := filepath.Glob(filepath.Join(dir, ".phpt-cache/.partial.*")); len(files) != 0 {
			t.Fatalf("partial download leaked: %v", files)
		}
	}
	for _, bad := range []string{
		"", rev + " 0\n", rev + " 2\n" + line, rev + " 2\n" + line + line, valid[:len(valid)-1],
		rev + " 2\n" + line + strings.Replace(line, "001", "002", 1),
		rev + " 2\n" + line + strings.Replace(line, hash, strings.Repeat("b", 64), 1),
		strings.Replace(valid, "tests/", "../", 1), strings.Replace(valid, "tests/", "https://", 1),
		strings.Replace(valid, ".phpt", ".phpt\x00suffix", 1), strings.Replace(valid, ".phpt", ".phpt\r", 1),
		strings.Replace(valid, "001", "001?query", 1), strings.Replace(valid, "001", "001#fragment", 1),
		strings.Replace(valid, "001", "%2e%2e", 1), strings.Repeat("a", 65537),
	} {
		write("scripts/php-src.lock", bad)
		run("fetch", content, "200", false, 0)
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
	}
	unlink := func(path string) {
		t.Helper()
		if err := os.Remove(filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
	}
	write("lock", valid)
	unlink("scripts/php-src.lock")
	link("../lock", "scripts/php-src.lock")
	run("fetch", content, "200", false, 0)
	unlink("scripts/php-src.lock")
	write("scripts/php-src.lock", valid)
	link("scripts", ".phpt-cache")
	run("fetch", content, "200", false, 0)
	unlink(".phpt-cache")
	run("offline", content, "200", false, 0)
	run("fetch", content, "302", false, 1)
	run("fetch", "wrong bytes", "200", false, 2)
	run("fetch", content, "200", true, 3)
	run("fetch", content, "200", true, 3)
	file := filepath.Join(".phpt-cache", hash+".phpt")
	write(file, "changed")
	run("fetch", content, "200", false, 3)
	write(file, strings.Repeat("a", 16385))
	run("fetch", content, "200", false, 3)
	unlink(file)
	write("target", content)
	link("../target", file)
	run("fetch", content, "200", false, 3)

	unlink(file)

	// One valid hit and one missing file, with concurrent fetchers. A
	// request for 002 is an error in the stub. Each complete fetch must
	// leave the same verified bytes, even if it loses the link race.
	second := "already cached"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(second)))
	write("scripts/php-src.lock", rev+" 2\n"+line+digest+"  tests/lang/002.phpt\n")
	write(filepath.Join(".phpt-cache", digest+".phpt"), second)
	t.Run("shared-cache", func(t *testing.T) {
		for i := 0; i < 4; i++ {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				if out, err := command("fetch", content, "200").CombinedOutput(); err != nil || !strings.Contains(string(out), "2 verified") {
					t.Fatalf("concurrent fetch: %v, %s", err, out)
				}
			})
		}
	})
	for path, mode := range map[string]os.FileMode{".phpt-cache": 0700, file: 0600} {
		fi, err := os.Lstat(filepath.Join(dir, path))
		if err != nil || fi.Mode().Perm() != mode {
			t.Fatalf("expected %s mode %o, got %v, %v", path, mode, fi, err)
		}
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil || len(calls) < 4 || len(calls) > 7 {
		t.Fatalf("expected 1–4 additional requests, got %q, %v", calls, err)
	}
	run("fetch", "", "503", true, len(calls))
}
