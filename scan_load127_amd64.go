//go:build goexperiment.simd && amd64 && !purego && go1.27

package php

import "simd/archsimd"

// The experimental load function changed its name in Go 1.27.
func loadBytes32(s []byte) archsimd.Uint8x32 {
	return archsimd.LoadUint8x32(s)
}

func storeBytes32(s []byte, v archsimd.Uint8x32) { v.Store(s) }
