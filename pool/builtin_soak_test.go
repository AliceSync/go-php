//go:build soak

package pool_test

import (
	"runtime"
	"testing"
)

func TestBuiltinPoolSoak(t *testing.T) {
	sampleBuiltinPool(t, 1)
}

// Keep the same pool alive for twenty times as many batches, with
// the same number of forced collections and reported observations.
func TestBuiltinPoolRetention(t *testing.T) {
	sampleBuiltinPool(t, 20)
}

// Repeatedly reuse successful VMs and rebuild failed slots. Compare the
// exact counters after each batch. Heap samples are observations, not a
// portable limit. Keep the pool live across the last collection.
func sampleBuiltinPool(t *testing.T, interval int) {
	const slots, clients, samples, cycles = 4, 8, 50, 2500
	workers := builtinPool(t, slots, clients)
	defer runtime.KeepAlive(workers)
	for i := 0; i <= samples*interval; i++ {
		if i > 0 {
			exerciseBuiltinPool(t, workers, (i-1)*clients*cycles, clients, cycles)
		}
		if i%interval != 0 {
			continue
		}
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		s := workers.Stats()
		t.Logf("requests=%d ok=%d stopped=%d rebuilt=%d heap_bytes=%d objects=%d gc_cycles=%d goroutines=%d allocated_bytes=%d pause_ns=%d",
			s.Completed+s.Failed, s.Completed, s.Failed, s.Rebuilt, m.HeapAlloc, m.HeapObjects, m.NumGC, runtime.NumGoroutine(), m.TotalAlloc, m.PauseTotalNs)
	}
}
