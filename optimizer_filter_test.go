package php_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestFilteredLoops(t *testing.T) {
	in := invoiceRows(t, -1, php.Null())
	for i, condition := range []string{
		`$v["flag"]!=="yes"`,
		`$v["flag"]!=="yes"&&$v["flag"]!=="maybe"`,
		`$v["flag"]==="no"||$v[2]===4`,
		`$v["flag"]!=="maybe"&&$v["rate"]!==3`,
		`$v["flag"]==="no"||$v[2]!==5`,
		`$v["flag"]!==null`,
		`$v["flag"]`,
		`!$v["flag"]`,
		`$v[2]>6`,
		`$v[2]>=9&&$v["rate"]<4`,
		`$v["flag"]!=="yes"||$v[2]<=14`,
		`!$v["flag"]||$v[2]<2`,
		`$v[2]&&$v["rate"]`,
		`$v[2]<6||!$v["flag"]`,
		`$v["flag"]===false`,
		`$v[2]!==1`,
		`$v["flag"]!=="anything"&&$v["rate"]!==0`,
		`$v["flag"]==="no"||$v["missing"]===null`,
		`$v["flag"]==="no"||$v["flag"]==="yes"`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			guard := `if(` + condition + `)continue;`
			for _, program := range []struct{ src, plan string }{
				{`$s="orig";$last=506;foreach($items as $key=>$v){` + guard +
					`$last=$v[2]*$v["rate"]; $s.=$key.",".$last."\n";}return [$s,$last,$v,$key];`, "foreach.format"},
				{`$s=1;foreach($items as $key=>$v){` + guard + `if ($key>=21) break; ++$s;echo $key;}return [$s,$key,$v];`, "foreach.filter"},
				{`function sendRows($items){foreach($items as $v){` + guard + `yield $v[2]=>$v["rate"];} return 67;}
				$g=sendRows($items);$s=0;foreach($g as $key=>$v){$s+=$key*$v;}return [$s,$g->getReturn()];`, "foreach.filter"},
			} {
				p := checkedPlan(t, program.src, program.plan, true)
				obs := checkPlanBudget(t, p, in, i <= 2)
				if obs.diagnostic != "" {
					t.Fatal(obs)
				}
				for _, change := range []string{`$items[12]["flag"]=&$s;`, `$key=&$v;`, `$last=&$s;`, `$items[12]=null;`, `$items[12]["rate"]="3";`, `unset($items[10]["flag"]);`} {
					altered, err := php.Compile(change + program.src)
					must(t, err)
					sameExecution(t, altered, php.Limits{}, in)
				}
			}
		})
	}
}

func TestFilterSideEffects(t *testing.T) {
	in := invoiceRows(t, -1, php.Null())
	for _, src := range []string{
		`$s=1;foreach($items as $key=>$v){if($v["flag"]==="yes")continue;
			$items[$key]=1;$v["flag"]=2;$s+=$key;}return [$s,$items];`,
		`$s=0;foreach($items as $v){if($v["flag"]!=="yes")continue;try{if($v[2]===8)break;}finally{echo $v[2];}}`,
		`function stream($items){try{foreach($items as $v){if($v["flag"]!=="no")continue;
			$x=yield $v[2]; echo $x;}}finally{echo "done";}}$g=stream($items);$a=$g->current();
			$g->send(7);$g->send(9);return [$a,$g->current()];`,
	} {
		checkPlanBudget(t, checkedPlan(t, src, "foreach.filter", true), in, true)
	}
	for _, guard := range []string{`$v["flag"]=="no"`, `$v["flag"]==="no"||++$s<10`, `$v[2]>"6"`,
		`$v[($s+=1)]===5`, `$v["flag"]===("a".$s)`, `$v[2]===-1`, `$v[2]===2.0`} {
		src := `$s=0;foreach($items as $v){if(` + guard + `)continue; echo $v["flag"];} return $s;`
		sameExecution(t, checkedPlan(t, src, "foreach.filter", false), php.Limits{}, in)
	}
}

func TestFormatProjection(t *testing.T) {
	const src = `$s="header"; $last=87;foreach($items as $key=>$v){
	if($v["flag"]!=="yes")continue;
	$last=$v["rate"]*$v[2]+1;
	$s.=$key."/".$v[2].":".$last."\n";}return [$s,$last,$key,$v];`
	p := checkedPlan(t, src, "foreach.format", true)
	for _, v := range []php.Value{php.Int(math.MaxInt64), php.Int(math.MinInt64), php.Int(-880019421), php.Float(0.9),
		php.List(), php.String("70"), php.String(strings.Repeat("2", 1280)), php.Bool(false)} {
		row, e := php.Array(php.Pair{Key: php.String("flag"), Value: php.String("yes")},
			php.Pair{Key: php.String("rate"), Value: v}, php.Pair{Key: php.Int(2), Value: php.Int(33)})
		must(t, e)
		in := invoiceRows(t, 17, row)
		checkPlanBudget(t, p, in, false)
	}
	in := invoiceRows(t, -1, php.Null())
	ref := checkPlanBudget(t, p, in, true)
	for i := int64(1); i <= ref.stats.MemoryCharged; i += 3 {
		sameExecution(t, p, php.Limits{MaxMemory: i}, in)
	}
	long, err := php.FromGo([]any{int64(math.MaxInt64), int64(math.MinInt64), int64(-123), int64(47), true, false, "x", int64(789)})
	must(t, err)
	checkPlanBudget(t, checkedPlan(t, `$s="";foreach($items as $v)$s.=$v.",";return $s;`, "foreach.format", true), map[string]php.Value{"items": long}, true)
}
