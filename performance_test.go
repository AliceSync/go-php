package php

// scripts/perf.py copies both Go test files and their embedded PHP data
// into private source trees. Both revisions use the same benchmark driver.
// Keep measurements on public APIs so changing VM internals is comparable.

import (
	_ "embed"
	"fmt"
	"strings"
	"testing"
)

//go:embed testdata/representative.php
var performanceBusiness string

type performanceCase struct {
	name, body, input, method string
	want                      Value
	global                    bool
}

// All generated PHP consists of fixed test templates and decimal integers.
// Construct input arrays once, outside the timed region.
func performanceCases(replace bool) []performanceCase {
	var cases []performanceCase
	add := func(name, body string, want int64) {
		cases = append(cases, performanceCase{name: name, body: body, want: Int(want)})
	}
	input := func(name, body, arg string, want int64) {
		cases = append(cases, performanceCase{name: name, body: body, input: arg, want: Int(want)})
	}
	global := func(name, body string, want int64) {
		cases = append(cases, performanceCase{name: name, body: body, want: Int(want), global: true})
	}

	if replace {
		add("overwrite", `$a=[9=>1,'x'=>3];$b=array_replace($a,['x'=>6,9=>4]);return $b[9]+$b['x']+$a[9];`, 11)
		add("active", `$a=[2,3];$x=&$a[0];$b=array_replace($a,[1=>4]);$b[0]=7;return $x+$b[1];`, 11)
		add("retired", `$a=[2,3];$x=&$a[0];unset($x);$b=array_replace([5],$a);$b[0]=7;return $a[0]+$b[0];`, 9)
		add("nested", `$a=['x'=>['a'=>1]];$b=array_replace($a,['x'=>['b'=>2]],['y'=>9]);return count($b['x'])+$b['y'];`, 10)
		for _, n := range []int{8, 128, 512} {
			v := performanceList(n, 0, n, false)
			input(fmt.Sprintf("single_%d", n), `return array_sum(array_replace($v));`, v, int64(n*(n-1)/2))
			input(fmt.Sprintf("layers_%d", n), `$b=array_replace($v,[0=>33,3=>77],$v,[1=>2]);return array_sum($b);`, v, int64(n*(n-1)/2+1))
		}
		return cases
	}

	const write = `$b=$a;$b[0]=9;return $a[0];`
	const live = `$a=[2,3];$x=&$a[0];`
	add("plain", `$a=[2,3];`+write, 2)
	add("live", live+write, 9)
	add("released", live+`unset($x);`+write, 2)
	add("rebound", live+`$y=4;$x=&$y;`+write, 2)
	add("last_name", live+`$y=&$x;unset($x);`+write, 9)
	add("holder", live+`$h=[&$x];unset($x);`+write, 9)
	add("lost_holder", live+`$h=[&$x];unset($x,$h);`+write, 2)
	add("property", live+`$o=new stdClass;$o->p=&$x;unset($x);`+write, 9)
	add("closure", live+`$f=function()use(&$x){return $x;};unset($x);`+write, 9)
	add("literal", `$x=2;$a=[&$x,3];unset($x);`+write, 2)
	add("literal_live", `$x=2;$a=[&$x,3];`+write, 9)
	add("released_property", live+`$o=new stdClass;$o->p=&$x;unset($x,$o);`+write, 2)
	add("released_closure", live+`$f=function()use(&$x){return $x;};unset($x,$f);`+write, 2)
	add("exception", `$a=[2,3];$f=static function(&$a){$x=&$a[0];throw new Exception();};try{$f($a);}catch(Exception $e){}`+write, 2)
	const paused = `$a=[2,3];$f=static function(&$a){$x=&$a[0];yield 1;};$g=$f($a);$g->current();`
	add("suspended", paused+write, 9)
	add("discarded", paused+`unset($g);`+write, 2)
	add("completed", paused+`$g->next();`+write, 2)
	add("twins", `$x=2;$a=[&$x,&$x];unset($x);`+write, 9)
	add("late_release", live+`$b=$a;unset($x);$b[0]=9;return $a[0];`, 2)
	add("separated", live+`$b=$a;$b[1]=8;unset($x);$b[0]=9;return $a[0];`, 9)
	add("nested", `$a=[[2]];$x=&$a[0][0];unset($x);$b=$a;$b[0][0]=9;return $a[0][0];`, 2)
	add("byref_call", `$f=static function(&$v){$v++;};$a=[2,3];$f($a[0]);`+write, 3)
	add("empty_cursor", `$a=[90=>1];unset($a[90]);$b=$a;unset($a);$b[0]=3;$b[]=2;return array_key_last($b);`, 91)
	add("bind_repeat", `$a=[1,2];for($i=0;$i<64;$i++){$x=&$a[0];unset($x);}`+write, 1)
	add("bind_alternate", `$a=[1,2];for($i=0;$i<64;$i++)$x=&$a[$i%2];$b=$a;$b[0]=4;$b[1]=7;return $a[0]+$x;`, 8)
	// Cost of a named alias, and the same alias after removal, with
	// different amounts of unrelated local state in the frame.
	var locals strings.Builder
	for i := 1; i <= 80; i++ {
		fmt.Fprintf(&locals, "$v%d=%d;", i, i)
		if i == 4 || i == 56 || i == 80 {
			add(fmt.Sprintf("locals_live_%d", i), locals.String()+live+write, 9)
			add(fmt.Sprintf("locals_released_%d", i), locals.String()+live+`unset($x);`+write, 2)
		}
	}
	var names strings.Builder
	names.WriteString("$a=" + performanceList(16, 0, 16, false) + ";")
	for i := range 16 {
		fmt.Fprintf(&names, "$x%d=&$a[%d];", i, i)
	}
	add("bind_independent", names.String()+`$b=$a;$b[7]=91;return $a[7]+$x7;`, 182)
	for _, key := range []int{127, 1023, 1024} {
		add(fmt.Sprintf("holes_%d", key), fmt.Sprintf(`$a=[];for($i=0;$i<64;$i++)$a[$i*2]=$i;
			$a[%d]=7;$b=$a;$b[%d]=9;return $b[126]+$a[%d]+$b[%d];`, key, key, key, key), 79)
	}
	input("decimal_2", `return strlen(number_format($v,2,'.',''));`, "123.45", 6)
	input("decimal_12", `return strlen(number_format($v,12,'.',''));`, "123.45", 16)
	input("split_byte", `return strlen(implode('-',explode('/',$v)));`, "'"+strings.Repeat("abc/", 48)+"end'", 195)
	input("split_pair", `return strlen(implode('-',explode('::',$v)));`, "'"+strings.Repeat("abc::", 48)+"end'", 195)
	global("session_plain", `$a=[2,3];`+write, 2)
	global("session_live", live+write, 9)
	global("session_released", live+`unset($x);`+write, 2)
	global("session_foreach", `$a=[];for($i=0;$i<128;$i++)$a[]=$i;foreach($a as &$x){}unset($x);`+write, 0)

	for _, n := range []int{8, 64, 256} {
		name := func(op string) string { return fmt.Sprintf("%s_%d", op, n) }
		v := performanceList(n, 0, n, false)
		build := fmt.Sprintf(`$a=[];for($i=0;$i<%d;$i++)$a[]=$i;`, n)
		refs := fmt.Sprintf(`$a=[];for($i=0;$i<%d;$i++){$a[]=$i;$x=&$a[$i];}unset($x);`, n)
		const each = `foreach($a as &$x){}unset($x);`
		const filter = `$b=array_filter($a,static fn($v)=>$v>0);return count($b);`
		add(name("build"), build+write, 0)
		add(name("foreach"), build+each+write, 0)
		add(name("bind"), refs+write, 0)
		add(name("filter_bind"), refs+filter, int64(n-1))
		add(name("filter_foreach"), build+each+filter, int64(n-1))
		input(name("filter"), `$a=$v;`+filter, v, int64(n-1))
		input(name("copy"), `$a=$v;`+write, v, 0)
		input(name("slice"), `$a=array_slice($v,0);$a[0]=9;return $v[0];`, v, 0)
		input(name("merge"), `$a=array_merge([],$v);$a[0]=9;return $v[0];`, v, 0)
		input(name("sort"), `$a=$v;rsort($a);return $a[0]-$v[0];`, v, int64(n-1))
	}

	for _, variant := range []struct {
		name   string
		offset int
		mixed  bool
	}{
		{"small", 0, false}, {"ids", 900, false}, {"sparse", -47, false}, {"mixed", 0, true},
	} {
		left := performanceList(128, variant.offset, 109, variant.mixed)
		right := performanceList(64, variant.offset, 64, false)
		v := "[" + left + "," + right + "]"
		input("diff_"+variant.name, `return count(array_diff($v[0],$v[1]));`, v, 45)
		input("intersect_"+variant.name, `return count(array_intersect($v[0],$v[1]));`, v, 83)
		input("unique_"+variant.name, `return count(array_unique($v[0]));`, v, 109)
	}
	for _, w := range builtinWorkloads {
		cases = append(cases, performanceCase{name: "batch_" + w.name, input: fmt.Sprintf("batch_inputs()[%d]", w.data), want: w.result()})
	}
	const rows = `(static function(){
		$groups=['north','west','south','east'];$rows=[];
		for($i=0;$i<64;++$i){
			$rows[]=['group'=>$groups[$i%4],'price'=>($i*53+7)%119,'qty'=>$i%5+1,'active'=>$i%7!==3];
		}
		return $rows;
	})()`
	for _, w := range []struct {
		name, method string
		want         int64
	}{
		{"groups", "groupedTotals", -405}, {"policy", "applyPolicy", 1462}, {"ranking", "rankedRows", 196}, {"text", "textReport", 781},
	} {
		cases = append(cases, performanceCase{name: "business_" + w.name, method: w.method, input: rows, want: Int(w.want)})
	}
	return cases
}

func performanceList(n, offset, period int, mixed bool) string {
	items := make([]string, n)
	for i := range items {
		items[i] = fmt.Sprint(i%period + offset)
		if mixed && i%2 != 0 {
			items[i] = "'" + items[i] + "'"
		}
	}
	return "[" + strings.Join(items, ",") + "]"
}

func (c performanceCase) program(tb testing.TB, load bool) *Program {
	tb.Helper()
	src := c.body
	switch {
	case c.global:
	case c.method != "":
		src = performanceBusiness + "\nreturn " + c.input + ";"
	case c.body == "":
		src = builtinBenchSource + "\nreturn " + c.input + ";"
	case c.input != "":
		src = "function workload($v){" + src + "}return " + c.input + ";"
	default:
		src = "function workload(){" + src + "}"
	}
	p, err := Compile(src)
	if err != nil {
		tb.Fatal(err)
	}
	if load {
		raw, err := p.MarshalBinary()
		if err != nil {
			tb.Fatal(err)
		}
		p, err = LoadProgram(raw)
		if err != nil {
			tb.Fatal(err)
		}
	}
	return p
}

func (c performanceCase) prepare(tb testing.TB, p *Program, fast bool) (func(), func() Stats) {
	tb.Helper()
	vm := New(WithOptimizations(fast))
	var args []Value
	name := "workload"
	if c.method != "" {
		name = c.method
	} else if c.body == "" {
		name = c.name
	}
	if !c.global {
		input, err := vm.Run(nil, p)
		if err != nil {
			tb.Fatal(err)
		}
		if c.input != "" {
			args = []Value{input}
		}
	}
	check := func() {
		var v Value
		var err error
		if c.global {
			if err = vm.ResetForReuse(); err == nil {
				v, err = vm.Run(nil, p)
			}
		} else {
			v, err = vm.Call(nil, name, args...)
		}
		if err != nil || v != c.want {
			tb.Fatalf("%s got %v, %v, want %v", c.name, v, err, c.want)
		}
	}
	stats := func() Stats {
		s, err := vm.LastStats()
		if err != nil || s.Steps <= 0 {
			tb.Fatalf("stats %+v: %v", s, err)
		}
		return s
	}
	return check, stats
}

func TestPerformanceContract(t *testing.T) {
	for _, replace := range []bool{false, true} {
		group := "common"
		if replace {
			group = "replace"
		}
		for _, tc := range performanceCases(replace) {
			t.Run(group+"/"+tc.name, func(t *testing.T) {
				var want Stats
				for _, loaded := range []bool{false, true} {
					p := tc.program(t, loaded)
					for _, fast := range []bool{false, true} {
						check, stats := tc.prepare(t, p, fast)
						check()
						for i := 0; i < 3; i++ {
							check()
							got := stats()
							if !loaded && !fast && i == 0 {
								want = got
							}
							if got != want {
								t.Fatalf("fast=%t loaded=%t call=%d got %+v want %+v", fast, loaded, i, got, want)
							}
						}
					}
				}
			})
		}
	}
}

func benchmarkPerformance(b *testing.B, replace bool) {
	for _, tc := range performanceCases(replace) {
		b.Run(tc.name, func(b *testing.B) {
			check, stats := tc.prepare(b, tc.program(b, true), true)
			check()
			check()
			s := stats()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				check()
			}
			b.StopTimer()
			if got := stats(); got != s {
				b.Fatalf("counters changed, got %+v want %+v", got, s)
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds()), "ns-total")
			b.ReportMetric(float64(s.Steps), "steps/op")
			b.ReportMetric(float64(s.MemoryCharged), "logicalB/op")
			b.ReportMetric(float64(s.PeakDepth), "depth/op")
		})
	}
}

func BenchmarkPerformance(b *testing.B)  { benchmarkPerformance(b, false) }
func BenchmarkArrayReplace(b *testing.B) { benchmarkPerformance(b, true) }
