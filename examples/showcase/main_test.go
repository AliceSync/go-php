package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/AliceSync/go-php/examples/showcase/rules"
)

func TestCommand(t *testing.T) {
	for _, tc := range []struct {
		filter string
		list   bool
		count  int
	}{
		{"", true, 18}, {"", false, 18}, {"build", false, 3}, {"stream/gap", false, 1},
	} {
		var buf bytes.Buffer
		if err := run(&buf, tc.filter, tc.list, false); err != nil {
			t.Fatal(err)
		}
		text := buf.String()
		if tc.list {
			if strings.Count(text, "\n") != tc.count || !strings.Contains(text, "build/cycle") {
				t.Fatal(text)
			}
		} else if strings.Count(text, "  out  ") != tc.count || !strings.HasPrefix(text, tc.filter) {
			t.Fatal(text)
		}
	}
	var buf bytes.Buffer
	if err := run(&buf, "not/a/case", false, false); !errors.Is(err, rules.ErrUnknown) || buf.Len() != 0 {
		t.Fatal(err, buf.String())
	}
}

func TestCommandJSON(t *testing.T) {
	var out bytes.Buffer
	if err := run(&out, "", false, true); err != nil {
		t.Fatal(err)
	}
	if bytes.Count(out.Bytes(), []byte("\n")) != 18 {
		t.Fatal(out.String())
	}
	dec := json.NewDecoder(&out)
	seen := map[string]bool{}
	for i := 0; i < 18; i++ {
		var row record
		if err := dec.Decode(&row); err != nil || seen[row.ID] || row.ID == "" || row.Steps <= 0 || row.Depth <= 0 ||
			!json.Valid(row.Input) || !json.Valid(row.Output) {
			t.Fatal(row, err)
		}
		seen[row.ID] = true
	}
	if err := dec.Decode(new(record)); err != io.EOF {
		t.Fatal(err)
	}
}
