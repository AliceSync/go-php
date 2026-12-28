//go:build soak

package main

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Observe a live pool across GC cycles, without HTTP or a growing result log.
// Process heap samples are diagnostics, not an assertion about the Go runtime.
func TestPricingSoak(t *testing.T) {
	const clients, rounds = 16, 10
	turns := 62_500
	if testing.Short() {
		turns = 6_250
	}
	p, err := newPricing(4, 16)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	var memory runtime.MemStats
	for round := 1; round <= rounds; round++ {
		var wg sync.WaitGroup
		for id := 0; id < clients; id++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < turns; j++ {
					i := (round-1)*clients*turns + j*clients + id
					o := sampleOrders[i%len(sampleOrders)]
					o.qty = [len(catalog)]int64{int64(1 + i%20), int64(i / 20 % 21), int64(i / 420 % 21)}
					got, r, err := calculate(ctx, p, o)
					if err != nil || got != expected(o) || r.Slot < 1 || r.Slot > 4 || r.Stats.Steps < 1 {
						t.Errorf("order %d: got %+v, want %+v, report %+v, err %v", i, got, expected(o), r, err)
						return
					}
				}
			}(id)
		}
		wg.Wait()
		s := p.Stats()
		if s.Completed != uint64(round*clients*turns) || s.Failed+s.Rebuilt+s.Rejected+s.Canceled != 0 ||
			s.Idle != 4 || s.Waiting != 0 {
			t.Fatal(s)
		}
		runtime.GC()
		runtime.ReadMemStats(&memory)
		t.Logf("completed=%d heap_bytes=%d heap_objects=%d gc=%d forced=%d",
			s.Completed, memory.HeapAlloc, memory.HeapObjects, memory.NumGC, memory.NumForcedGC)
	}
	runtime.KeepAlive(p)
}

// Keep all clients busy without pauses. Deadline failures are permitted
// under contention, but must be explicit, counted and recoverable.
func TestContinuousHTTP(t *testing.T) {
	a := application(t)
	const clients, turns = 24, 64
	var wg sync.WaitGroup
	var timeouts [clients]int
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for turn := 0; turn < turns; turn++ {
				o, body := concurrentOrder(i, turn)
				w := send(a, post(body))
				if w.Code == 504 && strings.TrimSpace(w.Body.String()) == `{"error":"deadline_exceeded"}` {
					timeouts[i]++
					continue
				}
				var got response
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Quote != expected(o) {
					t.Errorf("client %d turn %d: %d %s", i, turn, w.Code, w.Body)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	var n uint64
	for _, count := range timeouts {
		n += uint64(count)
	}
	s := a.status()
	if s.Completed == 0 || s.Completed+n != clients*turns || s.Failed+s.Canceled != n || s.Idle != 4 || s.Waiting != 0 || s.Rejected != 0 {
		t.Fatal(s, n)
	}
	t.Logf("completed=%d deadlines=%d", s.Completed, n)
	// Drain the whole channel in order, including any retired slots.
	for i := 0; i < s.Size; i++ {
		w := send(a, post(sampleJSON))
		var got response
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Quote != expected(sampleOrders[0]) {
			t.Fatal(w.Code, w.Body)
		}
	}
	if s := a.status(); s.Rebuilt != s.Failed || s.Idle != 4 {
		t.Fatal(s)
	}
}
