//go:build soak

package rules

import (
	"context"
	"runtime"
	"sync"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Interleave unrelated requests on the same four slots. No precomputed
// responses are served. Compare ordered JSON and accounting on every call.
func TestShowcaseSoak(t *testing.T) {
	const slots, clients, batches, cycles = 4, 8, 8, 900
	s := suite(t, slots, clients)
	type job struct {
		id    string
		stats php.Stats
	}
	ctx := context.Background()
	var jobs []job
	for _, ex := range s.Examples {
		for _, v := range ex.Variants {
			out, report, err := s.Run(ctx, v.ID)
			if err != nil || string(out) != expected[v.ID] {
				t.Fatal(v.ID, string(out), err)
			}
			jobs = append(jobs, job{v.ID, report.Stats})
		}
	}
	if len(jobs) != len(expected) {
		t.Fatal("missing presets")
	}
	defer runtime.KeepAlive(s)
	var mem runtime.MemStats
	for batch := 0; batch <= batches; batch++ {
		if batch > 0 {
			var wg sync.WaitGroup
			for i := 0; i < clients; i++ {
				wg.Add(1)
				go func(offset int) {
					defer wg.Done()
					for n := 0; n < cycles*len(jobs); n++ {
						j := jobs[(n+offset)%len(jobs)]
						out, report, err := s.Run(ctx, j.id)
						if err != nil || string(out) != expected[j.id] || report.Stats != j.stats || report.Slot < 1 || report.Slot > slots {
							t.Errorf("request %s: JSON %q, report %+v, expected stats %+v, error %v", j.id, out, report, j.stats, err)
							return
						}
					}
				}(i + batch)
			}
			wg.Wait()
		}
		st := s.workers.Stats()
		n := batch * clients * cycles * len(jobs)
		if st.Completed != uint64(n+len(jobs)) || st.Idle != slots || st.Waiting != 0 || st.Rejected+st.Canceled+st.Failed+st.Rebuilt != 0 {
			t.Fatal(st)
		}
		runtime.GC()
		runtime.ReadMemStats(&mem)
		t.Logf("calls=%d heap_bytes=%d objects=%d gc_cycles=%d goroutines=%d", n, mem.HeapAlloc, mem.HeapObjects, mem.NumGC, runtime.NumGoroutine())
	}
}
