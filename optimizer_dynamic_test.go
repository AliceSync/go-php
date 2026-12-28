package php_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

// A specialization may only advance over instructions that cannot throw or
// publish an observable intermediate result. Verify every step on short loops.
func checkPlanBudget(t *testing.T, p *php.Program, in map[string]php.Value, all bool) observation {
	t.Helper()
	ref := sameExecution(t, p, php.Limits{}, in)
	stride := int64(19)
	if all {
		stride = 1
	}
	for i := int64(1); i <= ref.stats.Steps+1; i += stride {
		sameExecution(t, p, php.Limits{MaxSteps: i}, in)
	}
	for _, n := range []int64{1, 192, 384, 1024, ref.stats.MemoryCharged / 2, ref.stats.MemoryCharged - 33, ref.stats.MemoryCharged - 1, ref.stats.MemoryCharged} {
		if n > 0 {
			sameExecution(t, p, php.Limits{MaxMemory: n}, in)
		}
	}
	for depth := 1; depth < 4; depth++ {
		sameExecution(t, p, php.Limits{MaxDepth: depth}, in)
	}
	return ref
}

func TestClosureLoops(t *testing.T) {
	data := make([]php.Value, 23)
	for i := range data {
		data[i] = php.Int(int64(i*7%13 - 5))
	}
	for j, callback := range []string{
		`static fn(int $x):int=>$x>=$bound?($x-$bound)*7:2`,
		`fn($x)=>$bound*$x+11`,
		`function($x) use($bound){return $x<=$bound?1:($x-$bound)*3;}`,
		`fn($x)=>$bound>$x?$x+3:$bound-2`,
		`fn($x)=>2*$x+($bound+1)`,
		`fn($x)=>$x===0?99:$x`,
		`fn($x)=>$x*$x`,
		`function($x)use(&$bound){return $x+ ++$bound;}`,
		`function($x){echo $x;return $x;}`,
		`function($x){if($x===5)throw new Exception('x');return $x;}`,
		`fn($x)=>$x*PHP_INT_MAX`,
		`fn($x)=>$x+0.1`,
		`fn($x)=>$x+($bound=3)`,
		`function($x){static $k=1;return $x+ ++$k;}`,
		`fn($x)=>strlen((string)$x)`,
		`fn(&$x)=>++$x`,
		`fn($x,$b=2)=>$x*$b`,
		`fn($x):string=>$x`,
		`'intval'`,
	} {
		for _, appendMode := range []bool{false, true} {
			init, op := "0", "+="
			if appendMode {
				init, op = "[]", "[]="
			}
			t.Run(fmt.Sprint(j, "/", appendMode), func(t *testing.T) {
				src := "$bound=2;$fn=" + callback + ";$bound=17;$s=" + init + ";foreach($items as $key=>$v){$s" + op + "$fn($v);}return [$s,$v,$key,$bound];"
				p := checkedPlan(t, src, "foreach.closure", true)
				in := map[string]php.Value{"items": php.List(data...)}
				ref := checkPlanBudget(t, p, in, j < 2)
				if j < 6 && ref.diagnostic != "" {
					t.Fatal(ref.diagnostic)
				}
				for _, tail := range []php.Value{php.Int(math.MaxInt32 + 1), php.Int(math.MinInt64), php.String("5"), php.Float(2.7), php.Null(), php.Bool(true), php.List()} {
					mixed := append([]php.Value{}, data...)
					mixed[19] = tail
					in["items"] = php.List(mixed...)
					sameExecution(t, p, php.Limits{}, in)
				}
			})
		}
	}
}

func TestSortedColumnOrder(t *testing.T) {
	for i, keys := range []string{
		`"02","2","2e0"," 2 ","+0002","-0","00","1","3"`,
		`"9007199254740993","9007199254740992","9007199254740992.0","9007199254740991","00023","2.1"`,
		`"-9223372036854775809","9223372036854775807","9223372036854775808","-1e400","1e400","1e500","01"`,
		`"hello","hello!","!","1x","2","10","z","08"`,
		`"😀","a","b","a","没","!","alpha","", "0e"`,
		`PHP_INT_MAX,PHP_INT_MIN,1234567890,-72,0,77`,
	} {
		for _, sort := range []string{"usort", "uasort"} {
			t.Run(fmt.Sprint(i, sort), func(t *testing.T) {
				p := checkedPlan(t, `$a=[];$words=[`+keys+`];
                for($i=0;$i<55;++$i){$word=$words[$i%count($words)];
                $a['k'.$i]=$i%2?['k'=>$word,'n'=>$i%4,'id'=>$i]:['id'=>$i,'n'=>$i%4,'k'=>$word];}
                `+sort+`($a,fn($x,$y)=>($y['k']<=>$x['k'])?:($x['n']<=>$y['n']));return $a;`, "fields.comparator", true)
				got := sameExecution(t, p, php.Limits{}, nil)
				if got.diagnostic != "" {
					t.Fatal(got)
				}
				for _, n := range []int64{got.stats.Steps - 1, got.stats.Steps / 2, got.stats.Steps - 77} {
					sameExecution(t, p, php.Limits{MaxSteps: n}, nil)
				}
			})
		}
	}
}

func TestLocalReferenceProof(t *testing.T) {
	vals := make([]php.Value, 39)
	for i := range vals {
		vals[i] = php.Int(int64(i*17%31 - 15))
	}
	for i, c := range []struct {
		src   string
		match bool
	}{
		{`function changes($a){
            $s=0;$last=2;
            foreach($a as &$x){ if($x < -4 || $x > 9)$x=$last; $last=$x;$s+=$x; }
            unset($x);return $s+$a[10]*2+$a[27];}`, true},
		{`function changes($a){$s=2;foreach($a as $i=>&$x){if($i>9 && $x<= -3)$x=1;$s+=$x;}unset($x);return $s;}`, true},
		{`function changes($a){$s=0;foreach($a as &$x){++$x;$s+=$x;}unset($x);return $a[30]+$s;}`, true},
		{`function changes($a){foreach($a as &$x){$x+=5;} unset($x); return $a[28];}`, true},
		{`function changes($a){foreach($a as &$x){if($x>= -2){$x=12;}}unset($x);return $a[12];}`, true},
		{`function changes($a){foreach($a as &$x){++$x;} $x=12;return $a[38];}`, false},
		{`function changes($a){foreach($a as &$x){$x+=5;} unset($x);return $a;}`, false},
		{`function changes(&$a){foreach($a as &$x){++$x;}unset($x);return $a[0];}`, false},
		{`function changes($a){$copy=$a;foreach($a as &$x){++$x;}unset($x);return $copy[0];}`, false},
		{`function changes($a){$s=1;foreach($a as &$x){$x+=5;$s=$a[5];}unset($x);return $s;}`, false},
		{`function changes($a){global $s;foreach($a as &$x){$s=&$x;}unset($x);return 1;}`, false},
		{`function changes($a){foreach($a as &$x){if($x>1)break;++$x;}unset($x);return $a[0];}`, false},
		{`function changes($a){foreach($a as &$x){++$x;}unset($x);foreach($a as &$v){++$v;}return $v;}`, false},
		{`function changes($a){foreach($a as &$x){$s=function()use(&$x){return $x;};}unset($x);return $s();}`, false},
		{`function changes($a){foreach($a as &$x){echo $x;}unset($x);return $a[0];}`, false},
		{`function changes($a){foreach($a as &$x){$x+=$a;}unset($x);return $a[0];}`, false},
		{`function changes($a){foreach($a as &$a){++$a;}unset($a);return 3;}`, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := checkedPlan(t, c.src+"return changes($items);", "foreach.local-ref", c.match)
			pristine := php.List(vals...)
			inputs := map[string]php.Value{"items": pristine}
			ref := checkPlanBudget(t, p, inputs, i < 3)
			if c.match && ref.diagnostic != "" {
				t.Fatal(ref.diagnostic)
			}
			for _, x := range []php.Value{php.String("3"), php.Bool(true), php.Null(), php.List(), php.Int(math.MaxInt64), php.Float(-0.8)} {
				test := append([]php.Value(nil), vals...)
				test[33] = x
				inputs["items"] = php.List(test...)
				sameExecution(t, p, php.Limits{}, inputs)
			}
			for _, vm := range []*php.VM{php.New(), php.New(php.WithOptimizations(false))} {
				if !c.match {
					break
				}
				_, err := vm.Eval(ctx, c.src)
				must(t, err)
				for j := 0; j < 30; j++ {
					v, e := vm.Call(ctx, "changes", pristine)
					if e != nil || v.Kind() != php.KindInt {
						t.Fatal(v, e)
					}
				}
			}
			for j, pair := range pristine.Pairs() {
				if pair.Value != vals[j] {
					t.Fatal("modified host input", j)
				}
			}
		})
	}
}

func TestGuardedPrefix(t *testing.T) {
	vals := make([]php.Value, 34)
	for i := range vals {
		vals[i] = php.Int(int64(i*7%23 - 11))
	}
	for i, body := range []string{
		`if($i>17 && $x< -2)throw new Exception("invalid");`,
		`if($x>6 || $i>=15){echo $i;continue;}`,
		`if($x===5 && $i!==7){$s-=2;break;}`,
		`if($i>30){$s+=9; echo $x;}`,
		`if($x< -8 || $i>20){$s+=9;$items[$i]=6;}`,
		`if($i>50 && $x>200){echo "unexpected";}`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := checkedPlan(t, `$s=1; try { foreach($items as $i=>$x){`+body+`
            $s+=$x;} } catch (Exception $e){echo $e->getMessage(); $s+=$i;}
            finally { echo ":"; $s+=3; } return [$s,$x,$i,$items];`, "foreach.guarded-sum", true)
			in := map[string]php.Value{"items": php.List(vals...)}
			if ref := checkPlanBudget(t, p, in, i == 0); ref.diagnostic != "" {
				t.Fatal(ref)
			}
			for _, v := range []php.Value{php.String("-4"), php.Int(math.MaxInt64), php.Null(), php.Float(3.5)} {
				data := append([]php.Value(nil), vals...)
				data[13] = v
				in["items"] = php.List(data...)
				sameExecution(t, p, php.Limits{}, in)
			}
		})
	}
	for _, src := range []string{
		`$s=1;$x=&$s;`, `$s=1;$i=&$s;`, `$s=1;$x=&$i;`,
	} {
		p := checkedPlan(t, src+`foreach($items as $i=>$x){if($i>5 && $x!==2){echo 1;}$s+=$x;}return [$s,$x,$i];`, "foreach.guarded-sum", true)
		sameExecution(t, p, php.Limits{}, map[string]php.Value{"items": php.List(vals...)})
	}
}

func TestSuspendedStreams(t *testing.T) {
	rows := make([]php.Value, 44)
	for i := range rows {
		rows[i], _ = php.Array(php.Pair{Key: php.String("v"), Value: php.Int(int64(i%7 + 1))},
			php.Pair{Key: php.String("id"), Value: php.Int(int64(i%5 + 2))})
	}
	for i, tc := range []struct{ yield, setup, loop string }{
		{"if ($r['v'] > 2) yield $r['id']=>$r['v'];", "", "$s+=$k*$v; if (--$n===0) break;"},
		{"if ($r['v'] <= 5) yield $i=>$r['v']+1;", "", "if ($s>121) break; $s+=$v+$k;"},
		{"yield $r['v'];", "", "if ($s>=25) break; $s+=$v; if(--$n<3) break;"},
		{"yield $r['id']=>$r['v'];", "$n=1000;", "$s+=$k-$v; if (--$n<=1) break;"},
		{"yield $r['v'];", "$n=&$s;", "$s+=$v; if (--$n===0) break;"},
		{"yield $i=>$r['v'];", "$n=&$k;", "$s+=$v; if (--$n===0) break;"},
		{"if ($r['id'] !== 3) yield $r['id']=>$r['v'];", "$s=PHP_INT_MAX-32;", "$s+=$v*$k;"},
		{"yield $r['id']=>$r['v'];", "$n=PHP_INT_MIN;", "$s+=$v-$k; if (--$n===0) break;"},
		{"yield $i=>$r['v'];", "$s=&$v;", "$s+=$v+$k; if (--$n===0) break;"},
		{"yield $r['v'];", "$n=1;", "if($s>=1)break;$s+=$v;"},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			header := "foreach($a as $r)"
			if i == 1 || i == 5 || i == 8 {
				header = "foreach($a as $i=>$r)"
			}
			code := "function source($a){" + header + "{" + tc.yield + "} return 33;}" +
				"$s=1;$n=24;$g=source($items);" + tc.setup + "foreach($g as $k=>$v){" + tc.loop + "}" +
				"$out=[$s,$n,$k,$v,$g->valid(),$g->key(),$g->current()];" +
				"if($g->valid()){$out[]=$g->send(7);$out[]=$g->key();$g->next();$out[]=$g->current();}" +
				"while($g->valid())$g->next();$out[]=$g->getReturn();return $out;"
			p := checkedPlan(t, code, "foreach.stream", true)
			checkedPlan(t, code, "yield.rows", true)
			in := map[string]php.Value{"items": php.List(rows...)}
			if ref := checkPlanBudget(t, p, in, i < 2); ref.diagnostic != "" {
				t.Fatal(ref)
			}
			for _, x := range []php.Value{php.String("4"), php.Float(7.2), php.Int(math.MaxInt64), php.Bool(true), php.Null(), php.List()} {
				bad := append([]php.Value(nil), rows...)
				bad[18], _ = php.Array(php.Pair{Key: php.String("id"), Value: x}, php.Pair{Key: php.String("v"), Value: x})
				in["items"] = php.List(bad...)
				sameExecution(t, p, php.Limits{}, in)
			}
		})
	}
}

func TestLiteralMatchDispatch(t *testing.T) {
	for i, code := range []string{
		"return match($x){1,2=>7, '1'=>8, null=>9, false=>10,true=>11, 2=>12, default=>0};",
		"return match($x){'t','ok'=>'yes','f','bad'=>'no'};",
		"function noisy($n){echo $n;return 3;}return match($x){1=>noisy(2),2,3=>noisy(3),default=>noisy(4)};",
		"try{return match($x){1=>2,2=>1,3=>1/0,4=>20};} finally {echo 'done';}",
		"return match($x){1=>match($x){1=>2,2=>3},2=>true,default=>'end'};",
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := checkedPlan(t, code, "match.literals", true)
			for _, x := range []php.Value{php.Int(0), php.Int(1), php.Int(2), php.Int(3), php.String("1"), php.String("bad"), php.Bool(false), php.Bool(true), php.Null(), php.Float(1), php.List()} {
				checkPlanBudget(t, p, map[string]php.Value{"x": x}, true)
			}
		})
	}
	for _, code := range []string{
		"function f(){echo '!';return 2;}return match(3){1=>4,f()=>5,default=>6};",
		"return match(1){1.0=>8,1=>5,default=>6};",
		"return match(3){2,++$i=>42,default=>5};",
	} {
		sameExecution(t, checkedPlan(t, code, "match.literals", false), php.Limits{}, nil)
	}
}

func TestWeightedRows(t *testing.T) {
	rows := make([]php.Value, 27)
	for i := range rows {
		row := []php.Pair{{Key: php.String("c"), Value: php.Int(int64(i % 5))}, {Key: php.String("x"), Value: php.Int(int64(i * 2))}}
		if i%2 == 1 {
			row[1], row[0] = row[0], row[1]
		}
		var err error
		rows[i], err = php.Array(row...)
		must(t, err)
	}
	const pre = "enum E:int {case A=11;case B=17;case C=-3;} $s=0;"
	const arms = "1,2=>E::A,3=>E::B,default=>E::C"
	for i, tc := range []struct {
		init, arms, expr string
		plan             bool
	}{
		{"", arms, "$v->value*($x['x']+1)", true},
		{"", arms, "$x['x']-$v->value", true},
		{"", arms, "$v->value", true},
		{"", "0,2=>1,3=>17,4=>2,default=>0", "$v", true},
		{"", "0,2=>1,'3'=>17,4=>2,default=>0", "$v+$x['x']", true},
		{"$v=&$s;", arms, "$v->value", true},
		{"$x=&$s;", arms, "$v->value", true},
		{"$s=PHP_INT_MAX-55;", arms, "$v->value", true},
		{"", "0=>E::A,2=>E::B,default=>Missing::No", "$v->value", true},
		{"", "0=>E::A,2=>E::B,default=>E::None", "$v->value", true},
		{"", arms, "$v->name", false},
		{"", arms, "$x['x']++*$v->value", false},
		{"", "0=>E::A,2=>E::B", "$v->value", false},
		{"", "0,2=>1,3=>($s+=3),default=>0", "$v", false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := checkedPlan(t, pre+tc.init+"foreach($items as $x){$v=match($x['c']){"+tc.arms+"};$s+="+tc.expr+";}return [$s,$v,$x];", "foreach.match", tc.plan)
			in := map[string]php.Value{"items": php.List(rows...)}
			ref := checkPlanBudget(t, p, in, i < 2 || i == 3)
			if i < 5 && ref.diagnostic != "" {
				t.Fatal(ref)
			}
			for _, v := range []php.Value{php.Null(), php.Bool(true), php.String("2"), php.Float(1.5), php.Int(math.MaxInt64), php.List()} {
				data := append([]php.Value(nil), rows...)
				var err error
				data[10], err = php.Array(php.Pair{Key: php.String("x"), Value: v}, php.Pair{Key: php.String("c"), Value: v})
				must(t, err)
				in["items"] = php.List(data...)
				sameExecution(t, p, php.Limits{}, in)
			}
		})
	}
}

func TestNestedKeys(t *testing.T) {
	for _, init := range []string{
		"$a=['row'=>['key'=>3]];", "$a=['row'=>['key'=>[]]];", "$a=['row'=>['other'=>1,'key'=>'1']];",
		"$a=['row'=>'foo'];", "$a=['row'=>null];", "$a=['row'=>new stdClass];", "$a=[];",
		"$z=8;$a=['row'=>['key'=>&$z]];", "$a=['row'=>['key'=>1]];$a['row']['key']+=5;",
	} {
		for _, expr := range []string{"$a['row']['key']", "$a['row']['key'] ?? 12", "isset($a['row']['key'])"} {
			p := checkedPlan(t, init+"$v="+expr+";return [$v,$a];", "index.nested", true)
			checkPlanBudget(t, p, nil, true)
		}
	}
}

func TestGroupedMatch(t *testing.T) {
	var rows []php.Value
	for i := 0; i < 19; i++ {
		pairs := []php.Pair{
			{Key: php.String("kind"), Value: php.Int(int64(i % 4))},
			{Key: php.String("group"), Value: []php.Value{php.Int(-1), php.String("02"), php.String("2"), php.String("g")}[i%4]},
			{Key: php.String("units"), Value: php.Int(int64(i + 2))},
		}
		if i%2 == 0 {
			pairs[0], pairs[2] = pairs[2], pairs[0]
		}
		v, err := php.Array(pairs...)
		must(t, err)
		rows = append(rows, v)
	}
	const loop = `foreach($items as $v){
		$m=match($v['kind']){0,1=>2,2=>-3,default=>0};
		$key=$v['group'];
		$a[$key]=($a[$key]??7)+$m*$v['units'];
	}return [$a,$m,$key,$v];`
	in := map[string]php.Value{"items": php.List(rows...)}
	for i, src := range []string{
		"$a=[];" + loop,
		"$a=[];" + strings.Replace(loop, "+$m*$v['units']", "-$m", 1),
		"$a=[];" + strings.Replace(loop, "+$m*$v['units']", "+($v['units']-$m)", 1),
		"$a=[];$m=&$key;" + loop,
		"$a=[];$v=&$m;" + loop,
		"$a=[];$x=&$a;" + loop,
		"$a=[];$items[9]['units']=PHP_INT_MAX;" + loop,
		"$a=[];unset($items[10]['kind']);" + loop,
		"$a=[];$items[4]['group']=[];" + loop,
		"$a=[];$items[11]['units']='42';" + loop,
		`enum Weight:int{case A=3;case B=4;case C=9;}
		$a=[];foreach($items as $v){
			$m=match($v['kind']){0=>Weight::A,2=>Weight::B,default=>Weight::C};
			$key=$v['group'];
			$a[$key]=($a[$key]??0)+$m->value*$v['units'];
		}return [$a,$m->value,$key,$v];`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := checkedPlan(t, src, "foreach.match.group", true)
			checkPlanBudget(t, p, in, i == 0 || i == 10)
		})
	}
	for _, src := range []string{
		strings.Replace(loop, "$key=$v['group'];", "$m=$v['group'];", 1),
		strings.Replace(loop, "$a[$key]", "$m[$key]", -1),
		strings.Replace(loop, "$v['units']", "nextValue()", 1),
	} {
		checkedPlan(t, "$a=[];"+src, "foreach.match.group", false)
	}
}
