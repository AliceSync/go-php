//go:build phpref

package php

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
	"unicode/utf8"

	"github.com/AliceSync/go-php/internal/phpref"
)

// Include context-dependent final sigma, combining marks, encodings with
// byte order marks, empty needles, negative offsets and damaged sequences.
func TestNativeBuiltinMBVectors(t *testing.T) {
	const harness = `
    function sample($enc,$s,$q){
        $out=[$enc,bin2hex($s),bin2hex($q),bin2hex(mb_strtolower($s,$enc)),bin2hex(mb_strtoupper($s,$enc))];
        foreach([0,1,-1,2,-3,99] as $offset){
            try{$i=mb_strpos($s,$q,$offset,$enc);$out[]=$i===false?'false':strval($i);}
            catch(Throwable $e){$out[]=get_class($e);}
        }
        echo json_encode($out,JSON_THROW_ON_ERROR),"\n";
    }
    foreach(['UTF-8','ASCII','8bit','ISO-8859-1','Windows-1252','UTF-16','UTF-16BE','UTF-16LE',
             'UTF-32','UTF-32BE','UTF-32LE','UCS-2','UCS-2LE','UCS-4','UCS-4LE'] as $enc){
        foreach(['','ABC','Straße','ὈΔΥΣΣΕΎΣ','ΟΣ','AΣ.B','AΣ:Σ','aΣ́','ΐ','İ','中📦éA','AæëŽ','ﬃΣ', "αΣ\u{200d}α", '€Šÿ','AΣ1Σ','AσΣΣ','ΣΣΣ','ǅΣ'] as $s){
            foreach(['A','','Σ'] as $q)sample($enc,mb_convert_encoding($s,$enc,'UTF-8'),mb_convert_encoding($q,$enc,'UTF-8'));
        }
    }
    foreach(["\xff\xfeA\0z\0","\xfe\xff\0A\0z","\0A\0\1"] as $s)sample("UTF-16",$s,"\0z");
    foreach(["\xff\xfe\0\0A\0\0\0z\0\0\0","\0\0\xfe\xff\0\0\0A\0\0\0z"] as $s)sample("UTF-32",$s,"\0\0\0z");
    // Leave room for a complete lead-byte step when probing damaged text.
    // Rejected truncated steps are checked in the Go-only boundary tests.
    foreach(["\x80A","\xE1A.B","\xc0\xafA","\xf7\x80\x80\x80A","\xf0\x9fA.B","\xe0\x80A","\xc3\xa9\xe1\x80A","\xed\xa0\x80A","\xff\xffA"] as $s)sample('UTF-8',$s,'A');
    for($i=0;$i<256;$i++){
        $input=chr($i).'xA..';
        sample('UTF-8',$input,'A');
        sample('UTF-8',$input,'');
    }
    foreach([["ASCII","\xff?A","\x80"],["ASCII","\xff?A","?"],["8bit","\xff?A","\x80"],
             ["UTF-16BE","\xd8\x00\0?\0A","\0?"],["UTF-16BE","\xd8\x00\0?\0A","\xd9\x00"],
             ["UTF-32BE","\0\x20\0\0"."\0\0\0?","\0\0\0?"],["UTF-32BE","\0\x20\0\0"."\0\0\0?","\0\x22\0\0"]]
             as [$enc,$s,$q])sample($enc,$s,$q);
    $all='';for($i=0;$i<=255;$i++)$all.=chr($i);
    foreach(['8bit','ASCII','Windows-1252','ISO-8859-1'] as $enc)sample($enc,$all,'A');
    echo '[]';`
	d := phpref.RunMB(t, harness, nil, nil)
	fromHex := func(s string) Value {
		p, e := hex.DecodeString(s)
		if e != nil {
			t.Fatal(e)
		}
		return String(string(p))
	}
	ctx := context.Background()
	vm := New()
	bad := map[string]int{}
	report := func(row []string, field, got, want string) {
		k := row[0] + " " + field
		if bad[k] < 2 {
			t.Errorf("%s %s / %s got %s, PHP %s", k, row[1], row[2], got, want)
		}
		bad[k]++
	}
	cases, malformed := 0, 0
	for {
		var row []string
		if e := d.Decode(&row); e != nil {
			t.Fatal(e)
		}
		if len(row) == 0 {
			break
		}
		cases++
		enc, s, q := String(row[0]), fromHex(row[1]), fromHex(row[2])
		for i, fn := range []string{"mb_strtolower", "mb_strtoupper"} {
			v, e := vm.Call(ctx, fn, s, enc)
			if e != nil {
				t.Fatal(e)
			}
			got := hex.EncodeToString([]byte(v.str()))
			if got != row[i+3] {
				report(row, fn, got, row[i+3])
			}
		}
		invalid := row[0] == "UTF-8" && !utf8.ValidString(s.str())
		if invalid {
			malformed++
		}
		for i, off := range []int64{0, 1, -1, 2, -3, 99} {
			v, e := vm.Call(ctx, "mb_strpos", s, q, Int(off), enc)
			got := v.String()
			if errors.Is(e, ErrorKind("ValueError")) {
				got = "ValueError"
			} else if e != nil {
				t.Fatal(e)
			} else if v == Bool(false) {
				got = "false"
			}
			if got != row[i+5] {
				report(row, fmt.Sprintf("strpos(%d)", off), got, row[i+5])
			}
		}
	}
	t.Logf("%d encoding vectors, %d damaged UTF-8 samples, mismatches %v", cases, malformed, bad)
}
