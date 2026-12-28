package main

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

const presets = "http://localhost/api/examples/"

func TestExamplePages(t *testing.T) {
	a := application(t)
	page := string(a.assets["/examples"].data)
	if strings.Contains(page, "ZgotmplZ") || !strings.Contains(page, `href="/examples" aria-current="page"`) {
		t.Fatal("unexpected examples page")
	}
	sources := map[string]string{a.examples.Entry.Name: a.examples.Entry.Code}
	total := 0
	for _, ex := range a.examples.Examples {
		for _, f := range ex.Files {
			sources[f.Name] = f.Code
		}
		for _, v := range ex.Variants {
			if strings.Count(page, `data-id="`+v.ID+`"`) != 1 {
				t.Fatal("missing or duplicate input", v.ID)
			}
			r := httptest.NewRequest(http.MethodPost, presets+v.ID, nil)
			r.Header.Set("Origin", "http://localhost")
			w := send(a, r)
			var got exampleResponse
			want, report, err := a.examples.Run(r.Context(), v.ID)
			if err != nil || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
				got.ID != v.ID || string(got.Result) != string(want) || got.VM.Slot == 0 ||
				got.VM.Steps != report.Stats.Steps || got.VM.PeakDepth != report.Stats.PeakDepth ||
				got.VM.MemoryCharged != report.Stats.MemoryCharged {
				t.Fatal(v.ID, w.Code, w.Body, err)
			}
			total++
		}
	}
	if total != 18 || a.status().Completed != 0 {
		t.Fatal(total, a.status())
	}
	for _, m := range regexp.MustCompile(`(?s)<code data-file="([^"]+)">(.*?)</code>`).FindAllStringSubmatch(page, -1) {
		if want, ok := sources[m[1]]; !ok || html.UnescapeString(m[2]) != want {
			t.Fatal("unexpected PHP source", m[1])
		}
		delete(sources, m[1])
	}
	if len(sources) != 0 {
		t.Fatal("missing PHP source")
	}
}

func TestExampleRequests(t *testing.T) {
	a := application(t)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "build/cycle", "", 405}, {"HEAD", "stream/gap", "", 405},
		{"POST", "build/missing", `{"target":"x"}`, 400}, {"POST", "ranking/ties", " ", 400},
		{"POST", "ranking/ties?", "", 404}, {"POST", "ranking/ties?x=1", "", 404}, {"POST", "ranking%2fties", "", 404},
		{"POST", "../state.php", "", 404}, {"POST", "state.php", "", 404},
		{"POST", "review/unknown/", "", 404}, {"POST", "", "", 404},
	} {
		r := httptest.NewRequest(tc.method, presets+tc.path, strings.NewReader(tc.body))
		if w := send(a, r); w.Code != tc.status || !json.Valid(w.Body.Bytes()) || strings.Contains(w.Body.String(), "<?php") {
			t.Fatal(tc, w.Code, w.Body)
		}
	}
	r := httptest.NewRequest(http.MethodPost, presets+"stock/rollback", nil)
	r.Header.Set("Origin", "https://example.invalid")
	if w := send(a, r); w.Code != 403 {
		t.Fatal(w.Code)
	}
	r.Header.Del("Origin")
	r.TransferEncoding = []string{"chunked"}
	if w := send(a, r); w.Code != 400 {
		t.Fatal(w.Code)
	}
	r.TransferEncoding = nil
	r.Header.Set("Content-Encoding", "identity")
	if w := send(a, r); w.Code != 400 {
		t.Fatal(w.Code)
	}
	r.Header.Del("Content-Encoding")
	ctx, cancel := context.WithCancel(r.Context())
	cancel()
	if w := send(a, r.WithContext(ctx)); w.Code != 408 {
		t.Fatal(w.Code)
	}
	if w := send(a, r); w.Code != 200 {
		t.Fatal(w.Code)
	}
}
