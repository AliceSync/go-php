//go:build phpref

package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/internal/phpref"
)

// The CLI loads the same reviewed file in a fresh process for each input.
// All VM requests share one pool, including those after decoding failures.
func TestNativeJSONPreview(t *testing.T) {
	const pinned = "a9f5b8d5753025c538a4afc3838cd97c0c78d955646731ded8bde2dcca1b9500"
	if fmt.Sprintf("%x", sha256.Sum256([]byte(rule))) != pinned {
		t.Fatal("review preview.php and its digest before running the PHP CLI")
	}
	const harness = `
$input=stream_get_contents(STDIN);
try {
    $result=require 'program.php';
    echo json_encode(['out'=>$result], JSON_THROW_ON_ERROR);
} catch(Throwable $e) {
    echo json_encode(['kind'=>get_class($e),'code'=>$e->getCode()], JSON_THROW_ON_ERROR);
}
`
	cases := []string{
		`{"id":-9223372036854775808,"body":"line\u2028break"}`,
		`{"body":"\ud800","id":0}`, `{"body":"x","id":true}`,
		`{"id":0,"body":"x","body":"abcdefghijkl"}`, `{"id":1,"body":"abcdefghijklm"}`,
		`{"id":-9223372036854775809,"body":"\u0000"}`,
		`{"body":"` + "\xff" + `","id":0}`,
		`{"body":}`, `[]`, `{}`, `{"id":null,"body":"x"}`, `{"id":"","body":"x"}`,
		`{"id":1,"body":[[[[[[[{}]]]]]]]}`, `{"id":1,"body":""}`,
		`{"id":"` + strings.Repeat("a", 41) + `","body":"x"}`,
		`{"id":1,"body":"` + strings.Repeat("a", 2049) + `"}`,
		// End with four successes. A discarded VM is rebuilt on the next
		// checkout of its slot, not at the time of the failure.
		`{"id":9223372036854775808,"body":"您的订单已发货📦，点击查看物流进度"}`,
		`{"id":"0001","body":"e\u0301\nx/😀"}`,
		`{"id":2,"body":"` + strings.Repeat("中文A📦", 512) + `"}`,
		`{"id":3,"body":"` + strings.Repeat(`\u4e2d\u6587A\ud83d\udce6`, 512) + `"}`,
	}
	p, err := build()
	if err != nil {
		t.Fatal(err)
	}
	var failures uint64
	for i, input := range cases {
		var want struct {
			Out, Kind string
			Code      int64
		}
		dec := phpref.RunMB(t, harness, []byte(rule), []byte(input))
		if err := dec.Decode(&want); err != nil || dec.Decode(new(any)) != io.EOF {
			t.Fatalf("PHP output for message %d: %v", i, err)
		}
		got, err := preview(context.Background(), p, input)
		if want.Kind == "" {
			if err != nil || got != want.Out || got == "" {
				t.Fatalf("message %d: got %q (%v), PHP %q", i, got, err, want.Out)
			}
			continue
		}
		failures++
		var ex *php.Error
		if got != "" || !errors.As(err, &ex) || ex.Kind != want.Kind || ex.Code != want.Code {
			t.Fatalf("message %d: got %q (%v), PHP %s %d", i, got, err, want.Kind, want.Code)
		}
	}
	s := p.Stats()
	if s.Failed != failures || s.Rebuilt != s.Failed || s.Idle != 4 || s.Completed+s.Failed != uint64(len(cases)) || s.Canceled+s.Rejected != 0 {
		t.Fatal(s)
	}
	t.Logf("PHP 8.5 and the VM pool agreed on %d previews (%d errors)", len(cases), failures)
}
