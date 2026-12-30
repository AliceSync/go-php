//go:build phpref

package php

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/AliceSync/go-php/internal/phpref"
)

// The fixtures and file names are supplied entirely by reviewed test code.
// Each file gets a separate local scope. No function or class is redeclared.
func TestNativeBuiltins(t *testing.T) {
	files := map[string][]byte{}
	for i, c := range builtinCases {
		name := fmt.Sprintf("case%c%c.php", 'a'+i/26, 'a'+i%26)
		files[name] = []byte("<?php " + c.source)
	}
	const harness = `
 error_reporting(0);
 $run=static function($file){return require $file;};
 foreach(glob('case*.php') as $file) {
  try { $result=$run($file);$status=$result===true?'':'unexpected result'; }
  catch(Throwable $e){$status=get_class($e);}
  echo json_encode($status),"\n";
 }`
	d := phpref.RunFiles(t, harness, files, nil)
	for _, tc := range builtinCases {
		var status string
		if e := d.Decode(&status); e != nil {
			t.Fatalf("%s: %v", tc.name, e)
		}
		if status != tc.throws {
			t.Errorf("%s got %q want %q", tc.name, status, tc.throws)
		}
	}
	t.Logf("%d PHP 8.5 builtin cases", len(files))
}

// Ask mbstring for exceptions only. Compare unchanged scalars as well, so
// a toolchain Unicode update cannot silently introduce a one-sided change.
func TestNativeBuiltinUnicode(t *testing.T) {
	const harness = `
 for($i=0;$i<=0x10ffff;$i++){
  if($i>=0xd800 && $i<=0xdfff)continue;
  $s=mb_chr($i,'UTF-8');
  $l=mb_strtolower($s,'UTF-8');
  $u=mb_strtoupper($s,'UTF-8');
  if($l!==$s||$u!==$s)echo json_encode([$i,$l,$u],JSON_UNESCAPED_UNICODE),"\n";
 }
 echo "[-1,\"\",\"\"]\n";`
	d := phpref.RunMB(t, harness, nil, nil)
	type pair struct{ l, u string }
	cases := map[rune]pair{}
	for {
		var i int
		var l, u string
		x := [3]any{&i, &l, &u}
		if err := d.Decode(&x); err != nil {
			t.Fatal(err)
		}
		if i < 0 {
			break
		}
		cases[rune(i)] = pair{l, u}
	}
	r := &run{vm: New(), memory: 1 << 30, steps: 1 << 30, ctx: context.Background()}
	n := 0
	for cp := rune(0); cp <= utf8.MaxRune; cp++ {
		if !utf8.ValidRune(cp) {
			continue
		}
		s := string(cp)
		expected, ok := cases[cp]
		if !ok {
			expected = pair{s, s}
		}
		if r.utf8Case(Null(), s, false).str() != expected.l || r.utf8Case(Null(), s, true).str() != expected.u {
			t.Fatalf("mismatch for %U", cp)
		}
		n++
	}
	t.Logf("%d Unicode scalars, %d changed", n, len(cases))
}

func TestNativeBuiltinsNumbers(t *testing.T) {
	var rows []any
	var inputs []float64
	for i := -280; i <= 280; i++ {
		f := float64(10*i+5) / 1000
		inputs = append(inputs, f, math.Nextafter(f, math.Inf(-1)), math.Nextafter(f, math.Inf(1)))
	}
	inputs = append(inputs, 0, -1.5, 9.99999, 1e-18, 1e27, 1e-200, 1.23456789123456789, 9007199254740991)
	for i, v := range inputs {
		for mode := 1; mode <= 8; mode++ {
			p := 2
			if i%9 == 0 {
				p = i%17 - 9
			}
			rows = append(rows, []any{v, p, mode})
		}
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	const harness = `
 $in=json_decode(stream_get_contents(STDIN),true,512,JSON_THROW_ON_ERROR);
 foreach($in as [$v,$p,$mode]){
  echo json_encode([round((float)$v,$p,$mode),number_format((float)$v,$p)],JSON_THROW_ON_ERROR),"\n";
 }`
	d := phpref.Run(t, harness, nil, data)
	vm := New()
	failed := 0
	for _, entry := range rows {
		a := entry.([]any)
		v, p, mode := a[0].(float64), int64(a[1].(int)), int64(a[2].(int))
		var want float64
		var formatted string
		x := [2]any{&want, &formatted}
		if e := d.Decode(&x); e != nil {
			t.Fatal(e)
		}
		got, e := vm.Call(context.Background(), "round", Float(v), Int(p), Int(mode))
		s, err := vm.Call(context.Background(), "number_format", Float(v), Int(p))
		if err != nil || e != nil || got.kind != KindFloat || got.Float() != want || s.String() != formatted {
			if failed < 6 {
				t.Errorf("round(%v, %d, %d): %v %v %q %v want %v %q", v, p, mode, got, e, s, err, want, formatted)
			}
			failed++
		}
	}
	t.Logf("round/number_format: %d samples, %d mismatches", len(rows), failed)
}

func TestNativeBuiltinsFormats(t *testing.T) {
	formats := []string{"%d", "%s", "%-06d", "%+05d", "%u", "%o", "%X", "%b", "%c", "%.2f", "%+06.2f", "%.2e", "%g", "%G", "%h", "%H", "%F", "%04s", "%.2s", "%.0d", "%05.3d", "%.f", "%10.3g", "%05.3s", "%'.7s", "%-8.3f"}
	values := []float64{-12.345, 0, 12, 42.25, 1e-8, 1e6, 987654.321, 1.00005}
	data, e := json.Marshal([]any{formats, values})
	if e != nil {
		t.Fatal(e)
	}
	const harness = `
 [$formats,$numbers]=json_decode(stream_get_contents(STDIN),true,512,JSON_THROW_ON_ERROR);
 foreach($formats as $f)foreach($numbers as $n)echo json_encode(bin2hex(sprintf($f,(float)$n))),"\n";`
	d := phpref.Run(t, harness, nil, data)
	vm := New()
	for _, f := range formats {
		for _, v := range values {
			var raw string
			if e := d.Decode(&raw); e != nil {
				t.Fatal(e)
			}
			want, e := hex.DecodeString(raw)
			if e != nil {
				t.Fatal(e)
			}
			got, e := vm.Call(context.Background(), "sprintf", String(f), Float(v))
			if e != nil || got.Kind() != KindString || strings.Compare(got.str(), string(want)) != 0 {
				t.Errorf("%q/%v: %q %v want %q", f, v, got, e, want)
			}
		}
	}
	t.Logf("%d formatted values", len(formats)*len(values))
}

// Check the dispatch table independently of the documentation. Variadic
// parameter names are not legal named positions for PHP internal functions.
func TestNativeBuiltinBindings(t *testing.T)   { checkNativeBindings(t, false) }
func TestNativeBuiltinBindingsMB(t *testing.T) { checkNativeBindings(t, true) }

func checkNativeBindings(t *testing.T, mb bool) {
	t.Helper()
	var names []string
	for _, name := range BuiltinNames() {
		if strings.HasPrefix(name, "mb_") == mb {
			names = append(names, name)
		}
	}
	data, err := json.Marshal(names)
	if err != nil {
		t.Fatal(err)
	}
	run := phpref.Run
	if mb {
		run = phpref.RunMB
	}
	const harness = `
        foreach(json_decode(stream_get_contents(STDIN),true,32,JSON_THROW_ON_ERROR) as $name) {
          $f=new ReflectionFunction($name);
          $params=[];
          foreach ($f->getParameters() as $p) if (!$p->isVariadic()) $params[]=$p->getName();
          echo json_encode([$params,$f->getNumberOfRequiredParameters(),$f->isVariadic()]),"\n";
        }`
	d := run(t, harness, nil, data)
	for _, name := range names {
		var params []string
		var required int
		var variadic bool
		decoded := [3]any{&params, &required, &variadic}
		if err := d.Decode(&decoded); err != nil {
			t.Fatal(err)
		}
		got, ok := builtinSignatures[name]
		if !ok || !slices.Equal(params, got.names) || got.required != required || got.variadic != variadic {
			t.Errorf("%s dispatch=%+v PHP names=%v required=%d variadic=%v", name, got, params, required, variadic)
		}
	}
	t.Logf("%d dispatch signatures", len(names))
}
