package main

import (
	"context"
	"runtime"
	"strings"
	"testing"
)

type previewBenchmark struct{ name, body, tail string }

func previewBenchmarks() []previewBenchmark {
	const long = `,"length":2048,"preview":"中文A📦中文A📦中文A📦","truncated":true}`
	return []previewBenchmark{
		{"short", "您的订单已发货📦，点击查看物流进度", `,"length":17,"preview":"您的订单已发货📦，点击查","truncated":true}`},
		{"mixed", strings.Repeat("中文A📦", 512), long},
		{"escaped", strings.Repeat(`\u4e2d\u6587A\ud83d\udce6`, 512), long},
	}
}

func (tc previewBenchmark) requests() ([4]string, [4]string) {
	var inputs, outputs [4]string
	for i, id := range [...]string{"0", "41", "987654321", "9223372036854775808"} {
		inputs[i] = `{"id":` + id + `,"body":"` + tc.body + `"}`
		outputs[i] = `{"id":"` + id + `"` + tc.tail
	}
	return inputs, outputs
}

// Time the complete Go -> pool -> PHP -> Go path, including slot reset and
// comparison with an independently specified answer. No HTTP or compilation.
func BenchmarkPreview(b *testing.B) {
	if runtime.GOMAXPROCS(0) > 20 {
		b.Skip("use -cpu=1,4,8,14 to stay within the example's four slots and 16 waiters")
	}
	for _, tc := range previewBenchmarks() {
		b.Run(tc.name, func(b *testing.B) {
			p, err := build()
			if err != nil {
				b.Fatal(err)
			}
			ctx := context.Background()
			inputs, outputs := tc.requests()
			for i := range inputs {
				if got, err := preview(ctx, p, inputs[i]); got != outputs[i] || err != nil {
					b.Fatalf("preflight %d: %q, %v", i, got, err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				i := 0
				for pb.Next() {
					if got, err := preview(ctx, p, inputs[i]); err != nil || got != outputs[i] {
						b.Errorf("message %d: %q, %v", i, got, err)
						return
					}
					i = (i + 1) & 3
				}
			})
			b.StopTimer()
			if s := p.Stats(); s.Completed != uint64(b.N)+4 || s.Idle != 4 || s.Waiting != 0 ||
				s.Failed+s.Canceled+s.Rejected+s.Rebuilt != 0 {
				b.Fatalf("unbalanced pool: %+v", s)
			}
		})
	}
}
