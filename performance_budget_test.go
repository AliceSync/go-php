//go:build perfcheck

package php

import (
	"encoding/csv"
	"os"
	"slices"
	"strconv"
	"testing"
)

// Compare VM counters independently of time and Go heap allocations.
// Deliberate billing changes require reviewing the optional baseline
// and the effect on applications with tight limits.
func TestPerformanceBudget(t *testing.T) {
	metrics := [...]string{"steps/op", "logicalB/op", "depth/op"}
	for _, suite := range []string{"paired", "replace"} {
		path := "docs/bench/arrays/" + suite + "/summary.csv"
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(f).ReadAll()
		f.Close()
		if err != nil || len(rows) < 2 || rows[0][0] != "case" {
			t.Fatalf("%s: invalid counter report: %v", path, err)
		}
		var cols [len(metrics)]int
		for i, key := range metrics {
			cols[i] = slices.Index(rows[0], "after_"+key)
			if cols[i] < 0 {
				t.Fatalf("%s missing %s", path, key)
			}
		}
		base := make(map[string][]string)
		for _, row := range rows[1:] {
			if row[0] == "" || base[row[0]] != nil {
				t.Fatalf("%s: invalid case %q", path, row[0])
			}
			base[row[0]] = row
		}
		for _, tc := range performanceCases(suite == "replace") {
			row, found := base[tc.name]
			if !found {
				t.Errorf("%s missing case %s", path, tc.name)
				continue
			}
			delete(base, tc.name)
			t.Run(suite+"/"+tc.name, func(t *testing.T) {
				check, stats := tc.prepare(t, tc.program(t, true), true)
				check()
				check()
				s := stats()
				now := [...]int64{s.Steps, s.MemoryCharged, int64(s.PeakDepth)}
				for i, col := range cols {
					prev, err := strconv.ParseInt(row[col], 10, 64)
					if err != nil || prev < 0 {
						t.Fatalf("invalid %s in %s: %q", metrics[i], path, row[col])
					}
					if prev != now[i] {
						t.Logf("%s: %d -> %d (%+d)", metrics[i], prev, now[i], now[i]-prev)
						if now[i] > prev {
							t.Fail()
						}
					}
				}
			})
		}
		for name := range base {
			t.Errorf("%s: case %s no longer exercised", path, name)
		}
	}
}
