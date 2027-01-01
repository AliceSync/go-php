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
	q, err := LoadProgram(data)
	if err != nil {
		t.Fatal(err)
	}
	var vms []*VM
	for _, program := range []*Program{p, q} {
		for _, fast := range []bool{false, true} {
			vm := New(WithOptimizations(fast))
			if _, err = vm.Run(context.Background(), program); err != nil {
				t.Fatal(err)
			}
			vms = append(vms, vm)
		}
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
		input := String(string(row))
		var got Value
		var prev Stats
		for mode, vm := range vms {
			result, err := vm.Call(context.Background(), "check_vector", input)
			if err != nil || result.kind != KindString {
				t.Fatalf("vector %d mode %d: %s got %v, %v", i, mode, row, result, err)
			}
			stats, err := vm.LastStats()
			if err != nil || mode > 0 && (result != got || stats != prev) {
				t.Fatalf("vector %d mode %d: %s got %v %+v %v, baseline %v %+v", i, mode, row, result, stats, err, got, prev)
			}
			got, prev = result, stats
		}
		if got.str() != want {
			var a, b []json.RawMessage
			if json.Unmarshal([]byte(got.str()), &a) != nil || json.Unmarshal([]byte(want), &b) != nil || len(a) != len(b) {
				t.Fatalf("invalid response for %s", row)
			}
			different := false
			for j := range a {
				if string(a[j]) != string(b[j]) {
					different = true
					if bad[j] == 0 {
						t.Errorf("vector %d field %d input %s: got %s, PHP %s", i, j, row, a[j], b[j])
					}
					bad[j]++
				}
			}
			if !different {
				t.Fatalf("encoding mismatch for %s: got %s, PHP %s", row, got.str(), want)
			}
		}
	}
	t.Logf("%d vectors, mismatches by field %v", len(vectors), bad)
}

// Recheck the exact return values used by the local A/B driver, including
// every byte of the export and invoice strings. No external inputs become
// PHP source. The templates and workload definitions are test fixtures.
func TestNativeBuiltinPerformance(t *testing.T) {
	cases := append(performanceCases(false), performanceCases(true)...)
	var src strings.Builder
	src.WriteString(builtinBenchSource)
	_, business, ok := strings.Cut(performanceBusiness, "declare(strict_types=1);")
	if !ok {
		t.Fatal("missing strict business fixture")
	}
	src.WriteString(business)
	for _, tc := range cases {
		src.WriteString("\necho json_encode(")
		if tc.method != "" {
			src.WriteString(tc.method + "(" + tc.input + ")")
		} else if tc.body == "" {
			src.WriteString(tc.name + "(" + tc.input + ")")
		} else {
			arg := ""
			if tc.input != "" {
				arg = "$v"
			}
			src.WriteString("(static function(" + arg + "){" + tc.body + "})(" + tc.input + ")")
		}
		src.WriteString(",JSON_THROW_ON_ERROR|JSON_UNESCAPED_SLASHES),\"\\n\";")
	}
	d := phpref.Run(t, `require 'program.php';`, []byte(src.String()), nil)
	for _, tc := range cases {
		var got json.RawMessage
		want := tc.want.String()
		if tc.want.Kind() == KindString {
			raw, e := json.Marshal(want)
			if e != nil {
				t.Fatal(e)
			}
			want = string(raw)
		}
		if e := d.Decode(&got); e != nil || string(got) != want {
			t.Fatalf("%s: PHP %s, want %s, %v", tc.name, got, want, e)
		}
	}
	t.Logf("%d performance cases", len(cases))
}

// Combine operations in changing orders. The trace stores scalar values
// only, so recording a step does not introduce another PHP array owner.
// Inputs select fixed operations. No input is compiled as PHP source.
const aliasSequenceSource = `<?php
function check_vector($input) {
    $a=[2,3,4]; $b=[7,8,9]; $x=10; $y=11; $h=[]; $f=null; $trace=[];
    foreach(json_decode($input,true,512,JSON_THROW_ON_ERROR) as [$op,$k,$n]){
        switch($op){
            case 0: $x=&$a[$k]; break;
            case 1: $y=&$b[$k]; break;
            case 2: $y=&$x; break;
            case 3: unset($x); break;
            case 4: unset($y); break;
            case 5: $x=$n; break;
            case 6: $y=$n; break;
            case 7: $a[$k]=&$x; break;
            case 8: $b[$k]=&$y; break;
            case 9: $a[$k]=$n; break;
            case 10: $b[$k]=$n; break;
            case 11: $b=$a; break;
            case 12: $a=$b; break;
            case 13: $b=array_replace($a,[$k=>$n]); break;
            case 14: $a=array_replace($b,$a); break;
            case 15: $b=array_slice($a,0); break;
            case 16: $a=array_merge($b); break;
            case 17: $a=[...$b]; break;
            case 18: $b=array_reverse($a); break;
            case 19: foreach($a as &$x){} break;
            case 20: foreach($b as &$y){} unset($y); break;
            case 21: $h=[&$x]; break;
            case 22: $h=[]; break;
            case 23: $f=static function()use(&$x){return $x;}; break;
            case 24: $f=null; break;
            case 25: sort($a); break;
            case 26: $b=array_filter($a,static fn($v)=>true); break;
            case 27: array_map(static function(&$v){$v=($v??0)+1;},$a); break;
            case 28: $a[$k]=&$b[$k]; break;
            case 29: $b=array_values($a); break;
            case 30: $b=array_replace($a); break;
            case 31: $b=array_merge([],$a); break;
            case 32: unset($b[$k]); break;
            case 33: unset($a[$k]); break;
            case 34: $b=array_replace([],$a,$b,$a); break;
            case 35: $h=[&$a[$k],&$b[$k]]; break;
            case 36: $a=array_replace($a,$a); break;
            case 37: $a[$k]=&$b[0]; break;
            case 38: $y=&$a[0]; break;
            case 39: $x=&$b[1]; break;
            case 40: $a=array_slice($b,0,null,true); break;
            case 41: $a=array_intersect($b,$a); break;
            case 42: $a=array_diff($b,[888]); break;
            case 43: $b=array_unique($a); break;
            case 44: $b=array_merge($b,$a); if(count($b)>6)$b=array_slice($b,0,3); break;
            case 45: $f=static function()use(&$y){return $y;}; break;
            case 46: array_filter($b,static function(&$v){$v=($v??0)+1;return true;}); break;
            case 47: $h=[$a,$b]; break;
        }
        $trace[]=[$a[$k],$b[$k],$x??null,$y??null];
    }
    return json_encode([$a,$b,$x??null,$y??null,$h,$f ? $f() : null,$trace],JSON_THROW_ON_ERROR);
}`

func TestNativeBuiltinAliasSequences(t *testing.T) {
	checkAliasSequences(t, rand.NewPCG(812, 705), 4096, 24, 32)
	for _, batch := range []int{0, 7} {
		checkLongAliasSequences(t, batch)
	}
}

func checkLongAliasSequences(t *testing.T, batch int) {
	t.Helper()
	t.Logf("alias batch %d", batch)
	checkAliasSequences(t, rand.NewPCG(11211, uint64(batch+1705)), 2048, 48, 48)
}

func checkAliasSequences(t *testing.T, seed rand.Source, count, steps, operations int) {
	t.Helper()
	rng := rand.New(seed)
	vectors := make([][]any, 0, count)
	for i := range count {
		row := make([]any, steps)
		for j := range row {
			op := rng.IntN(operations)
			if j == 0 {
				op = i % operations
			}
			row[j] = [3]int{op, rng.IntN(3), 100 + j}
		}
		vectors = append(vectors, row)
	}
	checkBuiltinVectors(t, aliasSequenceSource, vectors)
}

// A remainder in filter only tests divisibility. Map must preserve its
// sign, and must stop its narrow loop at the first promotion to double.
func TestNativeBuiltinSignedCallbacks(t *testing.T) {
	const src = `<?php
function check_vector($input) {
    [$a,$mode]=json_decode($input,true,512,JSON_THROW_ON_ERROR);
    if ($mode===1) {$x=&$a[12];unset($x);}
    if ($mode===2) $x=&$a[12];
    if ($mode===3) {foreach($a as &$x){}unset($x);}
    $all=[
      array_map(static fn($v)=>$v*3-1,$a),
      array_map(static fn($v)=>$v*2147483647+2147483647,$a),
      array_map(static fn($v)=>$v%8,$a),
      array_filter($a,static fn($v)=>$v%1),
      array_filter($a,static fn($v)=>$v%2),
      array_filter($a,static fn($v)=>$v%8),
      array_filter($a,static fn($v)=>$v%256),
      array_filter($a,static fn($v)=>$v%3),
      array_filter($a,static fn($v)=>$v%-2),
      array_filter($a,static fn($v)=>$v%4294967296)
    ];
    $a[12]=155;
    return json_encode([$all,$x??null],JSON_THROW_ON_ERROR|JSON_PRESERVE_ZERO_FRACTION);
}`
	rng := rand.New(rand.NewPCG(108, 404))
	edges := []int64{-1 << 63, 1<<63 - 1, -1<<31 - 1, -1 << 31, 1<<31 - 1, 1 << 31, -256, -16, -15, -7, -1, 0, 1, 15, 16, 256}
	var vectors [][]any
	for i := range 1024 {
		row := make([]int64, 16+rng.IntN(64))
		for j := range row {
			row[j] = int64(int32(rng.Uint32()))
			if j%8 == i%8 {
				row[j] = edges[rng.IntN(len(edges))]
			}
		}
		vectors = append(vectors, []any{row, i % 4})
	}
	checkBuiltinVectors(t, src, vectors)
}

func TestNativeBuiltinIntegerSets(t *testing.T) {
	const src = `<?php
function check_vector($row) {
    [$a,$b,$c,$key,$mode]=json_decode($row,true,512,JSON_THROW_ON_ERROR);
    if ($mode && count($a)) {
        $x=&$a[0];
        if ($mode===1) unset($x);
    }
    $d=array_diff($a,$b,$c);
    $i=array_intersect($a,$b,$c);
    $u=array_unique($a);
    $v=array_unique($a,SORT_LOCALE_STRING);
    $d[]=9;$i[]=9;$u[]=9;$v[]=9;
    $u[$key]=42;
    return json_encode([$d,$i,$u,$v,$a,$x??null],JSON_THROW_ON_ERROR);
}`
	rng := rand.New(rand.NewPCG(811, 301))
	var vectors [][]any
	edge := []any{int64(-1 << 63), -1000, -257, -256, -255, -1, 0, 1, 2, 254, 255, 256, 257, 1023, int64(1<<63 - 1)}
	mixed := []any{"0", "-0", "01", "1", "-1", "+1", "1.0", "256", "a", nil, true, false, 1.5}
	for i := range 2048 {
		gen := func(n int) []any {
			row := make([]any, n)
			for j := range row {
				switch {
				case i%4 == 0 && j%9 == 5:
					row[j] = mixed[rng.IntN(len(mixed))]
				case i%4 == 1:
					row[j] = 900 + rng.IntN(140)
				case i%4 == 2:
					row[j] = rng.IntN(1024) - 300
				default:
					row[j] = edge[rng.IntN(len(edge))]
				}
			}
			return row
		}
		mode := 0
		if i%7 == 0 {
			mode = 1 + i%2
		}
		vectors = append(vectors, []any{gen(rng.IntN(65)), gen(rng.IntN(40)), gen(rng.IntN(21)), i % 4, mode})
	}
	checkBuiltinVectors(t, src, vectors)
}

// PHP builds ordered arrays from the same JSON rows as the VM. Preserve
// numeric keys, overwritten key positions, first-array append history and
// references to both the existing and the replacement element.
func TestNativeBuiltinReplaceVectors(t *testing.T) {
	const source = `<?php
function check_vector($input) {
    [$layers,$key,$flags]=json_decode($input,true,512,JSON_THROW_ON_ERROR);
    $tables=[];
    foreach ($layers as $rows) {
        $a=[];
        foreach ($rows as $row) $a[$row[0]]=$row[1];
        $tables[]=$a;
    }
    [$a,$b,$c]=$tables;
    if ($flags&1) { $a[90]=1; unset($a[90]); }
    if ($flags&2) $x=&$a[$key];
    if ($flags&4) $y=&$b[$key];
    if ($flags&8) unset($x,$y);
    $z=array_replace($a,$b,$c);
    $before=$z;
    $z[$key]='changed';
    $z[]='tail';
    return json_encode([$a,$b,$c,$before,$z,$x??null,$y??null],JSON_THROW_ON_ERROR|JSON_PRESERVE_ZERO_FRACTION);
}`
	keys := []any{0, 1, 2, -9, 6, 7, 8, 24, "k", "1", "01", "-4", "-0", "1e3", "π", "", "x\x00z", "9223372036854775808"}
	vals := []any{false, true, 1, 2.25, "k", "03", nil, []int{1, 2}}
	sizes := []int{0, 1, 2, 7, 8, 9, 16, 32}
	rng := rand.New(rand.NewPCG(312, 106))
	var rows [][]any
	for i := range 2048 {
		triple := make([][][]any, 3)
		for j := range triple {
			triple[j] = make([][]any, sizes[(i>>(j*3))&7])
			for n := range triple[j] {
				triple[j][n] = []any{keys[rng.IntN(len(keys))], vals[rng.IntN(len(vals))]}
			}
		}
		rows = append(rows, []any{triple, keys[rng.IntN(len(keys))], (i ^ (i >> 4)) & 15})
	}
	checkBuiltinVectors(t, source, rows)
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
