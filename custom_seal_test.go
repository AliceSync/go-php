package php

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"strings"
	"sync"
	"testing"
)

func testOpcodeAEAD(t *testing.T) cipher.AEAD {
	t.Helper()
	key, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	b, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	a, err := cipher.NewGCM(b)
	if err != nil {
		t.Skip("explicit GCM nonces unavailable in this crypto mode")
	}
	return a
}

func testOpcodeCipher(id string, a cipher.AEAD) OpcodeCipher {
	return OpcodeCipher{KeyID: id, Resolve: func(context.Context, string) (cipher.AEAD, error) { return a, nil }}
}

func TestOpcodeCipherFrame(t *testing.T) {
	a := testOpcodeAEAD(t)
	c := testOpcodeCipher("orders-v1", a)
	p, err := Compile("return 21*2;")
	if err != nil {
		t.Fatal(err)
	}
	aad := []byte("acme/orders/17")
	box, err := c.SealProgram(nil, p, aad)
	if err != nil {
		t.Fatal(err)
	}
	another, err := c.SealProgram(nil, p, aad)
	if err != nil || bytes.Equal(another, box) {
		t.Fatal("distinct seals", err)
	}
	raw, err := p.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	// Interoperate with the documented layout, independent of our reader.
	n := 16 + len(c.KeyID)
	h := n + a.NonceSize()
	if len(box) != h+len(raw)+a.Overhead() || string(box[:4]) != "GPHA" ||
		binary.BigEndian.Uint16(box[4:]) != 1 || box[6] != 1 || int(box[7]) != len(c.KeyID) ||
		box[8] != 12 || box[9] != 0 || binary.BigEndian.Uint16(box[10:]) != 16 ||
		int(binary.BigEndian.Uint32(box[12:])) != len(raw) || string(box[16:n]) != c.KeyID {
		t.Fatal("unexpected frame")
	}
	d, err := a.Open(nil, box[n:h], box[h:], append(bytes.Clone(box[:h]), aad...))
	if err != nil || !bytes.Equal(d, raw) {
		t.Fatal("standard GCM interop", err)
	}
	reject := func(candidate, data []byte) {
		t.Helper()
		if got, e := c.OpenProgram(nil, candidate, data); got != nil || !errors.Is(e, ErrAuthentication) {
			t.Fatal("accepted damaged frame", e)
		}
	}
	// The resolver knowingly maps several IDs to the same key. Changes
	// to the identifier must still be rejected by authentication.
	for i := range box {
		b := bytes.Clone(box)
		b[i] ^= 1
		reject(b, aad)
		reject(box[:i], aad)
	}
	reject(append(bytes.Clone(box), 0), aad)
	reject(box, nil)
	reject(box, []byte("acme/orders/18"))
	reject(raw, aad)
	oldKey, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(oldKey)
	legacy, err := p.Seal(oldKey, aad)
	if err != nil {
		t.Fatal(err)
	}
	reject(legacy, aad)
	if got, e := OpenProgram(oldKey, box, aad); got != nil || !errors.Is(e, ErrAuthentication) {
		t.Fatal("GPHS accepted GPHA", e)
	}
	if got, e := c.OpenModules(nil, box, aad); got != nil || !errors.Is(e, ErrAuthentication) {
		t.Fatal("wrong kind", e)
	}
	if got, e := testOpcodeCipher("orders-v1", testOpcodeAEAD(t)).OpenProgram(nil, box, aad); got != nil || !errors.Is(e, ErrAuthentication) {
		t.Fatal("wrong key", e)
	}
	cp := bytes.Clone(box)
	got, err := c.OpenProgram(nil, box, aad)
	if err != nil || !bytes.Equal(cp, box) {
		t.Fatal("input modified", err)
	}
	clear(box)
	v, err := New().Run(nil, got)
	if err != nil || v != Int(42) {
		t.Fatal(v, err)
	}
	// An authenticated payload still has to pass the regular image verifier.
	raw[0] ^= 1
	invalid, err := c.seal(nil, kindProgram, func() ([]byte, error) { return raw, nil }, aad)
	if err != nil {
		t.Fatal(err)
	}
	if got, e := c.OpenProgram(nil, invalid, aad); got != nil || !errors.Is(e, ErrOpcode) {
		t.Fatal("invalid image", e)
	}
}

func TestOpcodeCipherRotation(t *testing.T) {
	mod, err := CompileModules(map[string]string{
		"main.php":  `require_once "model.php";return (new Cost)->quote();`,
		"model.php": `class Cost{public function quote(){return 42;}}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]cipher.AEAD{"old": testOpcodeAEAD(t), "new": testOpcodeAEAD(t)}
	type tenantKey struct{}
	ctx := context.WithValue(context.Background(), tenantKey{}, "alice")
	c := OpcodeCipher{KeyID: "old", Resolve: func(ctx context.Context, id string) (cipher.AEAD, error) {
		if ctx.Value(tenantKey{}) != "alice" || keys[id] == nil {
			return nil, errors.New("private error")
		}
		return keys[id], nil
	}}
	old, err := c.SealModules(ctx, mod, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.KeyID = "new"
	next, err := c.SealModules(ctx, mod, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, e := c.OpenProgram(ctx, next, nil); got != nil || e != ErrAuthentication {
		t.Fatal("wrong program kind", e)
	}
	if got, e := c.OpenModules(context.Background(), old, nil); got != nil || e != ErrAuthentication {
		t.Fatal("wrong tenant", e)
	}
	c.KeyID = "" // reader does not need a write key
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m, e := c.OpenModules(ctx, [][]byte{old, next}[i%2], nil)
			if e != nil {
				t.Error(e)
				return
			}
			v, e := New(WithModules(m)).RunFile(nil, "main.php")
			if e != nil || v != Int(42) {
				t.Error(v, e)
			}
		}(i)
	}
	wg.Wait()
	delete(keys, "old")
	if got, e := c.OpenModules(ctx, old, nil); got != nil || e != ErrAuthentication {
		t.Fatal("retired key", e)
	}
	if _, e := c.OpenModules(ctx, next, nil); e != nil {
		t.Fatal(e)
	}
}

type badCipherSize struct {
	cipher.AEAD
	nonce, extra int
}

func (a badCipherSize) NonceSize() int { return a.nonce }
func (a badCipherSize) Overhead() int  { return a.extra }

func TestOpcodeCipherLimits(t *testing.T) {
	a := testOpcodeAEAD(t)
	p, err := Compile("return 42;")
	if err != nil {
		t.Fatal(err)
	}
	c := testOpcodeCipher(strings.Repeat("x", MaxOpcodeKeyID), a)
	aad := make([]byte, MaxAssociatedData)
	box, err := c.SealProgram(nil, p, aad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.OpenProgram(nil, box, aad); err != nil {
		t.Fatal(err)
	}
	if _, err = c.SealProgram(nil, nil, nil); !errors.Is(err, ErrOpcode) {
		t.Fatal(err)
	}
	if _, err = c.SealModules(nil, nil, nil); !errors.Is(err, ErrOpcode) {
		t.Fatal(err)
	}
	c.Resolve = func(context.Context, string) (cipher.AEAD, error) {
		t.Fatal("unexpected resolver call")
		return nil, nil
	}
	for _, s := range []string{"", "_id", "..", "other/path", "a\x00", "http:", "a b", "汉", c.KeyID + "x"} {
		cc := c
		cc.KeyID = s
		if got, e := cc.SealProgram(nil, p, nil); got != nil || e != ErrOpcodeCipher {
			t.Fatal("bad ID", s, e)
		}
	}
	over := append(aad, 0)
	if got, e := c.SealProgram(nil, p, over); got != nil || e != ErrLimit {
		t.Fatal(e)
	}
	if got, e := c.OpenProgram(nil, box, over); got != nil || e != ErrLimit {
		t.Fatal(e)
	}
	for _, k := range []int{0, 5, 6, 7, 8, 9, 10, 11, 12, 15, 16} {
		b := bytes.Clone(box)
		b[k] = 255
		if got, e := c.OpenProgram(nil, b, aad); got != nil || e != ErrAuthentication {
			t.Fatal("invalid header", k, e)
		}
	}
	for _, a := range []cipher.AEAD{nil, badCipherSize{nil, -1, 16}, badCipherSize{nil, 8, 16},
		badCipherSize{nil, 33, 16}, badCipherSize{nil, 12, -1}, badCipherSize{nil, 12, 15}, badCipherSize{nil, 12, 257}} {
		cc := testOpcodeCipher("orders", a)
		if got, e := cc.SealProgram(nil, p, nil); got != nil || e != ErrOpcodeCipher {
			t.Fatal("unsafe sizes", e)
		}
	}
}

func TestOpcodeCipherResolverFailure(t *testing.T) {
	a := testOpcodeAEAD(t)
	p, err := Compile("return 42;")
	if err != nil {
		t.Fatal(err)
	}
	c := testOpcodeCipher("demo", a)
	box, err := c.SealProgram(nil, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, cb := range []func(context.Context, string) (cipher.AEAD, error){
		nil,
		func(context.Context, string) (cipher.AEAD, error) { panic("private KMS error") },
		func(context.Context, string) (cipher.AEAD, error) { return a, errors.New("private KMS error") },
		func(context.Context, string) (cipher.AEAD, error) { return nil, nil },
	} {
		c.Resolve = cb
		if got, e := c.SealProgram(nil, p, nil); got != nil || e != ErrOpcodeCipher {
			t.Fatal("write failure", e)
		}
		if got, e := c.OpenProgram(nil, box, nil); got != nil || e != ErrAuthentication {
			t.Fatal("read failure", e)
		}
	}
	for _, open := range []bool{true, false} {
		for _, early := range []bool{true, false} {
			ctx, cancel := context.WithCancel(context.Background())
			if early {
				cancel()
			}
			c.Resolve = func(ctx context.Context, id string) (cipher.AEAD, error) {
				if early {
					t.Error("canceled request reached resolver")
				}
				cancel()
				return a, nil
			}
			if open {
				if got, e := c.OpenProgram(ctx, box, nil); got != nil || e != context.Canceled {
					t.Error(e)
				}
			} else if got, e := c.SealProgram(ctx, p, nil); got != nil || e != context.Canceled {
				t.Error(e)
			}
			cancel()
		}
	}
}
