package php_test

import (
	"fmt"
	php "github.com/AliceSync/go-php"
	"math"
	"strings"
	"testing"
)

func TestGroupAndCache(t *testing.T) {
	const prefix = `$a=[]; $items=[0,1,"1","01",4,2,"",0,"-0",-3,-5,"-5",4,"x","y","z",22,9,5,0,9,"x","0"];
    $rows=[]; foreach($items as $i=>$v)$rows[]=["g"=>$v,"n"=>$i+1,"p"=>$i%6]; `
	for i, tc := range []struct {
		src  string
		plan bool
	}{
		{`foreach($items as $v)$a[$v]=($a[$v]??0)+1;`, true},
		{`$a=["x"=>5,1=>null,9=>-3];foreach($items as $key=>$x){$a[$x]=($a[$x]??17)-4;}`, true},
		{`foreach($rows as $x){$v=$x["g"];$a[$v]=($a[$v]??-3)+$x["n"]*$x["p"];}`, false},
		{`foreach($rows as $key=>$x){$v=$x["g"];$a[$v]=($a[$v]??0)+$x["n"]*$x["p"];}`, true},
		{`foreach($rows as $key=>$x){$a[$key]=($a[$key]??20)-($x["n"]+$x["p"]*2);}`, true},
		{`$a[1]=9223372036854775807;foreach($items as $v)$a[$v]=($a[$v]??0)+1;`, true},
		{`$items[13]=false;$items[14]=null;foreach($items as $v)$a[$v]=($a[$v]??0)+12;`, true},
		{`$items[15]=[];foreach($items as $v)$a[$v]=($a[$v]??0)+12;`, true},
		{`$a=[0=>7,"x"=>"12"];$s=$a;foreach($items as $v)$a[$v]=($a[$v]??0)+2;`, true},
		{`$s=4;$a[0]=&$s;foreach($items as $v)$a[$v]=($a[$v]??0)+1;`, true},
		{`$s=&$a;foreach($items as $x)$s[$x]=($s[$x]??3)+7;`, true},
		{`$v=&$a;foreach($items as $v)$a[$v]=($a[$v]??0)+1;`, true},
		{`foreach($rows as $x){$v=$x["g"];$a[$v]=($a[$v]??0)+$x["n"]-3;}`, false},
		{`foreach($rows as $key=>$x){$v=$x["g"];$a[$v]=($a[$key]??0)+$x["n"];}`, false},
		{`foreach($items as $v)$a[$v]=($a[$v]??0)+(++$s);`, false},
		{`$v=&$x;foreach($rows as $x){$v=$x["g"];$a[$v]=($a[$v]??0)+1;}`, true},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, err := php.Compile(prefix + tc.src + `return [$a,$s,$v,$x,$key];`)
			must(t, err)
			b, err := p.MarshalBinary()
			must(t, err)
			p, err = php.LoadProgram(b)
			must(t, err)
			var dis strings.Builder
			must(t, p.Disassemble(&dis))
			if strings.Contains(dis.String(), "[foreach.group]") != tc.plan {
				t.Fatalf("unexpected selection for %s", tc.src)
			}
			ref := sameExecution(t, p, php.Limits{}, nil)
			for k := max(int64(1), ref.stats.Steps-410); k <= ref.stats.Steps; k += 11 {
				sameExecution(t, p, php.Limits{MaxSteps: k}, nil)
			}
			for k := max(int64(1), ref.stats.MemoryCharged-2250); k <= ref.stats.MemoryCharged; k += 207 {
				sameExecution(t, p, php.Limits{MaxMemory: k}, nil)
			}
		})
	}
}
func TestReadHints(t *testing.T) {
	for i, src := range []string{
		`$a=[["07"=>"a"],[7=>9,"07"=>8],null,["x"=>1],"abc"];$s=[];
        foreach($a as $x){$s[]=[$x["7"]??0,$x["07"]??4,$x[7]??5];}return $s;`,
		`class A{public const X=3; private const SECRET=4; public function v(){return A::SECRET;}}
        $o=new A();$s=0;for($i=0;$i<50;$i++)$s+=A::X+$o->v();return [$s,A::class];`,
		`class A{public const T=3;public static function f(){return static::T;}}
        class B extends A{public const T=4;} $s=0;for($i=0;$i<20;$i++)$s+=A::f()+B::f();return $s;`,
		`enum Stage {case A;case B;} $a=[];for($i=0;$i<20;$i++)$a[]=$i%2?Stage::A:Stage::B;
        $s=0;foreach($a as $v){if($v===Stage::B)$s++;}return [$s,$v===Stage::A];`,
		`$s=[];foreach($items as $v){$s[]=$v["value"]??null;}return $s;`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(src)
			must(t, e)
			entries := make([]php.Pair, 303)
			for j := range entries {
				entries[j] = php.Pair{Key: php.Int(int64(j)), Value: php.Int(int64(j))}
			}
			entries[299] = php.Pair{Key: php.String("value"), Value: php.Int(math.MaxInt64)}
			big, e := php.Array(entries...)
			must(t, e)
			in := map[string]php.Value{"items": php.List(big, big, php.List(), big)}
			ref := sameExecution(t, p, php.Limits{}, in)
			if ref.diagnostic != "" {
				t.Fatal(ref.diagnostic)
			}
			for k := int64(1); k < ref.stats.Steps; k += 29 {
				sameExecution(t, p, php.Limits{MaxSteps: k}, in)
			}
		})
	}
}
