//go:build !go1.24

package php

import (
	"crypto/cipher"
	"crypto/rand"
)

// Go 1.22/1.23 compatibility. The standard library's default GCM uses
// the same 12-byte nonce, 16-byte tag and authenticated data as Go 1.24+.
func sealGCM(block cipher.Block, dst, plain, ad []byte) ([]byte, error) {
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	return g.Seal(append(dst, nonce...), nonce, plain, ad), nil
}
func openGCM(block cipher.Block, body, ad []byte) ([]byte, error) {
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return g.Open(nil, body[:g.NonceSize()], body[g.NonceSize():], ad)
}
