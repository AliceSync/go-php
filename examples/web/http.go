package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/examples/showcase/rules"
	"github.com/AliceSync/go-php/pool"
)

//go:embed ui/index.html ui/app.css ui/app.js ui/logo.svg ui/common.js
//go:embed ui/header.html ui/examples.html ui/examples.css ui/examples.js
//go:embed ui/keyboard.svg ui/mouse.svg ui/headphones.svg
var ui embed.FS

type asset struct {
	mime string
	data []byte
}

type app struct {
	pricing  *pool.Pool
	examples *rules.Suite
	assets   map[string]asset
}

func newApp(size, queue int) (*app, error) {
	p, err := newPricing(size, queue)
	if err != nil {
		return nil, err
	}
	t, err := template.New("index.html").Funcs(template.FuncMap{
		"money": func(cents int64) string { return fmt.Sprintf("%d.%02d", cents/100, cents%100) },
	}).ParseFS(ui, "ui/index.html", "ui/header.html")
	if err != nil {
		return nil, err
	}
	var page bytes.Buffer
	err = t.Execute(&page, struct {
		Products []product
		Rule     string
		Max      int
	}{catalog[:], ruleSource, maxQuantity})
	if err != nil {
		return nil, err
	}
	a := &app{pricing: p, assets: map[string]asset{"/": {"text/html; charset=utf-8", page.Bytes()}}}
	// Keep bindings, limits, waiters and counters separate from pricing.
	a.examples, err = rules.New(size, queue)
	if err != nil {
		return nil, err
	}
	x, err := template.ParseFS(ui, "ui/examples.html", "ui/header.html")
	if err != nil {
		return nil, err
	}
	var examples bytes.Buffer
	if err := x.Execute(&examples, a.examples); err != nil {
		return nil, err
	}
	a.assets["/examples"] = asset{"text/html; charset=utf-8", examples.Bytes()}
	for name, mime := range map[string]string{
		"examples.css": "text/css; charset=utf-8", "examples.js": "text/javascript; charset=utf-8",
		"common.js": "text/javascript; charset=utf-8",
		"app.css":   "text/css; charset=utf-8", "app.js": "text/javascript; charset=utf-8",
		"keyboard.svg": "image/svg+xml", "mouse.svg": "image/svg+xml", "headphones.svg": "image/svg+xml",
		"logo.svg": "image/svg+xml",
	} {
		b, err := ui.ReadFile("ui/" + name)
		if err != nil {
			return nil, err
		}
		a.assets["/"+name] = asset{mime, b}
	}
	return a, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func problem(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, struct {
		Error string `json:"error"`
	}{code})
}

func localRequest(r *http.Request) bool {
	host := r.Host
	if h, port, err := net.SplitHostPort(host); err == nil {
		if _, err = strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
		host = h
	}
	if host != "127.0.0.1" && host != "localhost" {
		return false
	}
	if site := r.Header.Values("Sec-Fetch-Site"); len(site) > 1 || len(site) == 1 && site[0] != "same-origin" && site[0] != "none" {
		return false
	}
	origins := r.Header.Values("Origin")
	return len(origins) == 0 || len(origins) == 1 && origins[0] == "http://"+r.Host
}

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	if !localRequest(r) {
		problem(w, 403, "forbidden")
		return
	}
	path := r.URL.Path
	if r.URL.RawQuery != "" || r.URL.RawPath != "" || r.URL.ForceQuery {
		problem(w, 404, "not_found")
		return
	}
	if id, ok := strings.CutPrefix(path, "/api/examples/"); ok {
		a.example(w, r, id)
		return
	}
	file, static := a.assets[path]
	if !static && path != "/api/quote" && path != "/api/pool" && path != "/healthz" {
		problem(w, 404, "not_found")
		return
	}
	if path == "/api/quote" {
		if r.Method != http.MethodPost {
			h.Set("Allow", "POST")
			problem(w, 405, "method_not_allowed")
			return
		}
		a.price(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		problem(w, 405, "method_not_allowed")
		return
	}
	switch path {
	case "/healthz":
		h.Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	case "/api/pool":
		writeJSON(w, 200, a.status())
	default:
		h.Set("Content-Type", file.mime)
		_, _ = w.Write(file.data)
	}
}

type poolStatus struct {
	Size       int    `json:"size"`
	Idle       int    `json:"idle"`
	Waiting    int    `json:"waiting"`
	MaxWaiting int    `json:"max_waiting"`
	Completed  uint64 `json:"completed"`
	Failed     uint64 `json:"failed"`
	Rejected   uint64 `json:"rejected"`
	Canceled   uint64 `json:"canceled"`
	Rebuilt    uint64 `json:"rebuilt"`
}

func (a *app) status() poolStatus {
	s := a.pricing.Stats()
	return poolStatus{s.Size, s.Idle, s.Waiting, s.MaxWaiting, s.Completed, s.Failed, s.Rejected, s.Canceled, s.Rebuilt}
}

type response struct {
	Quote quote      `json:"quote"`
	VM    execution  `json:"vm"`
	Pool  poolStatus `json:"pool"`
}
type execution struct {
	Slot          int   `json:"slot"`
	WaitNS        int64 `json:"wait_ns"`
	ExecutionNS   int64 `json:"execution_ns"`
	Steps         int64 `json:"steps"`
	PeakDepth     int   `json:"peak_depth"`
	MemoryCharged int64 `json:"memory_charged"`
}

func (a *app) price(w http.ResponseWriter, r *http.Request) {
	if !acceptsJSON(r.Header) {
		problem(w, 415, "expected_json")
		return
	}
	if r.ContentLength > maxBody {
		problem(w, 413, "body_too_large")
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxBody)
	defer body.Close()
	b, err := io.ReadAll(body)
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			problem(w, 413, "body_too_large")
		} else {
			problem(w, 400, "invalid_body")
		}
		return
	}
	o, err := decodeOrder(b)
	if err != nil {
		problem(w, 400, "invalid_order")
		return
	}
	// The HTTP read timeout is separate. This deadline covers admission
	// and execution. No goroutine continues using a VM after a response.
	ctx, cancel := context.WithTimeout(r.Context(), 250*time.Millisecond)
	defer cancel()
	q, report, err := calculate(ctx, a.pricing, o)
	if err != nil {
		executionFailure(w, "pricing", report, err)
		return
	}
	writeJSON(w, 200, response{Quote: q, VM: metrics(report), Pool: a.status()})
}

// Only a preset ID crosses the HTTP boundary. No path, body, script or
// module name supplied by a client reaches the interpreter.
func (a *app) example(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		problem(w, 405, "method_not_allowed")
		return
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || len(r.Header.Values("Content-Encoding")) != 0 {
		problem(w, 400, "unexpected_body")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 250*time.Millisecond)
	defer cancel()
	result, report, err := a.examples.Run(ctx, id)
	if err != nil {
		executionFailure(w, "example", report, err)
		return
	}
	writeJSON(w, 200, exampleResponse{id, result, metrics(report)})
}

type exampleResponse struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result"`
	VM     execution       `json:"vm"`
}

func metrics(r pool.Report) execution {
	return execution{
		Slot: r.Slot, WaitNS: r.Wait.Nanoseconds(), ExecutionNS: r.Execution.Nanoseconds(),
		Steps: r.Stats.Steps, PeakDepth: r.Stats.PeakDepth, MemoryCharged: r.Stats.MemoryCharged,
	}
}

func executionFailure(w http.ResponseWriter, operation string, report pool.Report, err error) {
	switch {
	case errors.Is(err, rules.ErrUnknown):
		problem(w, 404, "not_found")
	case errors.Is(err, errOrder):
		problem(w, 400, "invalid_order")
	case errors.Is(err, pool.ErrFull):
		w.Header().Set("Retry-After", "1")
		problem(w, 503, "pool_full")
	case errors.Is(err, context.DeadlineExceeded):
		problem(w, 504, "deadline_exceeded")
	case errors.Is(err, context.Canceled):
		problem(w, 408, "canceled")
	default:
		// Never log the request, exception text or callback panic payload.
		kind := "execution"
		if errors.Is(err, php.ErrLimit) {
			kind = "limit"
		}
		if errors.Is(err, errResult) {
			kind = "contract"
		}
		slog.Error(operation+" failed", "category", kind, "slot", report.Slot, "steps", report.Stats.Steps)
		problem(w, 500, operation+"_failed")
	}
}
