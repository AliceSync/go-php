//go:build textbench

package php_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Hand the native timing driver the same input bytes and expected output
// as the Go benchmarks. Binary data is base64-encoded by encoding/json.
func TestTextBenchmarkCases(t *testing.T) {
	enc := json.NewEncoder(os.Stdout)
	record := func(name, op, s, expected string, a, b int64) {
		t.Helper()
		if e := enc.Encode([]any{name, op, []byte(s), []byte(expected), a, b}); e != nil {
			t.Fatal(e)
		}
	}
	vm := php.New()
	for _, pair := range [][2]string{{"mb_strlen", "MBLength"}, {"strtolower", "StringCase"}, {"mb_substr", "MBSubstring"}} {
		for _, tc := range textInputs(pair[0]) {
			got, e := vm.Call(context.Background(), tc.fn, tc.args()...)
			if e != nil {
				t.Fatal(e)
			}
			op := tc.fn
			if tc.encoding != "" {
				op += "/" + tc.encoding
			}
			record(pair[1]+"/"+tc.name, op, tc.s, got.String(), tc.start, tc.length)
		}
	}
	for _, tc := range jsonWorkloads() {
		for _, op := range jsonActions {
			expected := tc.s
			if op == "validate" {
				expected = "1"
			}
			record("JSON/"+tc.name+"/"+op, op, tc.s, expected, jsonFlags(tc.name), 0)
		}
	}
}
