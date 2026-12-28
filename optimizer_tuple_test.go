package php_test

import (
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

const pairsScript = `function pairs($n){
    for($i=0;$i<$n;++$i){
        $v=2*$i;
        yield ($i+4)=>[$i,$v];
    }
    return 87;
}
`

func TestTupleVisibility(t *testing.T) {
	for i, tail := range []string{
		`$g=pairs(31);$a=[];foreach($g as $key=>[$x,$v]){$a[]=[$key,$x,$v];}return [$a,$g->getReturn()];`,
		`$g=pairs(31);$a=[];foreach($g as [$x,$v]){if($x%3==1){$a[]=$g->current();}}return $a;`,
		`$g=pairs(31);$a=[];foreach($g as $v){$a[]=$v;}return $a;`,
		`$g=pairs(31);$a=[];foreach($g as $key=>[$x,$v]){if($v==10)break;}
        $a=$g->current();$g->next();$s=$g->current();$s[0]=300;return [$key,$x,$v,$a,$s,$g->current()];`,
		`function nested(){return yield from pairs(15);} $a=[];$g=nested();
        foreach($g as [$x,$v]){$a[]=$g->current();}return [$a,$g->getReturn()];`,
		`function multi(){for($i=0;$i<27;++$i){$v=[$i];yield [$i,$v];}}$x=[];$a=[];
        foreach(multi() as [$n,$x]){$a[]=$x;$x[0]=99;}return $a;`,
		`function mixed(){yield ["x",10];yield [3];yield [1=>2,0=>7];yield ["q"=>3];yield [4,6];}
        $a=[];foreach(mixed() as $key=>[$x,$v]){$a[]=[$key,$x,$v];}return $a;`,
		`function nested(){yield [1,[2,3]];yield [4,[5,6]];}$a=[];foreach(nested() as [$x,[$n,$v]])$a[]=[$x,$n,$v];return $a;`,
		`function pair3(){for($i=0;$i<11;++$i)yield [$i,3,"test"];} $a=[];foreach(pair3() as [$x,,$v])$a[]=[$x,$v];return $a;`,
		`$a=[];$g=pairs(18);$s=&$x;foreach($g as $key=>[$x,$s]){$a[]=[$key,$x,$s];}return $a;`,
		`function gen(){try {for($i=0;$i<11;$i++)yield [$i,2];}finally{echo "done";}}
         $g=gen();$s=0;foreach($g as [$x,$v])$s+=$v;return $s;`,
		`$g=pairs(11);$a=[];foreach($g as [$x,$v]){if($v%4==0){$a[]=$g->send(1);}}return $a;`,
		`$a=[];foreach([[1,2],[3,4],[5,6]] as [$x,$v]) $a[]=[$v,$x];return $a;`,
		`$g=pairs(7);foreach($g as [$x,$v]){if($x==0){$s=$g->current();$s[0]=29;}}return $s;`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, err := php.Compile(pairsScript + tail)
			must(t, err)
			b, err := p.MarshalBinary()
			must(t, err)
			p, err = php.LoadProgram(b)
			must(t, err)
			if i == 0 {
				var dis strings.Builder
				must(t, p.Disassemble(&dis))
				if !strings.Contains(dis.String(), "[yield.tuple]") || !strings.Contains(dis.String(), "[foreach.unpack]") {
					t.Fatal(dis.String())
				}
			}
			got := sameExecution(t, p, php.Limits{}, nil)
			if got.diagnostic != "" {
				t.Fatal(got.diagnostic)
			}
			for k := int64(1); k <= got.stats.Steps; k += 19 {
				sameExecution(t, p, php.Limits{MaxSteps: k}, nil)
			}
			for k := int64(1); k <= got.stats.MemoryCharged; k += 337 {
				sameExecution(t, p, php.Limits{MaxMemory: k}, nil)
			}
			sameExecution(t, p, php.Limits{MaxArray: 1}, nil)
		})
	}
}

func TestYieldTupleExternalSnapshots(t *testing.T) {
	vm := php.New()
	gen, e := vm.Eval(ctx, pairsScript+`$g=pairs(34);foreach($g as [$x,$v]){if($x==2)break;}return $g;`)
	must(t, e)
	first, e := vm.CallMethod(ctx, gen, "current")
	must(t, e)
	saved := []php.Value{first}
	for {
		_, v, ok, e := vm.Next(ctx, gen)
		must(t, e)
		if !ok {
			break
		}
		saved = append(saved, v)
	}
	if len(saved) != 32 {
		t.Fatal("yielded values", len(saved))
	}
	for i, v := range saved {
		item, ok := v.Lookup(php.Int(1))
		if !ok || item != php.Int(int64(2*(i+2))) {
			t.Fatalf("snapshot %d = %v", i, item)
		}
	}
}
