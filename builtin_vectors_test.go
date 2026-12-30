//go:build phpref

package php

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/AliceSync/go-php/internal/phpref"
)

// PHP receives only JSON data. The same reviewed function is compiled once
// in each engine. Comparing serialized results preserves key order, nulls,
// and integer vs floating-point results.
const arrayVectorSource = `<?php
function check_vector($input) {
    [$keys,$vals,$offset,$len,$strict,$v,$other]=json_decode($input,true,512,JSON_THROW_ON_ERROR);
    $a=[];$rows=[];
    foreach($keys as $i=>$key) {
        $a[$key]=$vals[$i];
        $rows[]=['key'=>$key,'value'=>$vals[$i]];
    }
    $out=[
        array_key_first($a),array_key_last($a),array_keys($a,$v,$strict),array_values($a),
        array_search($v,$a,$strict),array_slice($a,$offset,$len,$strict),
        array_reverse($a,$strict),array_merge($a,$other,$a),array_chunk($a,3,$strict),
        array_column($rows,'value','key'),array_combine($keys,$vals),array_flip($a),
        array_unique($a),array_unique($a,SORT_NUMERIC),array_unique($a,SORT_STRING|SORT_FLAG_CASE),
        array_diff($a,$other,[1,null]),array_intersect($a,$other,[false,'1','x','02']),
        array_sum($a),array_filter($a),array_map(null,$a,$other),count($rows,COUNT_RECURSIVE),
        array_filter($a,static fn($k)=>is_int($k),ARRAY_FILTER_USE_KEY),
        array_map(static fn($x)=>is_scalar($x),$a),array_reduce($a,static fn($p,$x)=>$p+(int)is_bool($x),0),
        array_unique($a,SORT_REGULAR),array_unique($a,SORT_NATURAL|SORT_FLAG_CASE),
        $a?min($a):null,$a?max($a):null,array_unique($a,SORT_LOCALE_STRING)
    ];
    return json_encode($out,JSON_THROW_ON_ERROR|JSON_PRESERVE_ZERO_FRACTION);
}`

const textVectorSource = `<?php
function check_vector($input) {
    [$s,$a,$b,$sep,$mask,$n,$base]=json_decode($input,true,512,JSON_THROW_ON_ERROR);
    $out=[trim($s,$mask),ltrim($s,$mask),rtrim($s,$mask),trim($s),explode($sep,$s,$n),
          implode($a,explode($b,$s)),str_replace([$a,$b],['','_'],[$s,$a,$b],$count),$count,
          str_replace($b,$a,$s,$total),$total,intval($s,$base), intval($a,$base)];
    return json_encode($out,JSON_THROW_ON_ERROR);
}`

func checkBuiltinVectors(t *testing.T, src string, vectors [][]any) {
	t.Helper()
	data, err := json.Marshal(vectors)
	if err != nil {
		t.Fatal(err)
	}
	const harness = `
        error_reporting(0);
        require 'program.php';
        foreach(json_decode(stream_get_contents(STDIN),true,512,JSON_THROW_ON_ERROR) as $x){
            echo json_encode(check_vector(json_encode($x,JSON_THROW_ON_ERROR|JSON_PRESERVE_ZERO_FRACTION)),JSON_THROW_ON_ERROR),"\n";
        }`
	d := phpref.Run(t, harness, []byte(src), data)
	p, err := CompileFile("program.php", src)
	if err != nil {
		t.Fatal(err)
	}
	data, err = p.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	p, err = LoadProgram(data)
	if err != nil {
		t.Fatal(err)
	}
	vm := New()
	if _, err = vm.Run(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	bad := map[int]int{}
	for i, vec := range vectors {
		var want string
		if err := d.Decode(&want); err != nil {
			t.Fatalf("vector %d: %v", i, err)
		}
		row, err := json.Marshal(vec)
		if err != nil {
			t.Fatal(err)
		}
		got, err := vm.Call(context.Background(), "check_vector", String(string(row)))
		if err != nil {
			t.Fatalf("%d: %s %v", i, row, err)
		}
		if got.String() != want {
			var a, b []json.RawMessage
			if json.Unmarshal([]byte(got.str()), &a) != nil || json.Unmarshal([]byte(want), &b) != nil || len(a) != len(b) {
				t.Fatalf("invalid response for %s", row)
			}
			for j := range a {
				if string(a[j]) != string(b[j]) {
					if bad[j] == 0 {
						t.Errorf("vector %d field %d input %s: got %s, PHP %s", i, j, row, a[j], b[j])
					}
					bad[j]++
				}
			}
		}
	}
	t.Logf("%d vectors, mismatches by field %v", len(vectors), bad)
}

func TestNativeBuiltinArrayVectors(t *testing.T) {
	rng := rand.New(rand.NewPCG(901, 14))
	keys := []any{0, -1, 4, 2, 3, -5, "7", "-2", "01", "+1", "sku", "α", "", "1e2", "9223372036854775808", " B"}
	values := []any{false, true, nil, 1, 0, -1, 2, 1.25, -3.75, "2", "02", " 1", "0", "-1", "1X", "", "x", "X", "abc", "α"}
	choose := func(from []any, n int) []any {
		v := make([]any, n)
		for i := range v {
			v[i] = from[rng.IntN(len(from))]
		}
		return v
	}
	var samples [][]any
	for i := 0; i < 640; i++ {
		n := rng.IntN(25)
		off, l := rng.IntN(31)-15, rng.IntN(31)-15
		samples = append(samples, []any{choose(keys, n), choose(values, n), off, l, i%2 == 0, values[rng.IntN(len(values))], choose(values, rng.IntN(12))})
	}
	// Also force the partition path beyond the small insertion-sort limit.
	for i := 0; i < 96; i++ {
		n := 17 + rng.IntN(104)
		many := make([]any, n)
		for j := range many {
			many[j] = j*3 - 2
		}
		samples = append(samples, []any{many, choose(values, n), -16, 13, i%2 == 1, "2", choose(values, 9)})
	}
	checkBuiltinVectors(t, arrayVectorSource, samples)
}

func TestNativeBuiltinTextVectors(t *testing.T) {
	rng := rand.New(rand.NewPCG(71, 11))
	parts := []string{"a", "b", "c", " ", "..", "a..z", "EE", "0", "0x", "-", "+", "0b", "02", "017", "8", "9", "\n", ",", "x", "X", "\x00", "...", "_", "\t", "1e3", "011", "10", "0b11", "-0b100"}
	choose := func() string { return parts[rng.IntN(len(parts))] }
	var samples [][]any
	for i := 0; i < 960; i++ {
		var s strings.Builder
		for j, n := 0, rng.IntN(14); j < n; j++ {
			s.WriteString(choose())
		}
		mask := []string{"", " ..9", "a..z", "a..zA..Z", "..", "z..a", "\x00..\x20", "1..6..9", "az.x", "a...", "\x00", "a..c.."}[i%12]
		base := []int{0, 1, 2, 3, 7, 8, 10, 11, 16, 20, 32, 36, 37}[i%13]
		samples = append(samples, []any{s.String(), choose(), choose(), choose(), mask, rng.IntN(19) - 9, base})
	}
	checkBuiltinVectors(t, textVectorSource, samples)
}

// Exercise the same private arrays repeatedly with different contents,
// lengths and key orders. The reference engine receives data only.
func TestNativeBuiltinPipelineVectors(t *testing.T) {
	const src = `<?php
 function render_paths($v){
    $lines=[];
    foreach($v as $i=>$path) {
        $lines[]=sprintf("=>%04d:%8s%%",$i-2,implode("::",explode("/",trim($path))));
    }
    return implode("\0",$lines);
 }
 function pricing($rows){
    $prices=array_column($rows,'value','id');
    return array_sum($prices)+array_key_first($prices)-array_key_last($prices);
 }
 function make_codes($start,$stop){
    $s="ids:";
    for($i=$start;$i<$stop;++$i)$s.="9:".$i."|0";
    return $s;
 }
 function check_vector($input){
    [$paths,$rows,$start,$count]=json_decode($input,true,512,JSON_THROW_ON_ERROR);
    return json_encode([render_paths($paths),pricing($rows),make_codes($start,$start+$count),
                        render_paths(array_reverse($paths)),pricing(array_reverse($rows))],JSON_THROW_ON_ERROR);
 }`
	rng := rand.New(rand.NewPCG(17, 842))
	parts := []any{"", " 1/中/ ", "///", "1234\x00", "a..", "e\u0301/Σ", "e\r\v", "👩‍💻", strings.Repeat("a/", 67), strings.Repeat("X", 1024), -27, false}
	starts := []int64{-13, 0, 8, 9, 66, 99, 975, 9990, 999900, 1e18 - 51, 1<<63 - 512, -1 << 63}
	var vectors [][]any
	for i := range 384 {
		n := rng.IntN(73)
		if i%16 == 0 {
			n = 253 + i/16%6
		}
		paths := make([]any, n)
		rows := make([]map[string]int, n)
		for j := range paths {
			paths[j] = parts[rng.IntN(8)]
			if i%3 == 1 && j == n/2 {
				paths[j] = parts[8+i/3%4]
			}
			k := j % 27
			if i%2 == 0 {
				k = rng.IntN(41) - 6
			}
			rows[j] = map[string]int{"id": k, "value": rng.IntN(501) - 250}
		}
		vectors = append(vectors, []any{paths, rows, starts[i%len(starts)], rng.IntN(193)})
	}
	checkBuiltinVectors(t, src, vectors)
}
