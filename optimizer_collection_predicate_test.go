package php_test

import (
	"fmt"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestBuiltinCollectionPredicate(t *testing.T) {
	for i, tc := range []struct {
		callback string
		want     bool
	}{
		{`static fn($r)=>$r['qty']%2===0`, true},
		{`fn(array $r):bool=>$r['qty']>=4`, true},
		{`fn($r)=>$r[0]!==null`, true},
		{`fn($r)=>$r["name"]==="ok"`, true},
		{`static fn($r)=>$r['qty']%3!=1`, true},
		{`static fn(int $r):bool=>$r>=2`, true},
		{`static fn($r)=>$r%4===1`, true},
		{`fn($r)=>$r===false`, true},
		{`fn($r)=>$r['qty']%0===1`, false},
		{`fn($r)=>$r['qty']==$threshold`, false},
		{`fn(&$r)=>$r['qty']>0`, false},
		{`fn($r,$x=0)=>$r['qty']>=2`, false},
		{`fn($r):int=>$r['qty']>0`, false},
		{`fn($r)=>$r['qty']=='1'`, false},
		{`fn(array $r)=>$r===false`, false},
		{`fn($r)=>$r['qty']++>0`, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := `$threshold=2;$pick=` + tc.callback + `;
 $a=[['qty'=>2,0=>false,"name"=>"ok"],['name'=>'ok','qty'=>3,0=>1],['qty'=>4,0=>true],['qty'=>6],['qty'=>"2"],['z'=>null],['qty'=>null]];
 $n=8;$a[]=['qty'=>&$n];
 `
			if i >= 5 && i <= 7 {
				src += `$a=[1,2,3,4,PHP_INT_MIN,PHP_INT_MAX,1.5,"12",false,null,"str",[],true];`
			}
			p := checkedPlan(t, src+`$yes=array_filter($a,$pick);return [$yes,array_map($pick,$a),$a];`, "collection.predicate", tc.want)
			checkPlanBudget(t, p, nil, i == 0 || i == 6)
		})
	}
}
func TestBuiltinValuesAndCallbackCheckpoints(t *testing.T) {
	for i, expr := range []string{
		`array_values(array_map(static fn($r)=>$r['qty']%2===0,$a))`,
		`array_values(array_filter($a,static fn(array $r):bool=>$r['qty']>=2))`,
		`array_values(array_filter($a,'active'))`,
		`array_values(array_map(null,$a))`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := `function active($r){return $r['qty']<8;}function pick($a){return ` + expr + `;}
 $a=[];for($i=0;$i<16;$i++)$a[2*$i]=['qty'=>$i];
 try {for($i=0;$i<5;$i++){$v=pick($a);}}catch(LogicException $e){$i+=77;}
 return [$a,$v,$i];`
			p := checkedPlan(t, src, "array.values-input", true)
			for _, when := range []int32{2, 3, 4} {
				checkPolls(t, p, when, 4096, 7)
			}
		})
	}
}

func TestBuiltinValuesLongList(t *testing.T) {
	p := checkedPlan(t, `function copyValues($v){return array_values(array_map(static fn($x)=>$x+1,$v));}
 $out=copyValues($in);$out[0]=-1;return [$out[0],$in[0],count($out),$out[2048]];`, "array.values-input", true)
	items := make([]php.Value, 2049)
	for i := range items {
		items[i] = php.Int(int64(i))
	}
	input := map[string]php.Value{"in": php.List(items...)}
	ref := sameExecution(t, p, php.Limits{}, input)
	for _, n := range []int64{ref.stats.MemoryCharged - 1, ref.stats.MemoryCharged} {
		sameExecution(t, p, php.Limits{MaxMemory: n}, input)
	}
}
