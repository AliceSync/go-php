package php_test

import (
	"fmt"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestArrayLiteral(t *testing.T) {
	for i, c := range []struct {
		code string
		plan bool
	}{
		{`[$v,$w,true,null,42,3.5,"",$unknown]`, true},
		{`["00"=>$v, 0=>$v, 3=>$w, "tag"=>null]`, true},
		{`["-0"=>1,"+1"=>2,"07"=>3,1=>4]`, true},
		{`[7=>true,9223372036854775807=>$w]`, true},
		{`[1=>$w,0=>$v]`, true},
		{`[0=>$w,1=>$v]`, true},
		{`["a"=>1,"b"=>2,"c"=>3,"d"=>4,"e"=>5,"f"=>6,"g"=>7,"h"=>8]`, true},
		{`[1=>1,"1"=>2]`, false},
		{`["sku"=>$v,"sku"=>$w]`, false},
		{`[false=>$w,0=>null]`, false},
		{`[$v,5=>$w]`, false},
		{`[$v=>1,$w=>2]`, false},
		{`[$v,&$w]`, false},
		{`[$v,$w++]`, false},
		{`[...$data]`, false},
		{`[1,2,3,4,5,6,7,8,9]`, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := `$v=3;$w=4;$x=` + c.code + `;$old=$x;$x[]=13;$x['new']=14;echo count($old);return $x;`
			p := checkedPlan(t, src, "array.literal", c.plan)
			in := map[string]php.Value{"data": php.List(php.Int(1))}
			checkPlanBudget(t, p, in, true)
			for n := 1; n <= 10; n++ {
				sameExecution(t, p, php.Limits{MaxArray: n}, in)
			}
		})
	}
}

func TestArrayLiteralSharing(t *testing.T) {
	p := checkedPlan(t, `
		$alias=&$v;
		$rows=[];
		for($i=0;$i<20;++$i) {
			$row=['v'=>$alias,'i'=>$i];
			$row['v'][0]=$i;
			$rows[]=$row;
			$alias[0]=$i+1;
		}
		return [$v,$rows];`, "array.literal", true)
	checkPlanBudget(t, p, map[string]php.Value{"v": php.List(php.Int(-1))}, true)
}

func TestAppendHintPreservesSemantics(t *testing.T) {
	for i, body := range []string{
		`foreach($in as $v) $out[]=$v;`,
		`foreach($in as $v) { $out[]=$v; if($v>0)break; }`,
		`foreach($in as $v) { if ($v==1)continue; $out[]=$v; }`,
		`foreach($in as $v) { $snap=$out; $out[]=$v; }`,
		`$out=$in; foreach($out as $v)$out[]=$v;`,
		`$out[-7]=1;unset($out[-7]);foreach($in as $v)$out[]=$v;`,
		`$old=&$out;foreach($in as $v){$old[]=$v; $out[]=$v;}`,
		`foreach($in as $v){ foreach($in as $w){$out[]=$w+$v;} }`,
		`function gen($a){yield from $a;} foreach(gen($in) as $v)$out[]=$v;`,
		`foreach($in as &$v) { $out[]=$v; $v+=1; }`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := `$out=[];` + body + `return [$out,$snap,$old,$in];`
			p, err := php.Compile(src)
			must(t, err)
			b, err := p.MarshalBinary()
			must(t, err)
			p, err = php.LoadProgram(b)
			must(t, err)
			for _, n := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 128, 256, 257} {
				rows := make([]php.Value, n)
				for i := range rows {
					rows[i] = php.Int(int64(i + 1))
				}
				input := map[string]php.Value{"in": php.List(rows...)}
				if n <= 10 {
					checkPlanBudget(t, p, input, n == 4)
				} else {
					for _, limits := range []php.Limits{{}, {MaxMemory: 65536}, {MaxMemory: 1 << 18}, {MaxSteps: 50}} {
						sameExecution(t, p, limits, input)
					}
				}
				sameExecution(t, p, php.Limits{MaxArray: max(n, 1)}, input)
			}
		})
	}
}
