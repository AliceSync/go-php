package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestPreview(t *testing.T) {
	p, e := build()
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	for _, tc := range []struct{ in, want string }{
		{`{"id":9223372036854775808,"body":"您的订单已发货📦，点击查看物流进度"}`, `{"id":"9223372036854775808","length":17,"preview":"您的订单已发货📦，点击查","truncated":true}`},
		{`{"id":"0001","body":"e\u0301\nx/😀"}`, `{"id":"0001","length":6,"preview":"é\nx/😀","truncated":false}`},
		{`{"id":0,"body":"hello","secret":"omit"}`, `{"id":"0","length":5,"preview":"hello","truncated":false}`},
	} {
		out, e := preview(ctx, p, tc.in)
		if e != nil || out != tc.want {
			t.Errorf("got %s (%v), want %s", out, e, tc.want)
		}
	}
	for _, tc := range []struct {
		in, kind string
		code     int64
	}{
		{`{"id":2,"body":}`, "JsonException", 4},
		{`{"id":1,"body":"` + "\xff" + `"}`, "JsonException", 5},
		{`{"id":1,"body":[[[[[[[{}]]]]]]]}`, "JsonException", 1},
		{`[]`, "InvalidArgumentException", 1001},
		{`{"id":1.5,"body":"hello"}`, "InvalidArgumentException", 1001},
		{`{"id":1,"body":""}`, "InvalidArgumentException", 1002},
		{`{"id":1,"body":"` + strings.Repeat("a", 2049) + `"}`, "InvalidArgumentException", 1002},
	} {
		out, e := preview(ctx, p, tc.in)
		var ex *php.Error
		if out != "" || !errors.As(e, &ex) || ex.Kind != tc.kind || ex.Code != tc.code {
			t.Errorf("%.60s: %q %v", tc.in, out, e)
		}
	}
	if _, e := preview(ctx, p, strings.Repeat("a", 16385)); !errors.Is(e, errTooLarge) {
		t.Fatal(e)
	}
}

func TestConcurrentPreviews(t *testing.T) {
	p, e := build()
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for id := range 12 {
		wg.Go(func() {
			for j := range 100 {
				n := 100*id + j
				in := fmt.Sprintf(`{"body":"快递📦","id":%d}`, n)
				want := fmt.Sprintf(`{"id":"%d","length":3,"preview":"快递📦","truncated":false}`, n)
				got, e := preview(context.Background(), p, in)
				if e != nil || got != want {
					t.Errorf("request %d: %q %v", n, got, e)
					return
				}
			}
		})
	}
	wg.Wait()
	if s := p.Stats(); s.Idle != 4 || s.Completed != 1200 || s.Failed+s.Rebuilt != 0 {
		t.Fatal(s)
	}
}
