package php_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func sourceRows(t *testing.T, variant int) php.Value {
	t.Helper()
	rows := make([]php.Value, 52)
	for j := range rows {
		k, v, flag := php.Int(int64(j*13%31)), php.Int(int64(j*71%91)), php.Bool(j%3 == 1)
		if variant == 1 && j == 20 {
			k = php.String("03")
		}
		if variant == 2 && j == 20 {
			v = php.Int(math.MaxInt64)
		}
		if variant == 3 && j == 20 {
			v = php.String("9")
		}
		if variant == 4 && j > 3 && j < 37 {
			flag = php.Bool(true)
		}
		if variant == 5 && j == 20 {
			k = php.Null()
		}
		cols := []php.Pair{{Key: php.String("off"), Value: flag}, {Key: php.String("value"), Value: v}, {Key: php.String("id"), Value: k}}
		if j%7 == 1 {
			cols[0], cols[2] = cols[2], cols[0]
		}
		if variant == 6 && j == 21 {
			cols = cols[:1]
		}
		row, e := php.Array(cols...)
		must(t, e)
		rows[j] = row
	}
	return php.List(rows...)
}

func TestProjectionYields(t *testing.T) {
	for i, tc := range []struct {
		producer, consumer string
		projected          bool
	}{
		{`if(!$r["off"])yield $r["id"]=>$r["value"]+3;`, `$s+=$key%2===0?$v*3:$v;`, true},
		{`if($r["off"])yield $r["value"];`, `$s+=$v;`, true},
		{`yield $index=>$r["value"]*$r["id"];`, `$s+=$v*3+1;`, true},
		{`yield $r["id"]=>$r["value"];`, `$s+=$v<19?$v+1:$v*2+7;`, true},
		{`yield $r["id"]=>$r["value"];`, `$s+=$key%5?$v+1:$v*2;`, true},
		{`yield $r["id"]=>$r["value"];`, `$s+=$v;`, true},
		{`yield $r["id"]=>$r["value"];`, `if($key===3)break;$s+=$v;`, true},
		{`if($r["off"])yield $r["value"];else yield 0;`, `$s+=$v;`, false},
		{`if(!$r["off"])yield $r["value"]+1;echo "/";`, `$s+=$v;`, false},
		{`yield $r["value"]+($i++);`, `$s+=$v;`, false},
		{`yield $r["value"]+1;`, `$s+=$key>5?$v*2:$v*$i;`, true},
		{`yield $r["value"]+1;`, `$s+=$key<9?$v/2:$v*2;`, true},
		{`if($r["off"])yield $r["id"]=>$r["value"];`, `$s+=$v%5===2?$v+1:$v%7;`, true},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := `function rows($data){$i=1;foreach($data as $index=>$r){` + tc.producer +
				`}yield 8;return [$index,$r,$i];}$i=3;$s=1;$g=rows($items);foreach($g as $key=>$v){` + tc.consumer +
				`}return [$s,$key,$v,$g->valid(),$g->valid()?$g->current():$g->getReturn()];`
			p, e := php.Compile(src)
			must(t, e)
			b, e := p.MarshalBinary()
			must(t, e)
			p, e = php.LoadProgram(b)
			must(t, e)
			var listing strings.Builder
			must(t, p.Disassemble(&listing))
			if strings.Contains(listing.String(), "[yield.rows]") != tc.projected {
				t.Fatal(listing.String())
			}
			for j := 0; j < 7; j++ {
				in := map[string]php.Value{"items": sourceRows(t, j)}
				ref := sameExecution(t, p, php.Limits{}, in)
				if i == 0 && j == 0 {
					if ref.diagnostic != "" || !strings.Contains(listing.String(), "[foreach.select]") {
						t.Fatal(ref, listing.String())
					}
					for n := int64(1); n <= ref.stats.Steps; n++ {
						sameExecution(t, p, php.Limits{MaxSteps: n}, in)
					}
				}
				for _, n := range []int64{14, 106, 313, 512, 614, 815, 1008, 1272, ref.stats.Steps - 2} {
					sameExecution(t, p, php.Limits{MaxSteps: max(1, n)}, in)
				}
				for _, n := range []int{1, 2, 3} {
					sameExecution(t, p, php.Limits{MaxDepth: n}, in)
				}
			}
		})
	}
}

func TestRowGeneratorControl(t *testing.T) {
	pre := `function stream($a){try{foreach($a as $r){if(!$r["off"])yield $r["id"]=>$r["value"]+2;}}
	catch(Exception $e){yield 3=>-1;}finally{echo "done";}return 8;} $g=stream($items);`
	for _, tail := range []string{
		`$s=0;foreach($g as $key=>$v)$s+=$v;return [$s,$g->getReturn()];`,
		`$s=$g->current();$v=$g->send(5);$key=$g->key();return [$s,$v,$key,$g->throw(new Exception("stop")),$g->valid()];`,
		`foreach($g as $x){if($x>1)break;}$v=$g->current();$g->next();return [$v,$g->current(),$g->key()];`,
		`function outer($g){yield from $g;}$s=0;foreach(outer($g) as $v)$s+=$v;return $s;`,
	} {
		p, e := php.Compile(pre + tail)
		must(t, e)
		in := map[string]php.Value{"items": sourceRows(t, 0)}
		ref := sameExecution(t, p, php.Limits{}, in)
		if ref.diagnostic != "" {
			t.Fatal(ref)
		}
	}
}

func TestArraySelection(t *testing.T) {
	items := make([]php.Value, 77)
	for i := range items {
		items[i] = php.Int(int64(i - 12))
	}
	for _, predicate := range []string{`$v<8`, `$key<=72`, `$v!==5`, `$key%3`, `$v%2===0`, `$v>=7`} {
		p, e := php.Compile(`$s=7;foreach($items as $key=>$v){$s+=` + predicate + `?$v*3-4:$v+1;}return [$s,$key,$v];`)
		must(t, e)
		var log strings.Builder
		must(t, p.Disassemble(&log))
		if !strings.Contains(log.String(), "[foreach.select]") {
			t.Fatal(log.String())
		}
		for _, v := range []php.Value{php.Int(9), php.Null(), php.String("8"), php.Float(2.5), php.Int(math.MaxInt64), php.List()} {
			items[32] = v
			in := map[string]php.Value{"items": php.List(items...)}
			got := sameExecution(t, p, php.Limits{}, in)
			for k := int64(1); k < got.stats.Steps; k += 47 {
				sameExecution(t, p, php.Limits{MaxSteps: k}, in)
			}
		}
	}
}

func TestPeriodicSelection(t *testing.T) {
	// In a list the key is the loop position. A failed entry may run
	// normally before re-entering the plan at a nonzero position.
	for _, cond := range []string{`$key%1`, `$key%7<5`, `$key%64===63`, `$key%65!==1`, `$key%67>=29`, `$key%9223372036854775807===8`} {
		p := checkedPlan(t, `$s=-9;foreach($items as $key=>$v){$s+=`+cond+`?$v*5-2:$v*3;}return [$s,$key,$v];`, "foreach.select", true)
		for _, variant := range []string{"packed", "gap", "negative", "numeric string", "mixed", "wide", "overflow"} {
			items := make([]php.Pair, 73)
			for i := range items {
				items[i] = php.Pair{Key: php.Int(int64(i)), Value: php.Int(int64(i - 31))}
			}
			switch variant {
			case "gap":
				items[21].Key = php.Int(141)
			case "negative":
				items[3].Key = php.Int(-16)
			case "numeric string":
				items[15].Key = php.String("007")
			case "mixed":
				items[29].Value = php.String("6")
			case "wide":
				items[29].Value = php.Int(1 << 42)
			case "overflow":
				items[63].Value = php.Int(math.MaxInt64)
			}
			v, err := php.Array(items...)
			must(t, err)
			in := map[string]php.Value{"items": v}
			ref := checkPlanBudget(t, p, in, false)
			if ref.diagnostic != "" {
				t.Fatal(cond, variant, ref)
			}
		}
	}
}

// Resume after each possible quota failure via the public API. Looking at
// the generator object alone does not verify its suspended cursor or key.
func TestInterruptedProjection(t *testing.T) {
	for _, code := range []string{
		`function stream($a){foreach($a as $k=>$r){if(!$r["off"])yield $r["id"]=>$r["value"]+2;}yield 99;return 51;}
	function consume($g){$s=0;foreach($g as $key=>$v){$s+=$key%3===1?$v+1:$v;}return $s;}`,
		`function stream($a){foreach($a as $k=>$r){if($r["off"]===true||$r["value"]===0)continue;
			yield $r["id"]=>$r["value"];}return 29;}
		function consume($g){$s=0;$n=1059;foreach($g as $key=>$v){if($v>$n)break;$s+=$key*$v;$n-=$v;}return $s+$n;}`,
	} {
		checkInterrupted(t, code)
	}
}
func checkInterrupted(t *testing.T, code string) {
	t.Helper()
	p, e := php.Compile(code)
	must(t, e)
	input := sourceRows(t, 0)
	for _, prestart := range []bool{false, true} {
		for limit := int64(32); limit <= 1280; limit++ {
			var got [2]string
			for mode := range got {
				vm := php.New(php.WithOptimizations(mode != 0), php.WithLimits(php.Limits{MaxSteps: limit}))
				_, e := vm.Run(ctx, p)
				must(t, e)
				g, e := vm.Call(ctx, "stream", input)
				must(t, e)
				var s strings.Builder
				if prestart {
					first, err := vm.CallMethod(ctx, g, "current")
					initial, readErr := vm.LastStats()
					must(t, readErr)
					fmt.Fprintf(&s, "first=%v err=%v stats=%+v ", first, err, initial)
				}
				v, e := vm.Call(ctx, "consume", g)
				stats, err := vm.LastStats()
				must(t, err)
				fmt.Fprintf(&s, "out=%v err=%v stats=%+v", v, e, stats)
				for _, method := range []string{"valid", "key", "current"} {
					out, err := vm.CallMethod(ctx, g, method)
					fmt.Fprintf(&s, " %s=%v(%v),%v", method, out, out.Kind(), err)
				}
				k, x, ok, err := vm.Next(ctx, g)
				fmt.Fprintf(&s, " next=%v,%v,%v,%v", k, x, ok, err)
				got[mode] = s.String()
			}
			if got[0] != got[1] {
				t.Fatalf("MaxSteps %d prestart %v\nbaseline %s\noptimized %s", limit, prestart, got[0], got[1])
			}
		}
	}
}

func TestGeneratorCapacity(t *testing.T) {
	const src = `function stream($items){foreach($items as $r){
		if($r["flag"]!=="yes"&&$r["flag"]!=="maybe")continue;
		yield $r[2]=>$r["rate"];}return 103;}
	$g=stream($items);$s=4;$n=41;
	foreach($g as $key=>$v){if($v>$n)break;$s+=$key*$v;$n-=$v;}
	return [$s,$n,$key,$v,$g->valid(),$g->key(),$g->current(),$g->send(7),$g->key()];`
	in := invoiceRows(t, -1, php.Null())
	checkedPlan(t, src, "yield.rows", true)
	p := checkedPlan(t, src, "foreach.stream", true)
	ref := checkPlanBudget(t, p, in, true)
	if ref.diagnostic != "" {
		t.Fatal(ref)
	}
	for i, change := range []string{`$n=1;`, `$n=149;`, `$n=0;`, `$n=3.5;`, `$n="40";`, `$n=&$s;`, `$n=&$v;`, `$n=&$key;`, `$n=&$items[7]["rate"];`, `$s=&$items[7][2];`,
		`$items[9]["flag"]=&$n;`, `$items[7][2]="07";`, `$items[7]["rate"]=9223372036854775807;`, `$n=9223372036854775807;$items[7]["rate"]=-800;`} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			q := checkedPlan(t, strings.Replace(src, "$n=41;", change, 1), "foreach.stream", true)
			checkPlanBudget(t, q, in, false)
		})
	}
	for _, change := range []string{`if($v>=$n)break;$s+=$v;$n-=$v;`, `if($v===$n)break;$s+=$v-$key;$n-=$v;`} {
		checkPlanBudget(t, checkedPlan(t, strings.Replace(src, `if($v>$n)break;$s+=$key*$v;$n-=$v;`, change, 1), "foreach.stream", true), in, false)
	}
	for _, change := range []string{`$n-=$key;`, `$key-=$v;`, `$v-=$v;`, `$s-=$v;`, `$n+=$v;`, `echo "hit";$n-=$v;`} {
		checkPlanBudget(t, checkedPlan(t, strings.Replace(src, `$n-=$v;`, change, 1), "foreach.stream", false), in, false)
	}
}

func TestGeneratorSeries(t *testing.T) {
	for _, code := range []string{
		`function stream($a){for($i=-7;$i<=25;++$i)yield $i*5-2;yield -9;return $i;}
		function consume($g){$s=22;foreach($g as $k=>$v)$s+=$v;return $s+$k+$v;}`,
		`function stream($a){for($i=0;$i<41;++$i)yield ($i*7+9)%18;return $i;}
		function consume($g){$s=0;foreach($g as $v)$s+=$v;return $s;}`,
	} {
		checkInterrupted(t, code)
	}
	for i, expr := range []string{`$i*5-2`, `($i*53+7)%18`, `($i*6+1)%9`, `($i*4+6)%1`, `($i*9-7)%$m`, `$i*9223372036854775807`, `($i+7)%0`} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			for _, initial := range []string{"0", "9223372036854775719", "-99"} {
				p := checkedPlan(t, `function numbers($n){$m=-19;for($i=1;$i<=$n;++$i)yield `+expr+`; return $i;}
				$s=`+initial+`;$g=numbers(513);foreach($g as $key=>$v)$s+=$v;
				return [$s,$key,$v,$g->getReturn(),$g->valid()];`, "yield.int", true)
				checkPlanBudget(t, p, nil, false)
			}
		})
	}
	for _, src := range []string{
		`function ticks(){for($i=2;$i<=17;++$i)yield $i*3+1;return $i;}$g=ticks();$s=1;foreach($g as $key=>$v)$s+=$v;return [$s,$v,$key,$g->getReturn()];`,
		`function ticks(){for($i=0;$i<30;++$i)yield ($i*3+2)%7;}$s=10;foreach(ticks() as $key=>$v)$s+=$v;return [$s,$v,$key];`,
	} {
		checkPlanBudget(t, checkedPlan(t, src, "yield.int", true), nil, true)
	}
}
