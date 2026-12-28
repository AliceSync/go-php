//go:build go1.24

package php

import "crypto/cipher"

func sealGCM(block cipher.Block, dst, plain, ad []byte) ([]byte, error) {
	g, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return g.Seal(dst, nil, plain, ad), nil
}
func openGCM(block cipher.Block, body, ad []byte) ([]byte, error) {
	g, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return g.Open(nil, nil, body, ad)
}
