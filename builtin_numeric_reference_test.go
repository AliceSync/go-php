//go:build phpref

package php

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/AliceSync/go-php/internal/phpref"
)

// Send doubles as IEEE-754 bit patterns. Neither a JSON parser nor printf
// gets to change the tie, sign of zero or the adjacent representable values.
func TestNativeBuiltinNumericEdges(t *testing.T) {
	var rows [][3]any
	add := func(x float64, p, mode int) {
		rows = append(rows, [3]any{fmt.Sprintf("%016x", math.Float64bits(x)), p, mode})
	}
	for _, x := range []float64{math.Copysign(0, -1), 1.005, -0.005, -3.5, .49999999999999994, 2.675,
		999999999999999.5, 1e15, 1e16, 1<<53 - 1, 1 << 53, 1 << 63, 1e-25, -1e-19, 1e24, -1e183, 1e287, math.SmallestNonzeroFloat64, -math.MaxFloat64} {
		for _, p := range []int{-309, -308, -307, -119, -39, -24, -23, -22, -18, -16, -9, -3, -1, 0, 1, 2, 5, 10, 15, 16, 18, 21, 22, 23, 25, 88, 200, 307, 308, 309} {
			for mode := 1; mode <= 8; mode++ {
				add(x, p, mode)
			}
		}
	}
	// The short fixed-decimal path only handles integral scaled values
	// below 2^51. Test both neighbours and both signs at its boundary.
	for p := 0; p <= 10; p++ {
		for _, n := range []float64{0, 1, .5, 9.5, 99.5, 1000, 1 << 24, 1<<51 - 1, 1 << 51, 1<<51 + 1} {
			x := n / math.Pow10(p)
			for _, y := range []float64{math.Nextafter(x, math.Inf(-1)), x, math.Nextafter(x, math.Inf(1))} {
				add(y, p, 1)
				add(-y, p, 1)
			}
		}
	}
	rng := rand.New(rand.NewPCG(23456, 99112))
	for i := 0; i < 5200; i++ {
		x := math.Float64frombits(rng.Uint64())
		if math.IsNaN(x) || math.IsInf(x, 0) || x == 0 {
			continue
		}
		p := rng.IntN(621) - 310
		if i%2 == 0 {
			p = -int(math.Floor(math.Log10(math.Abs(x)))) + rng.IntN(20) - 3
		}
		add(x, p, 1+rng.IntN(8))
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	const harness = `
        foreach(json_decode(stream_get_contents(STDIN),true,32,JSON_THROW_ON_ERROR) as [$hex,$p,$mode]){
            $x=unpack('E',hex2bin($hex))[1];
            $r=round($x,$p,$mode);
            echo json_encode([bin2hex(pack('E',$r)),number_format($x,$p,'.',',')]),"\n";
        }`
	d := phpref.Run(t, harness, nil, data)
	vm := New()
	ctx := context.Background()
	mismatch := map[string]int{}
	for _, row := range rows {
		var ref [2]string
		if err := d.Decode(&ref); err != nil {
			t.Fatal(err)
		}
		bits, err := strconv.ParseUint(row[0].(string), 16, 64)
		if err != nil {
			t.Fatal(err)
		}
		v := Float(math.Float64frombits(bits))
		p, mode := Int(int64(row[1].(int))), Int(int64(row[2].(int)))
		got, e := vm.Call(ctx, "round", v, p, mode)
		if e != nil {
			t.Fatal(e)
		}
		if got.kind != KindFloat || fmt.Sprintf("%016x", math.Float64bits(got.Float())) != ref[0] {
			if mismatch["round"] < 8 {
				t.Errorf("round(%.17g,%d,%d) got %016x want %s", v.Float(), p.n, mode.n, math.Float64bits(got.Float()), ref[0])
			}
			mismatch["round"]++
		}
		formatted, e := vm.Call(ctx, "number_format", v, p, String("."), String(","))
		if e != nil {
			t.Fatal(e)
		}
		if formatted.kind != KindString || formatted.str() != ref[1] {
			if mismatch["number_format"] < 5 {
				t.Errorf("number_format(%.17g,%d) got %q want %q", v.Float(), p.n, formatted, ref[1])
			}
			mismatch["number_format"]++
		}
	}
	t.Logf("%d binary64 inputs, mismatches %v", len(rows), mismatch)
}

func TestNativeBuiltinIntegerFormatting(t *testing.T) {
	values := []int64{math.MinInt64, math.MinInt64 + 1, -9007199254740993, -999999999999999, -1050, -500, -49, -5, -1, 0, 1, 15, 50, 500, 1500, 10010010, 1<<53 - 1, 1 << 53, 1<<53 + 1, math.MaxInt64 - 1, math.MaxInt64}
	data, e := json.Marshal(values)
	if e != nil {
		t.Fatal(e)
	}
	const harness = `
        foreach (json_decode(stream_get_contents(STDIN),true,32,JSON_THROW_ON_ERROR) as $v){
            for($p=-23;$p<=30;$p++){
                echo json_encode(bin2hex(number_format($v,$p,"..","_"))),"\n";
            }
        }`
	d := phpref.Run(t, harness, nil, data)
	vm := New()
	mismatches := 0
	for _, n := range values {
		for p := -23; p <= 30; p++ {
			var ref string
			if err := d.Decode(&ref); err != nil {
				t.Fatal(err)
			}
			expected, err := hex.DecodeString(ref)
			if err != nil {
				t.Fatal(err)
			}
			got, e := vm.Call(context.Background(), "number_format", Int(n), Int(int64(p)), String(".."), String("_"))
			if e != nil || got != String(string(expected)) {
				if mismatches < 8 {
					t.Errorf("%d/%d got %q %v want %q", n, p, got, e, expected)
				}
				mismatches++
			}
		}
	}
	t.Logf("%d integer formats, %d mismatches", len(values)*54, mismatches)
}

// Exercise the shared formatter independently from the fixed-literal plan.
func TestNativeBuiltinFormatEdges(t *testing.T) {
	var formats, values []string
	for _, verb := range "scduoxXbeEfFgGhH" {
		for _, pattern := range []string{"%", "%+.0", "%.3", "%+013", "%-012", "%'x10", "%.53", "%1$-+015.4", "%.*"} {
			formats = append(formats, pattern+string(verb))
		}
	}
	for _, x := range []float64{math.Copysign(0, -1), 0, 1, -1, 1.5, -2.675, 0.00001, -0.0001, 1e6, 1e10, 1e14, 1e17, 1e23, 1e125, math.SmallestNonzeroFloat64, -math.MaxFloat64, math.NaN(), math.Inf(-1), math.Inf(1)} {
		values = append(values, fmt.Sprintf("%016x", math.Float64bits(x)))
	}
	data, e := json.Marshal([][]string{formats, values})
	if e != nil {
		t.Fatal(e)
	}
	const harness = `
	error_reporting(0);
	[$formats,$values]=json_decode(stream_get_contents(STDIN),true,32,JSON_THROW_ON_ERROR);
	foreach($formats as $format)foreach($values as $hex) {
		$v=unpack('E',hex2bin($hex))[1];
		try{$s=str_contains($format,"*")?sprintf($format,-1,$v):sprintf($format,$v);
			echo json_encode(["",bin2hex($s)]),"\n";
		}catch(Throwable $error){echo json_encode([get_class($error),""]),"\n";}
	}`
	d := phpref.Run(t, harness, nil, data)
	vm := New()
	mismatches := map[string]int{}
	for _, f := range formats {
		for _, hexValue := range values {
			var ref [2]string
			if e := d.Decode(&ref); e != nil {
				t.Fatal(e)
			}
			bits, err := strconv.ParseUint(hexValue, 16, 64)
			if err != nil {
				t.Fatal(err)
			}
			v := Float(math.Float64frombits(bits))
			args := []Value{String(f), v}
			if strings.Contains(f, "*") {
				args = []Value{String(f), Int(-1), v}
			}
			got, err := vm.Call(context.Background(), "sprintf", args...)
			want, e := hex.DecodeString(ref[1])
			if e != nil {
				t.Fatal(e)
			}
			if ref[0] != "" && errors.Is(err, ErrorKind(ref[0])) {
				continue
			}
			if err != nil || ref[0] != "" || got != String(string(want)) {
				if mismatches[f] < 2 {
					t.Errorf("sprintf(%q,%g) got %q/%v want %q/%s", f, v.Float(), got, err, want, ref[0])
				}
				mismatches[f]++
			}
		}
	}
	t.Logf("%d format cases, mismatches %v", len(formats)*len(values), mismatches)
}
