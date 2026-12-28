package php

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestSealedProgram(t *testing.T) {
	key, e := GenerateKey()
	if e != nil || len(key) != KeySize {
		t.Fatal(e)
	}
	defer clear(key)
	other, e := GenerateKey()
	if e != nil {
		t.Fatal(e)
	}
	defer clear(other)
	aad := []byte("team-4/billing@17")
	p, e := CompileFile("src/biz.php", imageFixture)
	if e != nil {
		t.Fatal(e)
	}
	box, e := p.Seal(key, aad)
	if e != nil {
		t.Fatal(e)
	}
	again, e := p.Seal(key, aad)
	if e != nil || bytes.Equal(again, box) {
		t.Fatal("expected distinct seals", e)
	}
	reject := func(k, data, label []byte) {
		t.Helper()
		if got, e := OpenProgram(k, data, label); got != nil || !errors.Is(e, ErrAuthentication) {
			t.Fatal("bad authentication", e)
		}
	}
	reject(other, box, aad)
	reject(key, box, nil)
	reject(key, box, []byte("team-4/billing@16"))
	for i := range box {
		changed := bytes.Clone(box)
		changed[i] ^= 0x10
		reject(key, changed, aad)
		reject(key, box[:i], aad)
	}
	raw, e := p.MarshalBinary()
	if e != nil {
		t.Fatal(e)
	}
	reject(key, raw, aad)
	if _, e = LoadProgram(box); !errors.Is(e, ErrOpcode) {
		t.Fatal(e)
	}
	if _, e = OpenSource(key, box, aad); !errors.Is(e, ErrAuthentication) {
		t.Fatal(e)
	}
	if _, e = OpenModules(key, box, aad); !errors.Is(e, ErrAuthentication) {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := OpenProgramContext(ctx, key, box, aad); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	after, e := OpenProgram(key, box, aad)
	if e != nil {
		t.Fatal(e)
	}
	clear(key)
	clear(box)
	v, e := New().Run(nil, after)
	if v != Bool(true) || e != nil {
		t.Fatal(v, e)
	}
}

func TestSealedModulesIsolated(t *testing.T) {
	key, e := GenerateKey()
	if e != nil {
		t.Fatal(e)
	}
	defer clear(key)
	m, e := CompileModules(map[string]string{
		"main.php": `require_once 'lib.php'; $total+=tax(7);return [$total,$count];`,
		"lib.php":  `$count+=1; function tax($v){return go_tax($v);}`,
	})
	if e != nil {
		t.Fatal(e)
	}
	aad := []byte("billing@2026-12")
	box, e := m.Seal(key, aad)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = OpenModules(key, box, []byte("billing@2026-11")); !errors.Is(e, ErrAuthentication) {
		t.Fatal(e)
	}
	c, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = OpenModulesContext(c, key, box, aad); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	loaded, e := OpenModules(key, box, aad)
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for n := 1; n <= 36; n++ {
		wg.Add(1)
		go func(n int64) {
			defer wg.Done()
			vm := New(WithModules(loaded))
			if e := vm.Bind("go_tax", func(x int64) int64 { return x * n }); e != nil {
				t.Error(e)
				return
			}
			for j := int64(1); j <= 20; j++ {
				v, e := vm.RunFile(nil, "main.php")
				if e != nil {
					t.Error(e)
					return
				}
				total, _ := v.Lookup(Int(0))
				count, _ := v.Lookup(Int(1))
				if total != Int(j*7*n) || count != Int(1) {
					t.Error(n, j, total, count)
					return
				}
			}
		}(int64(n))
	}
	wg.Wait()
}

func TestSealedSource(t *testing.T) {
	key, e := GenerateKey()
	if e != nil {
		t.Fatal(e)
	}
	defer clear(key)
	for _, src := range []string{"", "\x00\xef\xff", `<?php $n=3; return $n*7;`, strings.Repeat("z", maxSource)} {
		box, e := SealSource(key, src, nil)
		if e != nil {
			t.Fatal(e)
		}
		got, e := OpenSource(key, box, nil)
		if e != nil || got != src {
			t.Fatal("source changed", len(got), e)
		}
	}
	src := `$ran=true; return native(19);`
	box, e := SealSource(key, src, nil)
	if e != nil {
		t.Fatal(e)
	}
	vm := New()
	calls := 0
	if e := vm.Bind("native", func(n int) int { calls++; return n * 2 }); e != nil {
		t.Fatal(e)
	}
	if _, e = vm.EvalSealed(nil, key, box, []byte("mismatch")); !errors.Is(e, ErrAuthentication) {
		t.Fatal(e)
	}
	if _, ok := vm.Get("ran"); ok || calls != 0 {
		t.Fatal("rejected package ran")
	}
	v, e := vm.EvalSealed(nil, key, box, nil)
	if v != Int(38) || e != nil || calls != 1 {
		t.Fatal(v, e)
	}
	for _, n := range []int{0, 16, 24, 31, 33, 64} {
		k := make([]byte, n)
		if _, e = SealSource(k, src, nil); !errors.Is(e, ErrKeySize) {
			t.Fatal(n, e)
		}
		if _, e = OpenSource(k, box, nil); !errors.Is(e, ErrKeySize) {
			t.Fatal(n, e)
		}
	}
	if _, e = SealSource(key, strings.Repeat("!", maxSource+1), nil); !errors.Is(e, ErrLimit) {
		t.Fatal(e)
	}
	if _, e = SealSource(key, "", make([]byte, MaxAssociatedData+1)); !errors.Is(e, ErrLimit) {
		t.Fatal(e)
	}
}

// Check the documented wire layout against standard-library GCM. The
// default implementation on recent Go generates its own nonce, while older
// supported Go versions explicitly draw one from crypto/rand.
func TestSealGCMStandardLayout(t *testing.T) {
	key, e := GenerateKey()
	if e != nil {
		t.Fatal(e)
	}
	defer clear(key)
	src := "return 123;"
	aad := []byte("compat")
	box, e := SealSource(key, src, aad)
	if e != nil {
		t.Fatal(e)
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		t.Fatal(e)
	}
	g, e := cipher.NewGCM(block)
	if e != nil {
		t.Skip("explicit GCM nonces unavailable in this crypto mode")
	}
	ad := append(bytes.Clone(box[:sealHeader]), aad...)
	raw := box[sealHeader:]
	plain, e := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], ad)
	if e != nil || string(plain) != src {
		t.Fatal(e)
	}
}
