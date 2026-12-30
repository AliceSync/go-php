package php_test

import (
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestLocalArrayReaders(t *testing.T) {
	for i, tc := range []struct {
		body string
		plan bool
	}{
		{`$a=array_column($v,'n','id');return array_sum($a)+array_key_first($a)-array_key_last($a);`, true},
		{`$a=array_slice($v,0,7);return array_sum($a);`, true},
		{`$a=array_reverse($v);return implode(":",$a);`, true},
		{`$a=[];foreach($v as $x)$a[]=trim($x);return implode($a);`, true},
		{`$a=[];foreach($v as $i=>$x)$a[]=sprintf("%d:%s",$i,$x);return implode("|",$a);`, true},
		{`$a=[];foreach($v as $x){if($x)$a[]=$x;}return array_sum($a);`, true},
		{`$a=[];foreach($v as $x)$a[]=$x;return array_key_last($a);`, true},
		{`$a=[];foreach($v as $x)$a[]=$x;return array_sum($a)+array_sum($v);`, false},
		{`return array_sum($v);`, false},
		{`$a=array_column($v,'n');return $a;`, false},
		{`$a=array_reverse($v);$b=$a;return array_sum($a);`, false},
		{`$a=[];$b=&$a;$a[]=7;return array_sum($a);`, false},
		{`$a=[];foreach($v as &$x)$a[]=$x;return array_sum($a);`, false},
		{`$a=[];$a[]=2;return implode(array:$a);`, false},
		{`$a=[];foreach($v as $x)$a[]=$x;return $v?array_sum($a):0;`, false},
		{`$a=[];$a[]=1;try{return array_sum($a);}finally{$a[]=9;}`, false},
		{`$a=[];$a[]=5;return array_values($a);`, false},
		{`$a=[];foreach($v as $x)$a[]=$x;$z=array_sum($a);$a[]=3;return [$a,$z];`, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := checkedPlan(t, `function readRows($v){`+tc.body+`} return readRows($input);`, "array.local-read", tc.plan)
			rows := []php.Value{php.Int(13), php.Int(-8), php.Int(0), php.String("7"), php.String("2 ")}
			if strings.Contains(tc.body, "array_column") {
				var err error
				for i := range rows {
					rows[i], err = php.Array(php.Pair{Key: php.String("id"), Value: php.Int(int64(i % 3))}, php.Pair{Key: php.String("n"), Value: rows[i]})
					must(t, err)
				}
			}
			input := map[string]php.Value{"input": php.List(rows...)}
			checkPlanBudget(t, p, input, tc.plan)
			for _, n := range []int{5, 6} {
				sameExecution(t, p, php.Limits{MaxArray: n}, input)
			}
		})
	}
}

func TestLocalArrayOwnership(t *testing.T) {
	for _, src := range []string{
		`function f(&$v){$a=array_reverse($v);return array_sum($a);}`,
		`function f($v){$a=[];$a[]=2;global $x;$x=&$a;return implode("",$a);}`,
		`function f($v){$a=[];$a[]=1;$cb=function()use(&$a){$a[]=1;};return array_sum($a);}`,
		`function f($v){$a=[];$a[]=1;yield $a;return array_sum($a);}`,
		`namespace N;function f($v){$a=[];$a[]=1;return array_sum($a);}`,
	} {
		checkedPlan(t, src, "array.local-read", false)
	}

	p := checkedPlan(t, `
 function copyRows($rows){$a=array_reverse($rows);return $a;}
 function total($rows){$a=array_reverse($rows);return array_sum($a);}
 function words($rows){$a=[];foreach($rows as $n)$a[]=sprintf("%d",$n);return implode(",",$a);}
 $a=copyRows($input);$x=words($input);$n=total($input);$v=words([0,1,2]);return [$a,$x,$n,$v];`, "array.local-read", true)
	words := make([]php.Value, 64)
	for i := range words {
		words[i] = php.Int(int64(64 - i))
	}
	obs := sameExecution(t, p, php.Limits{}, map[string]php.Value{"input": php.List(words...)})
	if obs.diagnostic != "" {
		t.Fatal(obs.diagnostic)
	}
}
