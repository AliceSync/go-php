//go:build !goexperiment.simd || !amd64 || purego

package php

// Prefix helpers return the number of bytes handled, always ending on a
// character boundary. The portable path consumes the rest, including errors.
func countUTF8Blocks(s string, mask byte) (int, int) { return countUTF8Vectors(s, mask) }
func countMBBlocks(s string) (int, int)              { return countMBVectors(s) }
func caseAVX2([]byte, byte) int                      { return 0 }
func plainJSONBlocks(s string, slash bool) int       { return prefixVectors(s, 0, slash) }
func casePrefixBlocks(s string, first byte) int      { return prefixVectors(s, first, false) }

func utf16PairBlocks(string, bool) (int, int) { return 0, 0 }

const hasVectorScan = hasPortableVectors

func portableJSONScan() bool { return hasPortableVectors }
