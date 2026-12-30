//go:build soak

package main

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"weak"

	php "github.com/AliceSync/go-php"
)

func TestPreviewSoak(t *testing.T) {
	previewSoak(t, previewLoad{batches: 10, collections: 1})
}

// Run the two subtests in separate processes to compare their heaps.
// Reuse the same four-slot pool, either keeping client goroutines alive
// across batches or creating new ones. Log only after the last sample.
func TestPreviewRetention(t *testing.T) {
	for _, mode := range []string{"persistent", "fresh"} {
		t.Run(mode, func(t *testing.T) {
			previewSoak(t, previewLoad{batches: 128, collections: 2, reuseClients: mode == "persistent"})
		})
	}
}

type previewLoad struct {
	batches      int
	collections  int
	reuseClients bool
}

func previewSoak(t *testing.T, cfg previewLoad) {
	const clients, slots = 8, 4
	batches, turns := cfg.batches, 1250
	if testing.Short() {
		batches, turns = 4, 16
	}
	p, err := build()
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.KeepAlive(p)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	// Give each failing request and each client's batch a distinct
	// context. Markers are larger than a Go tiny allocation. A weak
	// pointer is an observation, never a guarantee of prompt collection.
	type marker [128]byte
	type key struct{}
	var marks [clients + slots]weak.Pointer[marker]
	tagged := func(i int) context.Context {
		m := new(marker)
		marks[i] = weak.Make(m)
		return context.WithValue(ctx, key{}, m)
	}
	body := [2]string{
		strings.Repeat("中文A📦", 512),
		strings.Repeat(`\u4e2d\u6587A\ud83d\udce6`, 512),
	}
	var done sync.WaitGroup
	work := func(id, batch int) {
		defer done.Done()
		c := tagged(slots + id)
		for i := range turns {
			n := (batch*clients+id)*turns + i
			k := strconv.Itoa(n)
			got, err := preview(c, p, `{"id":`+k+`,"body":"`+body[n%2]+`"}`)
			want := `{"id":"` + k + `","length":2048,"preview":"中文A📦中文A📦中文A📦","truncated":true}`
			if err != nil || got != want {
				t.Errorf("request %d: %.180q %v", n, got, err)
				return
			}
		}
	}
	var jobs [clients]chan int
	if cfg.reuseClients {
		var workers sync.WaitGroup
		for id := range jobs {
			jobs[id] = make(chan int)
			workers.Go(func() {
				for batch := range jobs[id] {
					work(id, batch)
				}
			})
		}
		defer func() {
			for _, ch := range jobs {
				close(ch)
			}
			workers.Wait()
		}()
	}
	type sample struct {
		completed, failed, rebuilt, heap, objects, allocated uint64
		gc                                                   uint32
		goroutines, live                                     int
	}
	data := make([]sample, batches)
	var mem runtime.MemStats
	for batch := range batches {
		for i := range slots {
			got, err := preview(tagged(i), p, `{"id":1,"body":"`+"\xff"+`"}`)
			var ex *php.Error
			if got != "" || !errors.As(err, &ex) || ex.Kind != "JsonException" || ex.Code != 5 {
				t.Fatalf("invalid UTF-8: %q %v", got, err)
			}
		}
		done.Add(clients)
		for id := range clients {
			if cfg.reuseClients {
				jobs[id] <- batch
			} else {
				go work(id, batch)
			}
		}
		done.Wait()
		s := p.Stats()
		if s.Idle != slots || s.Waiting != 0 || s.Completed != uint64((batch+1)*clients*turns) ||
			s.Failed != uint64(slots*(batch+1)) || s.Rebuilt != s.Failed || s.Rejected+s.Canceled != 0 {
			t.Fatal(s)
		}
		for range cfg.collections {
			runtime.GC()
		}
		runtime.ReadMemStats(&mem)
		live := 0
		for _, ref := range marks {
			if ref.Value() != nil {
				live++
			}
		}
		data[batch] = sample{
			completed: s.Completed, failed: s.Failed, rebuilt: s.Rebuilt,
			heap: mem.HeapAlloc, objects: mem.HeapObjects, allocated: mem.TotalAlloc,
			gc: mem.NumGC, goroutines: runtime.NumGoroutine(), live: live,
		}
	}
	for _, r := range data {
		t.Logf("completed=%d expected_failures=%d rebuilt=%d heap=%d objects=%d allocated=%d gc=%d goroutines=%d live=%d",
			r.completed, r.failed, r.rebuilt, r.heap, r.objects, r.allocated, r.gc, r.goroutines, r.live)
	}
}
