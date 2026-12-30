//go:build soak

package php_test

import "testing"

// Try all 256 initial instruction alignments, with cancellation and
// catchable injection at checks 2 through 14 of a 94-item stream.
// Poll 99 covers successful completion without interruption.
func TestEnumStreamAllCheckpoints(t *testing.T) {
	checkEnumPeriods(t, 1, []int32{2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 99})
}
