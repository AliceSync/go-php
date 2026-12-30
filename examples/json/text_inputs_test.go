//go:build textbench

package main

import (
	"encoding/json"
	"os"
	"testing"
)

// Export exactly the inputs and expected bytes used by BenchmarkPreview.
// The native process reads these as data on stdin.
func TestTextBenchmarkCases(t *testing.T) {
	out := json.NewEncoder(os.Stdout)
	for _, tc := range previewBenchmarks() {
		inputs, outputs := tc.requests()
		if err := out.Encode([3]any{"Preview/" + tc.name, inputs, outputs}); err != nil {
			t.Fatal(err)
		}
	}
}
