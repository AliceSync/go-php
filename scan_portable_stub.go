//go:build !goexperiment.simd || !go1.27 || purego

package php

const hasPortableVectors = false

func foldCaseVectors([]byte, byte) int         { return 0 }
func utf16PairVectors(string, bool) (int, int) { return 0, 0 }
func countUTF8Vectors(string, byte) (int, int) { return 0, 0 }
func countMBVectors(string) (int, int)         { return 0, 0 }
func prefixVectors(string, byte, bool) int     { return 0 }
