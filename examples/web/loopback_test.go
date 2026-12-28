//go:build loopback

package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// This opt-in test measures a real server and client on the same host.
// One outstanding request per client, no retries, no proxy or redirects.
func TestLoopback(t *testing.T) {
	const clients, turns = 16, 1024
	a, err := newApp(4, 16)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- serve(ctx, l, a) }()
	transport := &http.Transport{MaxIdleConnsPerHost: clients, MaxConnsPerHost: clients}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	url := "http://" + l.Addr().String() + "/api/quote"
	var wg sync.WaitGroup
	begin := make(chan struct{})
	latencies := make([]time.Duration, clients*turns)
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-begin
			for turn := 0; turn < turns; turn++ {
				o, body := concurrentOrder(i, turn)
				start := time.Now()
				resp, e := client.Post(url, "application/json", strings.NewReader(body))
				if e != nil {
					t.Errorf("client %d request %d: %v", i, turn, e)
					return
				}
				b, e := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
				_ = resp.Body.Close()
				latencies[i*turns+turn] = time.Since(start)
				var got response
				if e != nil || resp.StatusCode != 200 || len(b) > maxBody || json.Unmarshal(b, &got) != nil ||
					got.Quote != expected(o) || got.VM.Slot < 1 || got.VM.Slot > 4 || got.VM.Steps <= 0 {
					t.Errorf("client %d request %d: %v %d %s", i, turn, e, resp.StatusCode, b)
					return
				}
			}
		}(i)
	}
	start := time.Now()
	close(begin)
	wg.Wait()
	elapsed := time.Since(start)
	transport.CloseIdleConnections()
	cancel()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if s := a.status(); s.Completed != clients*turns || s.Idle != 4 || s.Waiting != 0 || s.Failed+s.Rebuilt+s.Rejected+s.Canceled != 0 {
		t.Fatal(s)
	}
	slices.Sort(latencies)
	percentile := func(p int) time.Duration { return latencies[(p*len(latencies)+99)/100-1] }
	t.Logf("clients=%d calls=%d duration=%s rps=%.0f p50=%s p95=%s p99=%s max=%s",
		clients, len(latencies), elapsed, float64(len(latencies))/elapsed.Seconds(), percentile(50), percentile(95), percentile(99), latencies[len(latencies)-1])
}
