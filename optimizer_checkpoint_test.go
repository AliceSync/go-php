package php_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Trigger on the first poll after entry. For each possible alignment
// with the 256-step boundary, compare the point of interruption, the
// catch target, observable assignments, and the exact budget consumed.
func TestBatchedCheckpoints(t *testing.T) {
	for name, src := range map[string]string{
		"sum":     `$s=0;try{for($i=1;$i<=24;$i++)$s+=$i*2;}catch(LogicException $e){$s+=17;}return $s;`,
		"append":  `$s=[];try{for($i=0;$i<19;$i++)$s[]=$i%4;}catch(LogicException $e){$s[]=87;}return $s;`,
		"period":  `$s=0;try{foreach([1,2,3,4,5,6,7,8,9] as $k=>$v)$s+=$k%3===1?$v*5-2:$v*3;}catch(LogicException $e){$s+=90;}return $s;`,
		"each":    `$s=0;try{foreach([1,2,3,4,5,6,7,8] as $key=>$v)$s+=$v;}catch(LogicException $e){$s+=520;}return $s;`,
		"linear":  `$s=4;try{foreach([5,7,11,9,4,6,2,1] as $key=>$v)$s+=$v*7-19;}catch(LogicException $e){$s+=71;}return [$s,$key,$v];`,
		"method":  `class Rate{function __construct(private int $k){}function line(int $v):int{return $v*$this->k-19;}}$r=new Rate(7);$s=4;try{foreach([5,7,11,9,4,6,2,1] as $key=>$v)$s+=$r->line($v);}catch(LogicException $e){$s+=81;}return [$s,$key,$v];`,
		"nested":  `$s=0;try{foreach([["x"=>1],["x"=>2],["x"=>3],["x"=>4],["x"=>5]] as $key=>$v)$s+=$v["x"];}catch(LogicException $e){$s+=40;}return $s;`,
		"stream":  `function lines(){for($i=0;$i<19;$i++)yield $i*3;}$s=0;try{foreach(lines() as $key=>$v)$s+=$v;}catch(LogicException $e){$s+=45;}return $s;`,
		"handler": `function rows(){foreach([1,2,3,4,5,6,7,8] as $k=>$v)yield [$k,$v];}$s=0;try{foreach(rows() as [$x,$v]){$s+=$v;}}catch(LogicException $e){$s+=200;}return $s;`,
		"filter":  `$s=0;try{foreach([1,2,3,4,5,6,7,8] as $x)if($x>1)$s+=$x;}catch(LogicException $e){$s+=65;}return $s;`,
		"counter": `$s=0;try{foreach(["red","blue","red","black","blue","red","green"] as $x){$v[$x]=($v[$x]??0)+1;}}catch(LogicException $e){$s+=1;}return $s;`,
		"repeat":  `$s="";try{for($i=0;$i<20;$i++)$s.="a";}catch(LogicException $e){$s.="C";}return $s;`,
		"list":    `$s=0;try{$x=[1,2,3,4];$s=1;}catch(LogicException $e){$s=2;}return $s;`,
		"keyed":   `$s=0;try{$x=["a"=>11,"b"=>12,"c"=>13];$s=1;}catch(LogicException $e){$s=2;}return $s;`,
		"concat":  `$s="";$x="a";$v=2;try{$s.=$x.":".$v.",".$x."!";$s.="x";}catch(LogicException $e){$s.="C";}return $s;`,
		"yield":   `function rows(){yield ["sku",2];yield ["qty",3];} $s=0;try{foreach(rows() as $key=>[$x,$v]){$s+=$v;}}catch(LogicException $e){$s+=55;}return $s;`,
		"unpack":  `$s=0;try{foreach([[2,3],[4,5]] as [$x,$v]){$s+=$v;}}catch(LogicException $e){$s+=100;}return $s;`,
		"alias":   `$s=0;$v=&$key;try{foreach([2,3,5,7] as $key=>$v)$s+=$v+$key;}catch(LogicException $e){$s+=20;}return $s;`,
		"cursor":  `function rows(){yield "a"=>[2];yield "b"=>[3];}$s=0;try{foreach(rows() as $key=>$v){$x=$v;$v[0]+=5;$s+=$v[0]+$x[0];}}catch(LogicException $e){$s+=200;}return $s;`,
		"moves":   `$s=0;try{foreach([2,5,7] as $key=>$v){$x=$v;$s+=$x;}}catch(LogicException $e){$s+=100;}return $s;`,
	} {
		t.Run(name, func(t *testing.T) {
			p, err := php.Compile(src)
			must(t, err)
			image, err := p.MarshalBinary()
			must(t, err)
			loaded, err := php.LoadProgram(image)
			must(t, err)
			for _, program := range []*php.Program{p, loaded} {
				checkPolls(t, program, 2, 1024, 1)
			}
		})
	}
}

func TestSeriesCheckpoints(t *testing.T) {
	for name, op := range map[string]string{"identity": "$i", "scale": "$i*2", "affine": "$i*3-9", "remainder": "($i*3+9)%8", "period": "($i*3+99)%19"} {
		t.Run(name, func(t *testing.T) {
			p, e := php.CompileFile("loop.php", `$s=-4;
	try{
		for ($i=-9;$i<323;$i++) {
			$s+=`+op+`;
		}
	} catch (LogicException $e){
		$s+=7;
	}
	return [$s,$i];`)
			must(t, e)
			var out strings.Builder
			must(t, p.Disassemble(&out))
			if !strings.Contains(out.String(), "[range.reduce]") {
				t.Fatal(out.String())
			}
			for _, when := range []int32{2, 3, 4, 6, 10, 15} {
				checkPolls(t, p, when, 8192, 3)
			}
		})
	}
}

func TestStreamCheckpoints(t *testing.T) {
	for name, op := range map[string]string{"identity": "$i", "scale": "$i*3", "affine": "$i*3-8", "remainder": "($i*3+8)%7", "period": "($i*3+99)%19"} {
		for _, key := range []string{"", "$key=>"} {
			t.Run(name+key, func(t *testing.T) {
				p := checkedPlan(t, `function source($hi){
    for ($i=-9;$i<=$hi;$i++){
        yield `+op+`;
    }
}
$gen=source(269);
$s=683;
try{
    foreach ($gen as `+key+`$v){
        $s+=$v;
    }
}catch(LogicException $e){
    $s+=99;
    if($gen->valid()) {
        $x=[$gen->key(),$gen->current()];
        $gen->next();
        $x[]=$gen->current();
    }
}
return [$s,$x??null];`, "foreach.reduce", true)
				for _, when := range []int32{2, 3, 4, 6, 10, 15} {
					checkPolls(t, p, when, 8192, 3)
				}
			})
		}
	}
}

func TestIntegerCheckpoints(t *testing.T) {
	for _, expr := range []string{"$v", "$v*1+0", "$v*$scale+$bias"} {
		t.Run(expr, func(t *testing.T) {
			p := checkedPlan(t, `$s=0;$scale=1;$bias=0;
    $a=[`+strings.Repeat("23,", 144)+`];
    try {
        foreach ($a as $key=>$v) {
            $s+=`+expr+`;
        }
    }catch (LogicException $e) {
        $s+=11;
    }
    return $s;`, "foreach.reduce", true)
			for _, when := range []int32{3, 4, 5, 6, 7, 8} {
				checkPolls(t, p, when, 4096, 7)
			}
		})
	}
}

func TestAppendCheckpoints(t *testing.T) {
	for _, op := range []string{"$i", "$i*3-28", "($i*29+500)%31", "($i*7-140)%21"} {
		t.Run(op, func(t *testing.T) {
			p := checkedPlan(t, `$s=[4,-9];
try {
    for ($i=-9;$i<345;$i++) {
        $s[]=`+op+`;
    }
} catch (LogicException $e) {
    $s[]=-7;
}
return count($s);`, "range.append", true)
			for _, when := range []int32{2, 5, 10, 13} {
				checkPolls(t, p, when, 8192, 13)
			}
		})
	}
}

func checkPolls(t *testing.T, program *php.Program, when int32, start, stride int64) {
	t.Helper()
	for _, inject := range []bool{false, true} {
		for limit := start; limit < start+256; limit += stride {
			want := pollSample(t, program, when, limit, inject, false)
			got := pollSample(t, program, when, limit, inject, true)
			if got != want {
				t.Fatalf("limit=%d inject=%v check=%d\n got %+v\nwant %+v", limit, inject, when, got, want)
			}
		}
	}
}

func pollSample(t *testing.T, program *php.Program, when int32, limit int64, inject, fast bool) observation {
	t.Helper()
	vm := php.New(php.WithOptimizations(fast), php.WithLimits(php.Limits{MaxSteps: limit}))
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	trigger := &checkpointContext{Context: c, when: when, fire: func() {
		if !inject {
			cancel()
			return
		}
		must(t, vm.InjectError(php.Throw("LogicException", "stop", 81, nil)))
	}}
	v, e := vm.Run(trigger, program)
	if e != nil && !errors.Is(e, context.Canceled) && !errors.Is(e, php.ErrorKind("LogicException")) {
		t.Fatal(limit, e)
	}
	stats, err := vm.LastStats()
	must(t, err)
	var b strings.Builder
	encode(v, &b)
	for _, k := range []string{"s", "x", "key", "v", "i"} {
		if x, ok := vm.Get(k); ok {
			b.WriteString(k + "=")
			encode(x, &b)
		}
	}
	return observation{b.String(), fmt.Sprintf("%v, %v, checks %d", e, lastError(t, vm), trigger.checks.Load()), stats}
}

type checkpointContext struct {
	context.Context
	when   int32
	checks atomic.Int32
	fire   func()
}

func (c *checkpointContext) Err() error {
	if c.checks.Add(1) == c.when {
		c.fire()
	}
	return c.Context.Err()
}

// Generate only bounded loops from fixed templates. Mix signed input,
// overflow, modular periods and nontrivial checkpoint alignments. The
// reference run uses the same code with optional optimizations disabled.
func FuzzLoopCheckpoints(f *testing.F) {
	for kind := range uint8(8) {
		f.Add(kind, int16(-9), uint16(349), int32(19), int64(183), uint16(31), uint8(4), uint16(185))
		f.Add(kind, int16(0), uint16(259), int32(1), int64(0), uint16(8), uint8(10), uint16(0))
		f.Add(kind, int16(5), uint16(95), int32(-3), int64(9223372036854775797), uint16(17), uint8(2), uint16(99))
	}
	f.Fuzz(func(t *testing.T, kind uint8, lo int16, width uint16, scale int32, bias int64, mod uint16, poll uint8, steps uint16) {
		n := int(width%960) + 1
		init := fmt.Sprintf(`$lo=%d;$hi=%d;$scale=%d;$bias=%d;$mod=%d;$s=0;`, lo, int(lo)+n, scale, bias, max(mod, 1))
		expr := `$i*$scale+$bias`
		if kind&1 != 0 {
			expr = "(" + expr + ")%$mod"
		}
		var body string
		switch kind / 2 % 4 {
		case 0:
			body = `for($i=$lo;$i<$hi;$i++) {
    $s+=` + expr + `;
}`
		case 1:
			body = `$s=[];
for($i=$lo;$i<$hi;$i++) {
    $s[]=` + expr + `;
}`
		case 2:
			init += `function loopgen($lo,$hi,$scale,$bias,$mod) {
    for($i=$lo;$i<$hi;$i++) {
        yield ` + expr + `;
    }
}`
			body = `$g=loopgen($lo,$hi,$scale,$bias,$mod);
foreach($g as $key=>$v) {
    $s+=$v;
}`
		case 3:
			op := []string{"===", "!=="}[kind&1]
			init += `enum Weight:int { case A=7; case B=-4; }
function rates($lo,$hi,$bias,$mod,$target) {
    for($i=$lo;$i<$hi;$i++) {
        yield ($i+$bias)%$mod ` + op + ` $target ? Weight::A : Weight::B;
    }
}`
			body = `$s=$bias;
foreach(rates($lo,$hi,$bias,$mod,$scale) as $key=>$v) {
    $s+=$v->value;
}`
		}
		p, e := php.CompileFile("interrupt.php", init+`
try {
`+body+`
} catch(LogicException $e) {
    $x=81;
}
return $x??0;`)
		must(t, e)
		checkPolls(t, p, 2+int32(poll%72), 32768+int64(steps), 256)
	})
}
