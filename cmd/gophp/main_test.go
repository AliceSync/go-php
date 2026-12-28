package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestCLI(t *testing.T) {
	dir := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if e := os.Chdir(wd); e != nil {
			t.Error(e)
		}
	}()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ok := func(line string) string {
		t.Helper()
		var buf bytes.Buffer
		check(run(strings.Fields(line), &buf))
		return buf.String()
	}
	fail := func(line string) {
		t.Helper()
		var buf bytes.Buffer
		if e := run(strings.Fields(line), &buf); e == nil || buf.Len() != 0 {
			t.Fatal("unexpected output", line, e, buf.String())
		}
	}
	check(os.Mkdir("lib", 0700))
	check(os.WriteFile("main.php", []byte(`<?php require 'lib/calc.php'; return rate(5);`), 0600))
	check(os.WriteFile("lib/calc.php", []byte(`<?php function rate(int $n):int{return $n*9;}`), 0600))
	check(os.WriteFile("p.php", []byte(`<?php $secret="HIDE-ME";$s=0;for($i=0;$i<16;++$i)$s+=$i;return $s;`), 0600))
	ok("keygen -out app.key")
	key, e := os.ReadFile("app.key")
	check(e)
	defer clear(key)
	if len(key) != php.KeySize {
		t.Fatal("invalid key length")
	}
	fail("keygen -out app.key")
	ok("pack -key app.key -aad v1 -mode modules -out bundle main.php lib/calc.php")
	ok("pack -key app.key -aad v1 -name rules/in.php -out script p.php")
	ok("pack -mode source -key app.key -out source p.php")
	ok("pack -plain -out cache p.php")
	for _, file := range []string{"app.key", "bundle", "script", "source", "cache"} {
		info, e := os.Stat(file)
		check(e)
		if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
			t.Fatal("public output", file)
		}
	}
	data, e := os.ReadFile("bundle")
	check(e)
	m, e := php.OpenModules(key, data, []byte("v1"))
	check(e)
	vm := php.New(php.WithModules(m))
	v, e := vm.RunFile(nil, "main.php")
	check(e)
	if v != php.Int(45) {
		t.Fatal(v)
	}
	if !strings.Contains(ok("disasm -mode modules -key app.key -aad v1 bundle"), "rate") {
		t.Fatal("missing function")
	}
	for _, line := range []string{"disasm -plain cache", "disasm -key app.key -aad v1 script", "disasm -key app.key -mode source source"} {
		s := ok(line)
		if !strings.Contains(s, "range.reduce") || strings.Contains(s, "HIDE-ME") {
			t.Fatal(s)
		}
	}
	for _, line := range []string{
		"pack -out clear p.php", "pack -plain -mode source -out clear p.php",
		"pack -plain -key app.key -out clear p.php", "pack -plain -out cache p.php",
		"pack -mode modules -key app.key -out clear ../a.php",
		"pack -mode modules -key app.key -out clear p.php p.php",
		"disasm -key app.key -aad v2 script", "disasm -plain script", "disasm -key app.key cache",
		"disasm -key app.key -mode modules -aad v1 script",
	} {
		fail(line)
	}
	if _, e := os.Lstat("clear"); !errors.Is(e, os.ErrNotExist) {
		t.Fatal(e)
	}
	if runtime.GOOS != "windows" {
		check(os.Symlink("app.key", "link.key"))
		fail("pack -key link.key -out clear p.php")
		check(os.Symlink("lib", "alias"))
		fail("pack -key app.key -mode modules -out clear alias/calc.php")
		check(os.Chmod("app.key", 0644))
		fail("pack -key app.key -out clear p.php")
	}
	if err = run([]string{"help"}, io.Discard); err != nil {
		t.Fatal(err)
	}
}
func TestNoImplicitExecution(t *testing.T) {
	dir := t.TempDir()
	src, out := filepath.Join(dir, "input.php"), filepath.Join(dir, "image")
	if err := os.WriteFile(src, []byte(`<?php throw new Exception("must not execute");`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"pack", "-plain", "-out", out, src}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"disasm", "-plain", out}, io.Discard); err != nil {
		t.Fatal(err)
	}
}
