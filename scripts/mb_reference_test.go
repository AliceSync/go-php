//go:build phpref

package scripts_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"math/rand"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/internal/phpref"
)

func TestNativeMBString(t *testing.T) {
	encodings := []string{"UTF-8", "8bit", "ASCII", "ISO-8859-1", "Windows-1252", "UTF-16", "UTF-16LE", "UTF-16BE", "UTF-32", "UTF-32BE", "UTF-32LE", "UCS-2", "UCS-2LE", "UCS-2BE", "UCS-4", "UCS-4LE", "UCS-4BE", "GBK", "GB18030", "GB18030-2022", "GB2312", "BIG5", "SJIS", "SJIS-win", "CP932", "Shift_JIS"}
	rows := []string{"", "A你好🙂\x00🇨🇳", "e\u0301", "中文", "A\xed\xa0\x80B"}
	for _, size := range []int{29, 30, 31, 32, 33, 62, 63, 64, 127, 128, 129, 32765, 32766, 32767, 32768} {
		rows = append(rows, strings.Repeat("a", size)+"世界😀"+strings.Repeat("z", 33))
	}
	for i := range 256 {
		rows = append(rows, string([]byte{byte(i)}), string([]byte{byte(i), 0x80, 0x80, 0x81}), string([]byte{byte(i), 'A', 'B'}))
	}
	rng := rand.New(rand.NewSource(1432))
	for i := 0; i < 4096; i++ {
		b := make([]byte, i%81+1)
		if _, err := rng.Read(b); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, string(b))
	}
	// Include raw, untrusted-length vector blocks and clipped endings.
	for _, n := range []int{128, 129, 255, 256, 4095, 4096, 4097, 32767, 32768, 32769, 65536} {
		b := make([]byte, n)
		_, _ = rng.Read(b)
		rows = append(rows, string(b), strings.Repeat("程序a🙂\xf0\x80\x80\xff", n/12+1)[:n])
	}
	for _, unit := range []string{"😄", "\U0010ffff", "\U00010000", "\xf0\x9f\x82!", "茶😘"} {
		fill := strings.Repeat(unit, 32769/len(unit)+1)
		for _, size := range []int{255, 256, 257, 511, 512, 513, 32767, 32768, 32769} {
			rows = append(rows, fill[:size])
		}
	}
	input := make([]string, len(rows))
	for i, row := range rows {
		input[i] = hex.EncodeToString([]byte(row))
	}
	data, err := json.Marshal([][]string{encodings, input})
	if err != nil {
		t.Fatal(err)
	}
	results := phpref.RunMB(t, `
[$enc,$input]=json_decode(stream_get_contents(STDIN),true,8,JSON_THROW_ON_ERROR);
foreach($input as $i=>$h){
    $s=hex2bin($h); $out=[];
    foreach ($enc as $e) $out[]=mb_strlen($s,$e);
    $cuts=[];
    foreach (array_slice($enc,0,17) as $e) {
        $cuts[]=bin2hex(mb_substr($s,$i%41-20,$i%51-11,$e));
    }
    $cuts[]=bin2hex(mb_substr($s,intdiv(strlen($s),3),67,'UTF-8'));
    echo json_encode([$out,$cuts],JSON_THROW_ON_ERROR),"\n";
}`, nil, data)
	vm := php.New()
	for i, row := range rows {
		var out []int
		var cuts []string
		pair := [2]any{&out, &cuts}
		if err := results.Decode(&pair); err != nil {
			t.Fatal(err)
		}
		if len(out) != len(encodings) {
			t.Fatal(out)
		}
		for j, enc := range encodings {
			v, e := vm.Call(context.Background(), "mb_strlen", php.String(row), php.String(enc))
			if e != nil || v != php.Int(int64(out[j])) {
				t.Fatalf("row %d %.180x %s: got %v %v, PHP %d", i, row, enc, v, e, out[j])
			}
		}
		if len(cuts) != 18 {
			t.Fatal(i, len(cuts))
		}
		for j, text := range cuts {
			offset, length, enc := i%41-20, i%51-11, encodings[j]
			if j == 17 {
				offset, length, enc = len(row)/3, 67, "UTF-8"
			}
			v, e := vm.Call(context.Background(), "mb_substr", php.String(row), php.Int(int64(offset)), php.Int(int64(length)), php.String(enc))
			if e != nil || hex.EncodeToString([]byte(v.String())) != text {
				t.Fatalf("row %d %s substring %.180x start %d size %d: %.100x %v, PHP %.100s", i, enc, row, offset, length, v.String(), e, text)
			}
		}
	}
	t.Logf("%d lengths across %d encodings, %d substrings", len(rows)*len(encodings), len(encodings), 18*len(rows))
	t.Run("ranges", func(t *testing.T) { testMBRanges(t, encodings[:17]) })
	t.Run("byte-pairs", testMBPairs)
}

// Exhaust all two-byte strings. Exercise discontinuities in GB18030
// four-byte prefixes and UTF-16 surrogate classification independently.
func testMBPairs(t *testing.T) {
	encodings := []string{"UTF-8", "GBK", "GB18030", "GB18030-2022", "GB2312", "BIG5", "SJIS", "SJIS-win", "UTF-16"}
	data, err := json.Marshal(encodings)
	if err != nil {
		t.Fatal(err)
	}
	var want string
	err = phpref.RunMB(t, `
$enc=json_decode(stream_get_contents(STDIN),true,4,JSON_THROW_ON_ERROR);
$out='';
for($i=0;$i<65536;$i++){
    $pair=pack('n',$i);
    foreach($enc as $e) $out.=mb_strlen($pair,$e);
    $a=$pair[0];$b=$pair[1];
    $out.=mb_strlen($a.'0'.$b.'9','GB18030');
    $out.=mb_strlen($a.'9'.$b.'0','GB18030-2022');
    $out.=mb_strlen($a."\0".$b."\0",'UTF-16BE');
    $out.=mb_strlen("\0".$a."\0".$b,'UTF-16LE');
}
echo json_encode($out,JSON_THROW_ON_ERROR);
`, nil, data).Decode(&want)
	if err != nil {
		t.Fatal(err)
	}
	if len(want) != (len(encodings)+4)*65536 {
		t.Fatalf("lengths: %d", len(want))
	}
	vm := php.New()
	n := 0
	check := func(s, enc string) {
		v, err := vm.Call(context.Background(), "mb_strlen", php.String(s), php.String(enc))
		if err != nil || v != php.Int(int64(want[n]-'0')) {
			t.Fatalf("%s %x: got %v %v, PHP %c", enc, s, v, err, want[n])
		}
		n++
	}
	for i := range 65536 {
		a, b := byte(i>>8), byte(i)
		s := string([]byte{a, b})
		for _, enc := range encodings {
			check(s, enc)
		}
		check(string([]byte{a, '0', b, '9'}), "GB18030")
		check(string([]byte{a, '9', b, '0'}), "GB18030-2022")
		check(string([]byte{a, 0, b, 0}), "UTF-16BE")
		check(string([]byte{0, a, 0, b}), "UTF-16LE")
	}
	t.Logf("%d mb_strlen results, all 65536 byte pairs", n)
}

// Compare binary results directly. In particular UTF-16 may consume
// a BOM, while a positive fixed-width slice can include a partial unit.
func testMBRanges(t *testing.T, encodings []string) {
	samples := []string{
		"", "00", "1234", "123456", "01020304050607",
		"feff", "fffe", "feff0041d83dde00006266", "fffe41003dd800de620066",
		"d800dc00", "d800d800dc00", "dc00d800", "d800ff", "d800d8",
		"0000feff000000410001f6000000d8000000abcd34", "fffe000000d8000000dc0000",
	}
	spans := [][2]int64{
		{0, 0}, {0, 1}, {0, 5}, {0, -1}, {1, -2}, {1, 1}, {2, 3}, {-2, -1}, {-1, 1}, {-1, 12},
		{-123, 2}, {-2, math.MaxInt64}, {1, math.MaxInt64}, {math.MaxInt64, 1},
		{-math.MaxInt64, math.MaxInt64}, {0, -math.MaxInt64}, {math.MinInt64, 1}, {0, math.MinInt64},
	}
	data, e := json.Marshal([]any{encodings, samples, spans})
	if e != nil {
		t.Fatal(e)
	}
	results := phpref.RunMB(t, `
[$encodings,$samples,$spans]=json_decode(stream_get_contents(STDIN),true,8,JSON_THROW_ON_ERROR);
foreach($encodings as $enc)foreach($samples as $hex){
    $s=hex2bin($hex); $cuts=[];
    foreach($spans as [$from,$n]){
        try { $cuts[]=bin2hex(mb_substr($s,$from,$n,$enc)); }
        catch(Throwable $e){ $cuts[]=get_class($e); }
    }
    echo json_encode($cuts,JSON_THROW_ON_ERROR),"\n";
}`, nil, data)
	vm := php.New()
	for _, enc := range encodings {
		for _, h := range samples {
			raw, err := hex.DecodeString(h)
			if err != nil {
				t.Fatal(err)
			}
			var expected []string
			if err := results.Decode(&expected); err != nil || len(expected) != len(spans) {
				t.Fatal(err, len(expected))
			}
			for i, span := range spans {
				got, err := vm.Call(context.Background(), "mb_substr", php.String(string(raw)), php.Int(span[0]), php.Int(span[1]), php.String(enc))
				if expected[i] == "ValueError" && errors.Is(err, php.ErrorKind("ValueError")) {
					continue
				}
				if err != nil || got.Kind() != php.KindString || hex.EncodeToString([]byte(got.String())) != expected[i] {
					t.Fatalf("%s %s range %v: got %x %v, PHP %s", enc, h, span, got.String(), err, expected[i])
				}
			}
		}
	}
	t.Logf("%d ranges, including %d invalid limits", len(encodings)*len(samples)*len(spans), 2*len(encodings)*len(samples))
}
