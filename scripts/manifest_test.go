package scripts_test

import (
	_ "embed"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

//go:embed php-src.lock
var lock string

var entry = regexp.MustCompile(`^([0-9a-f]{64})  ((?:[A-Za-z0-9_-]+/)+[A-Za-z0-9_-]+\.phpt)$`)
var section = regexp.MustCompile(`(?m)^--[A-Za-z0-9_]+--`)

// Accept a small, literal PHPT subset. Do not ignore conditional execution,
// configuration, post-test scripts or formatted/regular-expression output.
func splitPHPT(data string) (src, expected string, ok bool) {
	data = strings.ReplaceAll(data, "\r\n", "\n")
	name, rest, test := strings.Cut(data, "\n--FILE--\n")
	src, expected, want := strings.Cut(rest, "\n--EXPECT--\n")
	if !test || !want || !strings.HasPrefix(name, "--TEST--\n") || !strings.HasPrefix(src, "<?php") ||
		strings.ContainsRune(data, 0) || len(section.FindAllStringIndex(data, -1)) != 3 {
		return "", "", false
	}
	return src, strings.TrimSuffix(expected, "\n"), true
}

func TestRejectExtraSections(t *testing.T) {
	const valid = "--TEST--\nTitle\n--FILE--\n<?php echo 1;\n--EXPECT--\n1\n"
	for _, bad := range []string{"", valid + "--CLEAN--\n", valid + "--FILE--\n", strings.Replace(valid, "--FILE--", "--INI--\nx\n--FILE--", 1), strings.Replace(valid, "--EXPECT--", "--EXPECTF--", 1), valid + "\x00"} {
		if _, _, ok := splitPHPT(bad); ok {
			t.Errorf("unexpected acceptance %q", bad)
		}
	}
}

func manifest(t *testing.T) [][]string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(lock, "\n"), "\n")
	head := regexp.MustCompile(`^([a-f0-9]{40}) ([1-9][0-9]{0,2})$`).FindStringSubmatch(lines[0])
	if head == nil || !strings.HasSuffix(lock, "\n") || head[2] != strconv.Itoa(len(lines)-1) || len(lock) > 65536 {
		t.Fatal("invalid or truncated php-src lock")
	}
	names, digests := map[string]bool{}, map[string]bool{}
	var files [][]string
	for _, line := range lines[1:] {
		match := entry.FindStringSubmatch(line)
		if match == nil || names[match[2]] || digests[match[1]] {
			t.Fatal("invalid or duplicate lock entry", line)
		}
		names[match[2]], digests[match[1]] = true, true
		files = append(files, match)
	}
	return files
}

func TestManifest(t *testing.T) { manifest(t) }
