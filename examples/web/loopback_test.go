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

func localServer(t *testing.T, clients int) (*app, *http.Client, string) {
	t.Helper()
	a, err := newApp(4, 16)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	stopped := make(chan error, 1)
	go func() { stopped <- serve(ctx, l, a) }()
	transport := &http.Transport{MaxIdleConnsPerHost: clients, MaxConnsPerHost: clients}
	client := http.Client{Transport: transport, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		cancel()
		if err := <-stopped; err != nil {
			t.Error(err)
		}
	})
	return a, &client, "http://" + l.Addr().String()
}

// This opt-in test measures a real server and client on the same host.
// One outstanding request per client, no retries, no proxy or redirects.
func TestLoopback(t *testing.T) {
	const clients, turns = 16, 1024
	a, client, base := localServer(t, clients)
	url := base + "/api/quote"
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
	if s := a.status(); s.Completed != clients*turns || s.Idle != 4 || s.Waiting != 0 || s.Failed+s.Rebuilt+s.Rejected+s.Canceled != 0 {
		t.Fatal(s)
	}
	slices.Sort(latencies)
	percentile := func(p int) time.Duration { return latencies[(p*len(latencies)+99)/100-1] }
	t.Logf("clients=%d calls=%d duration=%s rps=%.0f p50=%s p95=%s p99=%s max=%s",
		clients, len(latencies), elapsed, float64(len(latencies))/elapsed.Seconds(), percentile(50), percentile(95), percentile(99), latencies[len(latencies)-1])
}

// Exercise both pools through a single HTTP server. Every preset is
// followed by unrelated scripts, including failed business decisions.
func TestLoopbackExamples(t *testing.T) {
	const clients, cycles = 16, 32
	a, client, base := localServer(t, clients)
	type sample struct {
		id, want string
		vm       execution
	}
	var cases []sample
	for _, ex := range a.examples.Examples {
		for _, v := range ex.Variants {
			out, r, err := a.examples.Run(context.Background(), v.ID)
			if err != nil {
				t.Fatal(err)
			}
			cases = append(cases, sample{v.ID, string(out), metrics(r)})
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < cycles*(len(cases)+1); j++ {
				n := (i + j) % (len(cases) + 1)
				url := base + "/api/quote"
				var body io.Reader
				if n == len(cases) {
					body = strings.NewReader(sampleJSON)
				} else {
					url = base + "/api/examples/" + cases[n].id
				}
				resp, err := client.Post(url, "application/json", body)
				if err != nil {
					t.Error(err)
					return
				}
				b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
				_ = resp.Body.Close()
				if err != nil || resp.StatusCode != 200 || len(b) > maxBody {
					t.Error(err, resp.StatusCode, url)
					return
				}
				if n == len(cases) {
					var got response
					if json.Unmarshal(b, &got) != nil || got.Quote != expected(sampleOrders[0]) {
						t.Error(url, string(b))
						return
					}
				} else {
					var got exampleResponse
					c := cases[n]
					if json.Unmarshal(b, &got) != nil || got.ID != c.id || string(got.Result) != c.want ||
						got.VM.Slot < 1 || got.VM.Slot > 4 || got.VM.Steps != c.vm.Steps ||
						got.VM.PeakDepth != c.vm.PeakDepth || got.VM.MemoryCharged != c.vm.MemoryCharged {
						t.Error(url, string(b))
						return
					}
				}
			}
		}(i)
	}
	wg.Wait()
	if s := a.status(); s.Completed != clients*cycles || s.Idle != 4 || s.Waiting != 0 || s.Failed+s.Canceled+s.Rejected+s.Rebuilt != 0 {
		t.Fatal(s)
	}
	t.Logf("clients=%d example_calls=%d order_calls=%d", clients, clients*cycles*len(cases), clients*cycles)
}
