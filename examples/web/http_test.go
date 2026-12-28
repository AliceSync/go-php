package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

const sampleJSON = `{"tier":"silver","delivery":"standard","items":{"K75":1,"M20":1,"H80":1}}`

func application(t testing.TB) *app {
	t.Helper()
	a, err := newApp(4, 32)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func post(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/quote", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	return r
}

func send(a *app, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}

func TestWebExample(t *testing.T) {
	a := application(t)
	for path, asset := range a.assets {
		w := send(a, httptest.NewRequest("GET", "http://localhost"+path, nil))
		if w.Code != 200 || w.Header().Get("Content-Type") != asset.mime || len(asset.data) == 0 || !bytes.Equal(w.Body.Bytes(), asset.data) {
			t.Fatal(path, w.Code)
		}
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatal("missing header", path)
		}
	}
	markup := string(a.assets["/"].data)
	_, code, _ := strings.Cut(markup, "<code>")
	code, _, _ = strings.Cut(code, "</code>")
	if html.UnescapeString(code) != ruleSource || strings.Contains(markup, "ZgotmplZ") {
		t.Fatal("unexpected rule preview")
	}
	ids := map[string]bool{}
	for _, m := range regexp.MustCompile(`\bid="([^"]+)"`).FindAllStringSubmatch(markup, -1) {
		if ids[m[1]] {
			t.Fatalf("duplicate HTML id %q", m[1])
		}
		ids[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`byId\("([^"]+)"\)`).FindAllStringSubmatch(string(a.assets["/app.js"].data), -1) {
		if !ids[m[1]] {
			t.Fatalf("missing HTML id %q", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`(?:href|src)="(/[^"]*)"`).FindAllStringSubmatch(markup, -1) {
		if _, ok := a.assets[m[1]]; !ok {
			t.Fatal("missing asset", m[1])
		}
	}
	r := post(sampleJSON)
	r.Header.Set("Origin", "http://127.0.0.1:8080")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := send(a, r)
	var got response
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Quote != expected(sampleOrders[0]) ||
		got.VM.Slot != 1 || got.VM.Steps < 1 || got.VM.MemoryCharged < 1 || got.Pool.Completed != 1 || got.Pool.Idle != 4 {
		t.Fatal(w.Code, w.Body)
	}
	w = send(a, httptest.NewRequest("GET", "http://localhost/api/pool", nil))
	var state poolStatus
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || state != got.Pool {
		t.Fatal(w.Code, w.Body)
	}
	if w = send(a, httptest.NewRequest("GET", "http://localhost/healthz", nil)); w.Code != 200 || w.Body.String() != "ok\n" {
		t.Fatal(w.Code, w.Body)
	}
}

func TestOrderRejections(t *testing.T) {
	a := application(t)
	for _, bad := range []string{
		"", "null", "[]", "{}", "{", "{true:1}", sampleJSON + "{}",
		sampleJSON + "null", sampleJSON + "!", sampleJSON + "\x80",
		`{"tier":"gold","delivery":"standard"}`,
		`{"tier":null,"delivery":"standard","items":{"K75":1}}`,
		`{"items":{"K75":1},"delivery":"express","tier":"vip"}`,
		`{"tier":"gold","delivery":"pickup","items":{"K75":1}}`,
		`{"tier":"gold","tier":"silver","delivery":"express","items":{"K75":1}}`,
		`{"tier":"gold","delivery":"express","items":{"M20":1},"items":{"K75":1}}`,
		`{"tier":"gold","Delivery":"express","items":{"K75":1}}`,
		`{"tier":"gold","delivery":"express","items":{},"items":{"M20":1}}`,
		`{"tier":"gold","delivery":"express","items":null}`,
		`{"tier":"gold","delivery":"express","items":{"M20":1},"price":0}`,
		`{"tier":"gold","delivery":"express","items":{"M20":1},"script":"return 1;"}`,
		`{"tier":"gold","delivery":"express","items":{"M20":1,"\u004d20":2}}`,
	} {
		w := send(a, post(bad))
		if w.Code != 400 || strings.TrimSpace(w.Body.String()) != `{"error":"invalid_order"}` {
			t.Fatalf("%q: %d %s", bad, w.Code, w.Body)
		}
	}
	for _, row := range []string{`"bad":1`, `"k75":1`, `"K75":1,"K75":2`, `"K75":-1`, `"K75":0`, `"K75":21`, `"K75":1.0`, `"K75":2e0`, `"K75":9223372036854775808`, `"K75":"1"`, `"K75":[]`, `"K75":null`, `"K75":true`} {
		w := send(a, post(`{"tier":"regular","delivery":"standard","items":{`+row+"}}"))
		if w.Code != 400 {
			t.Fatal(row, w.Code)
		}
	}
	if s := a.status(); s.Completed+s.Failed+s.Rejected != 0 {
		t.Fatal("invalid data reached VM", s)
	}
}

func TestHTTPBoundary(t *testing.T) {
	a := application(t)
	for _, tc := range []struct {
		status int
		change func(*http.Request)
	}{
		{403, func(r *http.Request) { r.Host = "example.invalid:8080" }},
		{403, func(r *http.Request) { r.Host = "127.0.0.1:invalid" }},
		{403, func(r *http.Request) { r.Header.Set("Origin", "http://localhost:9000") }},
		{403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }},
		{403, func(r *http.Request) { r.Header["Sec-Fetch-Site"] = []string{"same-origin", "cross-site"} }},
		{403, func(r *http.Request) { r.Header["Origin"] = []string{"http://127.0.0.1:8080", "null"} }},
		{404, func(r *http.Request) { r.URL.Path = "/pricing.php" }},
		{404, func(r *http.Request) { r.URL.Path = "/ui/" }},
		{404, func(r *http.Request) { r.URL.RawQuery = "price=0" }},
		{405, func(r *http.Request) { r.Method = "GET" }},
		{405, func(r *http.Request) { r.URL.Path = "/api/pool" }},
		{415, func(r *http.Request) { r.Header.Del("Content-Type") }},
		{415, func(r *http.Request) { r.Header.Add("Content-Type", "text/plain") }},
		{415, func(r *http.Request) { r.Header.Set("Content-Type", "application/json; charset=GBK") }},
		{415, func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") }},
		{413, func(r *http.Request) { r.ContentLength = maxBody + 1 }},
		{413, func(r *http.Request) {
			r.ContentLength = -1
			r.Body = io.NopCloser(strings.NewReader(strings.Repeat(" ", maxBody+1)))
		}},
		{400, func(r *http.Request) { r.Body = io.NopCloser(failedReader{}) }},
	} {
		r := post(sampleJSON)
		tc.change(r)
		w := send(a, r)
		if w.Code != tc.status || !json.Valid(w.Body.Bytes()) || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal(tc.status, w.Code, w.Body)
		}
	}
	if a.status().Completed != 0 {
		t.Fatal("rejected request entered the pool")
	}
	w := send(a, post(sampleJSON+strings.Repeat(" ", maxBody-len(sampleJSON))))
	if w.Code != 200 {
		t.Fatal("exact body limit", w.Code)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if w = send(a, post(sampleJSON).WithContext(ctx)); w.Code != 408 {
		t.Fatal(w.Code)
	}
	ctx, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	if w = send(a, post(sampleJSON).WithContext(ctx)); w.Code != 504 {
		t.Fatal(w.Code)
	}
}

type failedReader struct{}

func (failedReader) Read([]byte) (int, error) { return 0, errors.New("body read failed") }

func TestHTTPFailures(t *testing.T) {
	for _, src := range []string{`throw new Exception('private detail');`, `while(true){}`, `return ['secret'=>'private detail'];`} {
		program, err := php.Compile(src)
		if err != nil {
			t.Fatal(err)
		}
		p, err := pool.New(pricingConfig(program, 1, 0))
		if err != nil {
			t.Fatal(err)
		}
		w := send(&app{pricing: p}, post(sampleJSON))
		if w.Code != 500 || strings.TrimSpace(w.Body.String()) != `{"error":"pricing_failed"}` || p.Stats().Idle != 1 {
			t.Fatal(w.Code, w.Body)
		}
	}
}

func TestHTTPBusy(t *testing.T) {
	p, e := newPricing(1, 0)
	if e != nil {
		t.Fatal(e)
	}
	app := &app{pricing: p}
	input, _, e := sampleOrders[0].input()
	if e != nil {
		t.Fatal(e)
	}
	_, e = p.Run(context.Background(), input, func(php.Value) error {
		w := send(app, post(sampleJSON))
		if w.Code != 503 || w.Header().Get("Retry-After") != "1" {
			return fmt.Errorf("unexpected response %d", w.Code)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	if w := send(app, post(sampleJSON)); w.Code != 200 || p.Stats().Rejected != 1 {
		t.Fatal("did not recover", w.Code)
	}
}

func concurrentOrder(i, turn int) (order, string) {
	o := sampleOrders[(i+turn)%len(sampleOrders)]
	o.qty[0] = int64(1 + (i+turn)%maxQuantity)
	o.qty[1] = int64(1 + turn%maxQuantity)
	o.qty[2] = int64(1 + i%maxQuantity)
	return o, fmt.Sprintf(`{"items":{"H80":%d,"K75":%d,"M20":%d},"tier":%q,"delivery":%q}`, o.qty[2], o.qty[0], o.qty[1], o.tier, o.delivery)
}

func TestConcurrentHTTP(t *testing.T) {
	a := application(t)
	const clients, turns = 24, 64
	// Check 64 waves of concurrent requests with the real budgets. On one
	// P a tight loop of race-instrumented clients can starve a preempted
	// handler for its entire deadline. Test that separately under load.
	for turn := 0; turn < turns; turn++ {
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < clients; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				o, body := concurrentOrder(i, turn)
				<-start
				w := send(a, post(body))
				var got response
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Quote != expected(o) {
					t.Errorf("client %d turn %d: %d %s", i, turn, w.Code, w.Body)
				}
			}(i)
		}
		close(start)
		wg.Wait()
	}
	if s := a.status(); s.Completed != clients*turns || s.Idle != 4 || s.Failed+s.Rebuilt+s.Rejected+s.Canceled != 0 {
		t.Fatal(s)
	}
}

func TestHTTPTimeoutRecovery(t *testing.T) {
	program, err := php.CompileFile("pricing.php", ruleSource)
	if err != nil {
		t.Fatal(err)
	}
	cfg := pricingConfig(program, 1, 0)
	first := true
	exited := false
	cfg.Bind = func(vm *php.VM) error {
		if !first {
			return bindCatalog(vm)
		}
		first = false
		return vm.Bind("go_unit_price", func(ctx context.Context, sku string) int64 {
			<-ctx.Done()
			exited = true
			return unitPrice(sku)
		})
	}
	p, err := pool.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{pricing: p}
	w := send(a, post(sampleJSON))
	if !exited || w.Code != 504 || strings.TrimSpace(w.Body.String()) != `{"error":"deadline_exceeded"}` {
		t.Fatal(exited, w.Code, w.Body)
	}
	if s := a.status(); s.Failed != 1 || s.Idle != 1 || s.Rebuilt != 0 {
		t.Fatal(s)
	}
	w = send(a, post(sampleJSON))
	var got response
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Quote != expected(sampleOrders[0]) ||
		got.Pool.Rebuilt != 1 || got.Pool.Completed != 1 || got.VM.Slot != 1 {
		t.Fatal(w.Code, w.Body)
	}
}

func BenchmarkHTTPQuote(b *testing.B) {
	a, err := newApp(runtime.GOMAXPROCS(0), 32)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			w := send(a, post(sampleJSON))
			if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"total":73565`)) {
				b.Error(w.Code, w.Body)
				return
			}
		}
	})
}
