//go:build go1.24

package php

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"testing"
)

// Go 1.24+ GCM can manage its own nonce and store it in the ciphertext.
func TestOpcodeCipherManagedNonce(t *testing.T) {
	key, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	a, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		t.Fatal(err)
	}
	c := testOpcodeCipher("internal-nonce", a)
	p, err := Compile("return 21;")
	if err != nil {
		t.Fatal(err)
	}
	box, err := c.SealProgram(nil, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.SealProgram(nil, p, nil)
	if err != nil || box[8] != 0 || bytes.Equal(box, again) {
		t.Fatal("managed nonce", err)
	}
	got, err := c.OpenProgram(nil, box, nil)
	if err != nil {
		t.Fatal(err)
	}
	v, err := New().Run(nil, got)
	if err != nil || v != Int(21) {
		t.Fatal(v, err)
	}
}
