//go:build phpref

package scripts_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/internal/phpref"
)

// Match byte offsets, binary-safe results, false vs zero and argument
// errors independently of both JSON implementations in the interpreter.
func TestNativeStrings(t *testing.T) {
	rng := rand.New(rand.NewSource(104091))
	var data [][4]any
	add := func(s, needle string, start, length int64) {
		data = append(data, [4]any{hex.EncodeToString([]byte(s)), hex.EncodeToString([]byte(needle)), start, length})
	}
	for _, s := range []string{"", "abc", "中短语🙂", "a\x00b\x80\xff", "aAßÉ", "0"} {
		for _, start := range []int64{math.MinInt64, -10, -1, 0, 1, 4, 10, math.MaxInt64} {
			for _, n := range []int64{math.MinInt64, -4, -1, 0, 1, math.MaxInt64} {
				add(s, "", start, n)
				add(s, s, start, n)
			}
		}
	}
	for _, n := range []int{31, 32, 33, 127, 128, 129, 1023, 1024, 1536, 4095, 4096, 4097, 32767, 32768, 32769, 65536} {
		s := strings.Repeat("生活/AbC\xff", n)[:n]
		add(s, s[n-5:], 5, -5)
	}
	for i := range 4096 {
		b := make([]byte, i%157)
		_, _ = rng.Read(b)
		s := string(b)
		lo := rng.Intn(len(b) + 1)
		hi := lo + rng.Intn(len(b)+1-lo)
		needle := s[lo:hi]
		if i%3 == 0 {
			needle += "\xff"
		}
		start := rng.Intn(2*len(b)+9) - len(b) - 4
		length := rng.Intn(2*len(b)+9) - len(b) - 4
		add(s, needle, int64(start), int64(length))
	}
	raw, e := json.Marshal(data)
	if e != nil {
		t.Fatal(e)
	}
	output := phpref.Run(t, `
foreach (json_decode(stream_get_contents(STDIN),true,8,JSON_THROW_ON_ERROR) as [$row,$p,$off,$size]) {
    $s=hex2bin($row); $needle=hex2bin($p);
    try {$pos=strpos($s,$needle,$off);} catch (Throwable $e) {$pos=get_class($e);}
    echo json_encode([strlen($s), bin2hex(substr($s,$off,$size)), $pos,
        str_contains($s,$needle), str_starts_with($s,$needle), str_ends_with($s,$needle),
        bin2hex(strtolower($s)),bin2hex(strtoupper($s))], JSON_THROW_ON_ERROR), "\n";
}
`, nil, raw)
	vm := php.New()
	for i, row := range data {
		var expected json.RawMessage
		if err := output.Decode(&expected); err != nil {
			t.Fatal(i, err)
		}
		dec := func(encoded any) php.Value { s, _ := hex.DecodeString(encoded.(string)); return php.String(string(s)) }
		s, needle := dec(row[0]), dec(row[1])
		start, length := php.Int(row[2].(int64)), php.Int(row[3].(int64))
		call := func(fn string, args ...php.Value) any {
			v, err := vm.Call(context.Background(), fn, args...)
			if err != nil {
				if errors.Is(err, php.ErrorKind("ValueError")) {
					return "ValueError"
				}
				t.Fatal(fn, i, err)
			}
			switch v.Kind() {
			case php.KindString:
				return hex.EncodeToString([]byte(v.String()))
			case php.KindBool:
				return v.Bool()
			case php.KindInt:
				return v.Int()
			default:
				t.Fatal(i, fn, v.Kind())
				return nil
			}
		}
		got, _ := json.Marshal([]any{call("strlen", s), call("substr", s, start, length), call("strpos", s, needle, start),
			call("str_contains", s, needle), call("str_starts_with", s, needle), call("str_ends_with", s, needle),
			call("strtolower", s), call("strtoupper", s)})
		if string(got) != string(expected) {
			t.Fatalf("row %d got %.180s, PHP %.180s", i, got, expected)
		}
	}
	t.Logf("%d inputs, %d byte-string results", len(data), 8*len(data))

	// Both runtimes execute only these fixed snippets, without interpolating
	// test input. Suppress PHP's deprecation notices for weak null coercion.
	const body = `
class PrintableWord {public function __toString(): string {return "WoRD";}}
function Word(){}
$out=[];
foreach(["WORD","\\word","\\\\word","Word ","word\0x","Json_Encode","\\JSON_VALIDATE","PrintableWord::__toString",""] as $name) {
    $out[]=function_exists(function:$name);
}
foreach ([false,true,0,2.5,127,"0","abc",null,[],new PrintableWord] as $v) {
    try {$out[]=function_exists(function:$v);} catch(Throwable $e){$out[]=get_class($e);}
    try {$out[]=strlen(string:$v);} catch(Throwable $e){$out[]=get_class($e);}
    try {$out[]=strtoupper($v);} catch(Throwable $e){$out[]=get_class($e);}
    try {$out[]=substr(length:2,offset:$v,string:"abcdef");} catch(Throwable $e){$out[]=get_class($e);}
    try {$out[]=strpos(needle:$v,haystack:"abc");} catch(Throwable $e){$out[]=get_class($e);}
}
return $out;`
	for _, strict := range []int{0, 1} {
		script := "<?php declare(strict_types=" + strconv.Itoa(strict) + ");" + body
		dec := phpref.Run(t, `error_reporting(E_ERROR);echo json_encode(require 'program.php',JSON_THROW_ON_ERROR);`, []byte(script), nil)
		var expected json.RawMessage
		if err := dec.Decode(&expected); err != nil {
			t.Fatal(err)
		}
		for _, optimized := range []bool{false, true} {
			vm := php.New(php.WithOptimizations(optimized))
			v, err := vm.Eval(context.Background(), script)
			if err != nil {
				t.Fatal(err)
			}
			got, err := vm.Call(context.Background(), "json_encode", v)
			if err != nil || got != php.String(string(expected)) {
				t.Fatalf("strict=%d optimized=%v: got %s (%v), PHP %s", strict, optimized, got.String(), err, expected)
			}
		}
	}
}
