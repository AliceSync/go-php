package php_test

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestBuiltinPairs(t *testing.T) {
	for i, tc := range []struct {
		src, plan string
		eligible  bool
	}{
		{`return strlen(sprintf('%03d:%s',-7,$s));`, "text.sprintf-length", true},
		{`return strlen(sprintf('%s%%:%022u',$s,-1));`, "text.sprintf-length", true},
		{`return strlen(sprintf('%02.1f',$s));`, "text.sprintf-length", false},
		{`$t=sprintf('%d:%s',1,$s);return [strlen($t),$t];`, "text.sprintf-length", false},
		{`return strlen(trim(string:$s));`, "text.trim-length", true},
		{`return strlen(rtrim($s));`, "text.trim-length", true},
		{`return strlen(ltrim($s));`, "text.trim-length", true},
		{`return strlen(trim($s," x"));`, "text.trim-length", false},
		{`namespace Sample; function trim($v){return 'shadow';}return strlen(trim($s));`, "text.trim-length", false},
		{`return implode(":",explode("-",trim(string:$s)));`, "text.trim-split", true},
		{`return strlen(implode(":",explode("--",ltrim($s))));`, "text.split-join-length", true},
		{`return strlen(implode("",explode("-",rtrim($s))));`, "text.trim-split", true},
		{`return strlen(implode(":",explode("-",$s)));`, "text.split-join-length", true},
		{`return strlen(implode("",explode("",trim($s))));`, "text.split-join-length", true},
		{`return strlen(implode("",explode("-",trim($s,"x"))));`, "text.trim-split", false},
		{`return implode("::",explode("-",$s));`, "text.split-join", true},
		{`return sprintf("%03d/%08s%%",15,implode("::",explode("-",trim($s))));`, "text.split-join-format", true},
		{`return sprintf("[%s]",implode("",explode("--",$s)));`, "text.split-join-format", true},
		{`return sprintf("%04d",implode("",explode("-",$s)));`, "text.split-join-format", false},
		{`return sprintf("%s",$s,implode("",explode("-",$s)));`, "text.split-join-format", false},
		{`return sprintf("%s/%s",$s,implode("",explode("-",$s)));`, "text.split-join-format", true},
		{`return implode("",explode("--",$s));`, "text.split-join", true},
		{`return implode("-",explode("",$s));`, "text.split-join", true},
		{`return implode("-",explode("a",$s,2));`, "text.split-join", false},
		{`return implode(array:explode(string:$s,separator:'-'),separator:'!');`, "text.split-join", false},
		{`try{return strlen(trim($s));}catch(TypeError $e){return 'caught';}`, "text.trim-length", false},
		{`return array_sum(array_filter([$s,0,'2',3,4,5,6,7,8]));`, "array.sum-input", true},
		{`return array_values(array_map(static fn($v)=>[$v],['x'=>$s,7=>8,-1=>10]));`, "array.values-input", true},
		{`$v=[$s,2,3,4];$out=array_values(array_map(null,$v));$out[1]=0;return [$out,$v];`, "array.values-input", true},
		{`$x=1;$a=['k'=>&$x,0,false,8];$r=array_values(array_filter($a));$r[0]=7;return [$x,$a,$r];`, "array.values-input", true},
		{`$v=array_filter([9=>'x',-1=>$s]);return [array_values($v),$v];`, "array.values-input", false},
		{`namespace X; function array_values($a){return $a;}return array_values(array_filter(['x'=>$s,7=>8]));`, "array.values-input", false},
		{`return array_sum(array_map(null,[$s,2,3,4,5,6,7,8]));`, "array.sum-input", true},
		{`$a=array_map(null,[$s,2,3,4,5,6,7,8]);return [array_sum($a),$a];`, "array.sum-input", false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := checkedPlan(t, tc.src, tc.plan, tc.eligible)
			for _, s := range []php.Value{php.Null(), php.Int(8), php.List(php.Int(1)), php.String(""), php.String(" plain "), php.String(" --a--\x00\xff\n-"), php.String(strings.Repeat("a-", 63)), php.String(strings.Repeat("a-", 64)), php.String(strings.Repeat("a-", 512))} {
				in := map[string]php.Value{"s": s}
				base := sameExecution(t, p, php.Limits{}, in)
				for _, mem := range []int64{1, 32, 64, 96, 128, 300, 500, 1234, base.stats.MemoryCharged - 1, base.stats.MemoryCharged} {
					if mem > 0 {
						sameExecution(t, p, php.Limits{MaxMemory: mem}, in)
					}
				}
				for _, size := range []int{1, 2, 3, 63} {
					sameExecution(t, p, php.Limits{MaxArray: size}, in)
				}
				for _, steps := range []int64{1, 2, 3, 5, 7, 12, 255, 256, 257, 259, 260, base.stats.Steps - 1, base.stats.Steps} {
					if steps > 0 {
						sameExecution(t, p, php.Limits{MaxSteps: steps}, in)
					}
				}
			}
		})
	}
}

func TestBuiltinColumnPrefix(t *testing.T) {
	for _, variant := range []string{
		`['id'=>9,'price'=>null]`,
		`['price'=>13,'id'=>9]`,
		`['id'=>9,'price'=>[]]`,
		`['id'=>2000,'price'=>'a']`,
		`['id'=>-1,'price'=>-99]`,
		`['price'=>3]`,
		`['id'=>7]`,
		`['id'=>0,'price'=>&$changed]`,
		`['id'=>'0','price'=>5.5]`,
		`['id'=>'raw','price'=>7]`,
		`['id'=>[],'price'=>7]`,
		`null`, `new stdClass()`, `$original[2]`,
	} {
		p, err := php.Compile(`$original=[]; for($i=0;$i<21;++$i)$original[]=['id'=>$i%11,'price'=>$i+3,''=>1];
		$changed=7;
		$original[$where]=` + variant + `;
		$rows=array_column($original,'price','id');$changed=100;
		return [$rows,array_column($original,'price'),array_column($original,'price',null),array_sum(array_column($original,'price','id'))];`)
		must(t, err)
		for _, at := range []int64{0, 1, 9, 20} {
			input := map[string]php.Value{"where": php.Int(at)}
			res := sameExecution(t, p, php.Limits{}, input)
			for _, delta := range []int64{-1, -3, -17, -33, 0} {
				sameExecution(t, p, php.Limits{MaxSteps: res.stats.Steps + delta}, input)
			}
		}
	}
	// Cross polling boundaries inside the projection and its fallback.
	p, err := php.Compile(`$rows=[];for($i=0;$i<300;$i++)$rows[]=['id'=>$i%121,'v'=>$i];return array_column($rows,'v','id');`)
	must(t, err)
	checkPolls(t, p, 2, 12288, 13)
}

func TestBuiltinJoinList(t *testing.T) {
	p, err := php.Compile(`return implode($sep,$values);`)
	must(t, err)
	for _, n := range []int{1, 2, 16, 17, 32, 127, 256, 512, 513} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			values := make([]php.Value, n)
			for i := range values {
				values[i] = php.String([]string{"ok", "中", "", "x\x00y"}[i%4])
			}
			for _, sep := range []string{"", ",", "\uFFFD", strings.Repeat(" ", 1024)} {
				in := map[string]php.Value{"values": php.List(values...), "sep": php.String(sep)}
				ref := sameExecution(t, p, php.Limits{}, in)
				for _, s := range []int64{1, 16, 127, 255, 256, 257, ref.stats.Steps - 1, ref.stats.Steps} {
					if s > 0 {
						sameExecution(t, p, php.Limits{MaxSteps: s}, in)
					}
				}
				sameExecution(t, p, php.Limits{MaxMemory: ref.stats.MemoryCharged - 1}, in)
				sameExecution(t, p, php.Limits{MaxMemory: ref.stats.MemoryCharged}, in)
			}
			for _, last := range []php.Value{php.String(strings.Repeat("A", 1024)), php.Int(1), php.Null(), php.List(php.Int(1))} {
				values[n-1] = last
				sameExecution(t, p, php.Limits{}, map[string]php.Value{"values": php.List(values...), "sep": php.String("-")})
			}
		})
	}
	p, err = php.Compile(`$rows=[];for($i=0;$i<300;$i++)$rows[]="row";return implode(":",$rows);`)
	must(t, err)
	checkPolls(t, p, 2, 4096, 1)
}

func TestBuiltinPairCheckpoints(t *testing.T) {
	for i, expr := range []string{
		`strlen(number_format(-999.125, 3, ".", " "))`,
		`sprintf("%03d:%s%%",3,number_format(-1234,2,"_","."))`,
		`strlen(sprintf("%015s",number_format(-1234567.095,2)))`,
		`strlen(sprintf("%128s/+%d",$x,77))`,
		`sprintf("%064d:%s",4,implode("::",explode("-",trim($x))))`,
		`sprintf("%33s%64d",$x,1)`,
		`sprintf("%03d:%s",4,implode("::",explode("-",trim($x))))`,
		`strlen(
    sprintf("SKU-%04d:%s%%",-15,$x))`,
		`strlen(
    trim(string:$x))`,
		`implode("'",
    explode("-",$x))`,
		`strlen(
    implode("😁",
      explode("-",
        trim($x))))`,
		`implode(" | ",
    explode("-",
      ltrim($x)))`,
		`array_sum(
    array_filter([2,0,7,3,-7,12,5,8,17],fn($v)=>$v%2))`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(`function run($x){return ` + expr + `;}
    $n=0;try{for($i=0;$i<26;$i++){$s=run(" a--b-x- ");$n++;}}catch(LogicException $e){$n+=43;}
    return [$n,$i,$s];`)
			must(t, e)
			checkPolls(t, p, 2, 4096, 1)
		})
	}
}

// Keep host inputs, published snapshots, reference cells and nested
// callbacks live across repeated reuse of a temporary result buffer.
func TestBuiltinPrivateResults(t *testing.T) {
	const source = `
 function copy_of($v) {return array_map(static fn($x)=>$x+1,$v);}
 function sum_of($v) {return array_sum(array_map(static fn($x)=>$x+1,$v));}
 function mapped($v){return array_sum(array_map(null,$v));}
 function filtered($v){return array_sum(array_filter($v));}
 function nested($v){
    return array_sum(array_map(static fn($n)=>$n+sum_of([0,1,2,3,4,5,6,7]),$v));
 }
 function aliasing(){
    $n=2;
    $a=[&$n,0,0,0,3,4,5,6];
    $s=filtered($a);
    $n=23;
    return $s*100+$a[0];
 }
 `
	p := checkedPlan(t, source, "array.sum-input", true)
	vm := php.New()
	ctx := context.Background()
	_, e := vm.Run(ctx, p)
	must(t, e)
	var values [64]php.Value
	for i := range values {
		values[i] = php.Int(int64(i))
	}
	input := php.List(values[:]...)
	saved, e := vm.Call(ctx, "copy_of", input)
	must(t, e)
	for i := 0; i < 128; i++ {
		for _, tc := range []struct {
			name string
			want int64
		}{
			{"sum_of", 2080}, {"mapped", 2016}, {"filtered", 2016}, {"nested", 4320},
		} {
			got, err := vm.Call(ctx, tc.name, input)
			if err != nil || got != php.Int(tc.want) {
				t.Fatalf("%s: %v %v", tc.name, got, err)
			}
		}
		got, e := vm.Call(ctx, "aliasing")
		if e != nil || got != php.Int(2023) {
			t.Fatal(got, e)
		}
	}
	for i, v := range values {
		x, ok := input.Lookup(php.Int(int64(i)))
		y, found := saved.Lookup(php.Int(int64(i)))
		if !ok || !found || v != x || y != php.Int(int64(i+1)) {
			t.Fatalf("corrupt entry %d: input %v snapshot %v", i, x, y)
		}
	}
}

func TestBuiltinSumViews(t *testing.T) {
	for i, tc := range []struct {
		expr     string
		eligible bool
	}{
		{`array_slice($a,-17,-3)`, true},
		{`array_values(array_reverse(array_slice($a,1,null,true)))`, true},
		{`array_reverse(array_values(array_reverse($a,true)))`, true},
		{`array_values($a)`, true},
		{`array_values($a,1)`, true},
		{`array_slice(array_reverse($a))`, true},
		{`array_reverse($a,1)`, true},
		{`array_reverse(array_slice($a,'1',2.5))`, true},
		{`array_slice($a,1,null,2)`, true},
		{`array_slice($a,2,"invalid")`, true},
		{`array_filter($a)`, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := checkedPlan(t, "return array_sum(\n"+tc.expr+");", "array.sum-view", tc.eligible)
			for _, n := range []int{0, 1, 7, 64, 255, 256, 513, 1023, 1024} {
				xs := make([]php.Value, n)
				for j := range xs {
					xs[j] = php.Int(int64(j%17 - 8))
				}
				in := map[string]php.Value{"a": php.List(xs...)}
				base := sameExecution(t, p, php.Limits{}, in)
				for _, mem := range []int64{32, 140, 1024, 1450, base.stats.MemoryCharged - 1, base.stats.MemoryCharged} {
					if mem > 0 {
						sameExecution(t, p, php.Limits{MaxMemory: mem}, in)
					}
				}
				for _, limit := range []int64{5, 63, 511, base.stats.Steps - 1, base.stats.Steps} {
					if limit > 0 {
						sameExecution(t, p, php.Limits{MaxSteps: limit}, in)
					}
				}
			}
			for _, src := range []string{
				"[1.2,1.2,3,5]", "[PHP_INT_MAX, 1, -1]", "[1, -1, PHP_INT_MIN]", "['key'=>2,0=>11,'v'=>-4]", "['12','13',false]", "['x'=>null,'y'=>3]", "[1,2,3,4,[5,6],7,8]", "null",
			} {
				q, e := php.Compile("$a=" + src + ";return array_sum(" + tc.expr + ");")
				must(t, e)
				sameExecution(t, q, php.Limits{}, nil)
			}
		})
	}
}

func TestBuiltinReductionBoundaries(t *testing.T) {
	p := checkedPlan(t, `$s=$initial;foreach($rows as $key=>$v){$s+=$v;}
        $r=array_reduce($rows,static fn($total,$v)=>$total+$v,$initial);
        return [$s,$key,$v,$r,array_sum($rows)];`, "foreach.reduce", true)
	for _, n := range []int{9, 31, 32, 33, 257, 1023, 1024, 1025} {
		input := make([]php.Value, n)
		for i := range input {
			input[i] = php.Int(0)
		}
		for _, pair := range [][2]php.Value{
			{php.Int(math.MaxInt64), php.Int(1)}, {php.Int(math.MinInt64), php.Int(-1)},
			{php.Int(math.MaxInt32), php.Int(math.MinInt32)}, {php.String("4"), php.Float(2.5)},
		} {
			i := min(n-2, 31)
			input[i], input[i+1] = pair[0], pair[1]
			values := map[string]php.Value{"initial": php.Int(0), "rows": php.List(input...)}
			got := sameExecution(t, p, php.Limits{}, values)
			for _, limit := range []int64{1, 31, 255, 256, 257, got.stats.Steps - 1} {
				sameExecution(t, p, php.Limits{MaxSteps: limit}, values)
			}
		}
	}
}

func TestBuiltinSumCheckpoints(t *testing.T) {
	p := checkedPlan(t, `function selected($a){
  return array_sum(
    array_values(
      array_reverse(
        array_slice($a, 5, 316))));
 }
 $a=[];
 for($i=0;$i<327;$i++)$a[]=$i;
 try{$n=selected($a);}catch(LogicException $e){$n=-1;}
 return $n;`, "array.sum-view", true)
	for _, when := range []int32{10, 11, 12, 13, 14, 15} {
		checkPolls(t, p, when, 8192, 5)
	}
}

func TestBuiltinCallbackBatches(t *testing.T) {
	for i, expr := range []string{
		`array_map(static fn(int $x):int=>$x*3-1,$a)`,
		`array_filter($a,static fn($x)=>$x%3)`,
		`array_sum(array_filter($a,static fn($x)=>$x%2))`,
		`array_reduce($a,static fn(int $sum,int $x):int=>$sum+$x,5)`,
		`array_reduce($a,static fn($sum,$x)=>$x+$sum,-2)`,
		`array_reduce($a,static fn($sum,$x)=>$sum+$sum,1)`,
		`array_reduce($a,static fn($sum,$x)=>$sum-$x,1)`,
		`array_reduce($a,static fn($sum,$x)=>$x*3+$sum,7)`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(`function compute($a){return ` + expr + `;}
             $a=[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32];
             $v=null;try{for($i=0;$i<3;$i++)$v=compute($a);}catch(LogicException $e){$i+=45;}
             return $v;`)
			must(t, e)
			for _, when := range []int32{2, 3, 4} {
				checkPolls(t, p, when, 4096, 3)
			}
			for _, x := range []string{"PHP_INT_MAX", "PHP_INT_MIN", "2.5", "'7'", "null", "'x'", "false", "[1]", "9"} {
				src := `$a=[];for($i=0;$i<18;++$i){$a['row'.$i]=$i;}
                     $a['ref']=&$i;$a['other']=` + x + `;
                     for($n=0;$n<19;++$n)$a[]=$n;
                     $s=` + expr + `; $i=55;return [$s,$a];`
				q, e := php.Compile(src)
				must(t, e)
				sameExecution(t, q, php.Limits{}, nil)
			}
		})
	}
}

func TestBuiltinNumberOperand(t *testing.T) {
	for i, tc := range []struct {
		expr     string
		label    string
		eligible bool
	}{
		{`strlen(number_format($v))`, "text.number-length", true},
		{`strlen(number_format($v,$p,$dot,$sep))`, "text.number-length", true},
		{`sprintf("[%08d:%12s]%%",-7,number_format($v,$p,$dot,$sep))`, "text.number-format", true},
		{`strlen(sprintf("%u%% %s/%015s",-9,"x",number_format($v,$p,$dot,$sep)))`, "text.number-format", true},
		{`sprintf("%128s",number_format($v,$p))`, "text.number-format", true},
		{`sprintf("%03d",number_format($v))`, "text.number-format", false},
		{`strlen(number_format(num:$v,decimals:$p))`, "text.number-length", false},
		{`strlen(number_format($v,2,$dot,$sep,9))`, "text.number-length", false},
		{`strlen(number_format())`, "text.number-length", false},
		{`strlen(sprintf("%s",number_format($v,$p,null,null)))`, "text.number-format", true},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := checkedPlan(t, "return "+tc.expr+";", tc.label, tc.eligible)
			values := []php.Value{php.Int(0), php.Int(-1), php.Int(-950), php.Int(1000), php.Int(-9223372036854775808), php.Int(9223372036854775807),
				php.Float(1.005), php.Float(-0.001), php.Float(9.5), php.Float(-99.995), php.Float(999.999999),
				php.Float(math.Nextafter(1000, 0)), php.Float(math.Nextafter(1e16, 0)), php.Float(9007199254740992), php.Float(1.23e300), php.Float(math.Inf(1)), php.Float(math.NaN()), php.String("42"), php.Null(), php.List()}
			for _, v := range values {
				for j, prec := range []int64{-20, -19, -2, 0, 1, 2, 19, 32, 33, 1200} {
					sep := []php.Value{php.String(","), php.String(""), php.Null(), php.String("字"), php.Int(7), php.String(strings.Repeat("a", 128)), php.String(strings.Repeat("b", 129)), php.List()}[j%8]
					in := map[string]php.Value{"v": v, "p": php.Int(prec), "dot": php.String("\x00·"), "sep": sep}
					base := sameExecution(t, p, php.Limits{}, in)
					for _, mem := range []int64{32, 64, 128, 164, base.stats.MemoryCharged - 1, base.stats.MemoryCharged} {
						if mem > 0 {
							sameExecution(t, p, php.Limits{MaxMemory: mem}, in)
						}
					}
				}
			}
		})
	}
	for _, src := range []string{
		`$s=number_format($n,2);return [strlen($s),$s];`,
		`namespace App; function number_format($x){return 'alt';}return strlen(number_format($n));`,
		`namespace App; function strlen($x){return 3;}return strlen(\number_format($n));`,
	} {
		p := checkedPlan(t, src, "text.number-length", false)
		sameExecution(t, p, php.Limits{}, map[string]php.Value{"n": php.Int(141)})
	}
}

func TestBuiltinFormatPlan(t *testing.T) {
	for i, tc := range []struct {
		form     string
		eligible bool
	}{
		{"%s", true}, {"%u", true}, {"%018d", true}, {"%03s", true}, {"%128d", true}, {"%129d", false},
		{"a%%b%08d/%s/%013u", true}, {"%d-x-%u%%%s%%", true}, {"%s%s%s%s%s%s%s%s", true},
		{"%s%s%s%s%s%s%s%s%s", false}, {"%s%-3s", false}, {"%1$d", false}, {"%.*s", false},
		{"%999999999999d", false}, {"%" + strings.Repeat("0", 161) + "d", false}, {"%1.1f", false},
		{"%", false}, {"%q", false}, {"%03d%", false}, {"%+d", false}, {"%%", false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			args := []string{"$n", "$s", "$m", "$s", "$s", "$s", "$s", "$s", "$s"}
			// Give the parser exactly one test value per non-literal field.
			num := strings.Count(strings.ReplaceAll(tc.form, "%%", ""), "%")
			if strings.HasPrefix(tc.form, "%s") || tc.form == "%03s" {
				args[0] = "$s"
			}
			if i == 7 {
				args[1], args[2] = "$m", "$s"
			}
			if i == 8 {
				args[2] = "$s"
			}
			src := "return sprintf('" + tc.form + "'," + strings.Join(args[:max(1, num)], ",") + ");"
			p := checkedPlan(t, src, "text.sprintf", tc.eligible)
			for _, x := range []php.Value{php.Int(-1), php.Int(0), php.Int(17), php.Int(-9223372036854775808), php.Int(9223372036854775807), php.String("-2"), php.Float(5), php.Null()} {
				for _, s := range []string{"", "x", "\x00ré\xff", strings.Repeat("z", 1030)} {
					in := map[string]php.Value{"n": x, "s": php.String(s), "m": php.Int(-1)}
					ref := sameExecution(t, p, php.Limits{}, in)
					for _, n := range []int64{32, 63, 97, 128, 185, ref.stats.MemoryCharged - 1, ref.stats.MemoryCharged} {
						if n > 0 {
							sameExecution(t, p, php.Limits{MaxMemory: n}, in)
						}
					}
					for _, steps := range []int64{1, 3, 5, 8, 256, 259, 261, 266} {
						sameExecution(t, p, php.Limits{MaxSteps: steps}, in)
					}
				}
			}
		})
	}
	// A preceding literal in a reused temporary register never proves
	// that the actual format still has the same bytes.
	p, err := php.Compile(`$x=sprintf("%06d",42);return sprintf($fmt,3);`)
	must(t, err)
	for _, fmtStr := range []string{"%x", "%s", "%06d", "%1$05d", "%q", ""} {
		sameExecution(t, p, php.Limits{}, map[string]php.Value{"fmt": php.String(fmtStr)})
	}
	p = checkedPlan(t, `function show($n){return sprintf("[%08d]%% %s",$n,"提示");}
     try{for($i=0;$i<35;++$i)$s=show($i);}catch(LogicException $e){$i=-1;}return $s;`, "text.sprintf", true)
	checkPolls(t, p, 2, 2048, 1)
}
