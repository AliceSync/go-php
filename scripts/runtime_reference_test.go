//go:build phpref

package scripts_test

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"github.com/AliceSync/go-php/internal/phpref"
)

// Pass only numeric data via stdin. No external PHP code or user-supplied
// program fragments are evaluated. The fixed driver preserves numeric types.
func TestNativeRuntime(t *testing.T) {
	const driver = `
foreach (json_decode(stream_get_contents(STDIN), true, 16, JSON_THROW_ON_ERROR) as $rows) {
    echo json_encode(runtimeSeries($rows), JSON_THROW_ON_ERROR | JSON_PRESERVE_ZERO_FRACTION), "\n";
}
`
	inputs := make([][][]int, runtimeSets)
	for i := range inputs {
		inputs[i] = runtimeRows(i)
	}
	data, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	native := phpref.Run(t, runtimeProgram+driver, nil, data)
	for i, rows := range inputs {
		var result []json.RawMessage
		if err = native.Decode(&result); err != nil {
			t.Fatalf("set=%d: %v", i, err)
		}
		want := runtimeExpected(rows)
		if len(result) != len(want) {
			t.Fatalf("set=%d: %d rows, want %d", i, len(result), len(want))
		}
		for j, row := range want {
			raw, e := json.Marshal(row)
			if e != nil {
				t.Fatal(e)
			}
			if !bytes.Equal(raw, result[j]) {
				t.Fatalf("set=%d row=%d PHP=%s model=%s", i, j, result[j], raw)
			}
		}
	}
	if err = native.Decode(new(any)); err != io.EOF {
		t.Fatal("extra PHP output", err)
	}
	t.Logf("%d sets x 64 operations on PHP 8.5, all rows match the Go model", runtimeSets)
	checkRuntimeCorpus(t)
}
