//go:build soak

package rules

import (
	"context"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// TestShowcaseLatency measures a closed set of clients sharing four VMs.
// Each client waits for its result before submitting the next preset.
// Latency ends after Suite.Run (including encoding and reset). Wall time
// also includes checking the JSON. Sort and report outside both timers.
func TestShowcaseLatency(t *testing.T) {
	for _, clients := range []int{4, 8, 16} {
		t.Run(strconv.Itoa(clients), func(t *testing.T) {
			const slots = 4
			s := suite(t, slots, 16)
			ctx := context.Background()
			var ids []string
			for _, ex := range s.Examples {
				for _, v := range ex.Variants {
					ids = append(ids, v.ID)
					for j := 0; j < slots; j++ {
						got, _, err := s.Run(ctx, v.ID)
						if err != nil || string(got) != expected[v.ID] {
							t.Fatal(v.ID, err)
						}
					}
				}
			}
			n := len(ids) * 16 * 360
			if testing.Short() {
				n = len(ids) * 16
			}
			total := make([]int64, n)
			wait := make([]int64, n)
			vm := make([]int64, n)
			begin := make(chan struct{})
			var ready, done sync.WaitGroup
			ready.Add(clients)
			done.Add(clients)
			for i := 0; i < clients; i++ {
				go func(client int) {
					defer done.Done()
					ready.Done()
					<-begin
					// Each worker owns a contiguous slice. Rotate the starting
					// rule to avoid synchronizing all clients on the same case.
					base := client * (n / clients)
					for j := 0; j < n/clients; j++ {
						id := ids[(client+j)%len(ids)]
						start := time.Now()
						got, report, err := s.Run(ctx, id)
						total[base+j] = time.Since(start).Nanoseconds()
						wait[base+j] = report.Wait.Nanoseconds()
						vm[base+j] = report.Execution.Nanoseconds()
						if err != nil || string(got) != expected[id] {
							t.Error(id, err)
							return
						}
					}
				}(i)
			}
			ready.Wait()
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			start := time.Now()
			close(begin)
			done.Wait()
			elapsed := time.Since(start)
			runtime.ReadMemStats(&after)
			st := s.workers.Stats()
			if st.Completed != uint64(n+slots*len(ids)) || st.Idle != slots || st.Waiting != 0 ||
				st.Rejected+st.Failed+st.Canceled+st.Rebuilt != 0 {
				t.Fatal(st)
			}
			slices.Sort(total)
			slices.Sort(wait)
			slices.Sort(vm)
			percentile := func(series []int64, p int) int64 { return series[(p*n+999)/1000-1] }
			t.Logf("clients=%d calls=%d elapsed_ns=%d p50_ns=%d p95_ns=%d p99_ns=%d p999_ns=%d max_ns=%d wait99_ns=%d vm99_ns=%d gc=%d pause_ns=%d",
				clients, n, elapsed.Nanoseconds(), percentile(total, 500), percentile(total, 950),
				percentile(total, 990), percentile(total, 999), total[n-1], percentile(wait, 990),
				percentile(vm, 990), after.NumGC-before.NumGC, after.PauseTotalNs-before.PauseTotalNs)
		})
	}
}
