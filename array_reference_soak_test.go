//go:build phpref && soak

package php

import "testing"

// The regular reference suite includes two batches with known edge cases.
// Recheck all 32,768 long traces before an array storage or COW change.
func TestLongAliasSequences(t *testing.T) {
	for batch := range 16 {
		checkLongAliasSequences(t, batch)
	}
}
