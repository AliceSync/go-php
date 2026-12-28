package php_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func invoiceRows(t *testing.T, at int, bad php.Value) map[string]php.Value {
	t.Helper()
	var rows []php.Value
	for i := 0; i < 23; i++ {
		pairs := []php.Pair{
			{Key: php.Int(2), Value: php.Int(int64(i + 1))},
			{Key: php.String("rate"), Value: php.Int(int64(i%7 + 3))},
			{Key: php.String("flag"), Value: php.String([]string{"no", "yes", "maybe"}[i%3])},
		}
		if i%2 == 1 {
			pairs[0], pairs[2] = pairs[2], pairs[0]
		}
		v, err := php.Array(pairs...)
		must(t, err)
		if i == at {
			v = bad
		}
		rows = append(rows, v)
	}
	return map[string]php.Value{"items": php.List(rows...)}
}

func TestRecordBudgets(t *testing.T) {
	const src = `
	class Policy {
		public function __construct(private int $limit) {}
		public function fee(array $r): int {
			if($r["flag"]!=="yes") return 2;
			$qty=$r[2];
			$rate=$r["rate"];
			if($qty >= $this->limit) $rate-=3;
			return $qty*$rate;
		}
	}
	$o=new Policy(9);$s=4;
	foreach($items as $key=>$v)$s+=$o->fee($v);
	return [$s,$key,$v];`
	p := checkedPlan(t, src, "row.return", true)
	in := invoiceRows(t, -1, php.Null())
	ref := checkPlanBudget(t, p, in, true)
	if ref.diagnostic != "" {
		t.Fatal(ref)
	}
	for n := ref.stats.MemoryCharged - 900; n <= ref.stats.MemoryCharged; n += 11 {
		sameExecution(t, p, php.Limits{MaxMemory: n}, in)
	}
	for i, bad := range []php.Value{
		php.Null(), php.Bool(false), php.Int(0), php.Float(3.5), php.String("1"), php.List(),
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) { checkPlanBudget(t, p, invoiceRows(t, 16, bad), false) })
	}
	for _, v := range []php.Value{php.Int(math.MaxInt64), php.Int(math.MinInt64), php.String("2"), php.Bool(true), php.Float(1.25), php.List()} {
		row, err := php.Array(php.Pair{Key: php.String("flag"), Value: php.String("yes")},
			php.Pair{Key: php.String("rate"), Value: v}, php.Pair{Key: php.Int(2), Value: php.Int(17)})
		must(t, err)
		checkPlanBudget(t, p, invoiceRows(t, 13, row), false)
	}
	for _, change := range []string{`$s=9223372036854775806;`, `$s=&$key;`, `$s=&$v;`,
		`$s=&$items[13]["rate"];`, `$a=4;$items[13]["rate"]=&$a;`,
		`$a=$items;$items[7][2]=80;`, `$o=&$v;`,
	} {
		q := checkedPlan(t, strings.Replace(src, "foreach(", change+"foreach(", 1), "row.return", true)
		checkPlanBudget(t, q, in, false)
	}
}

func TestRecordMethods(t *testing.T) {
	in := invoiceRows(t, -1, php.Null())
	const suffix = `$s=0;foreach($items as $v)$s+=$o->read($v);return $s;`
	for _, src := range []string{
		`class P{function __get($k){echo 'get';return 7;}
			function read($r){return $r[2]*$this->scale;}}$o=new P();`,
		`class P{private $scale=2;function read($r){return $r[2]+$this->scale;}}
			class C extends P{private $scale=10;}$o=new C();`,
		`class P{public $scale=2;function read($r){return $this->scale-$r["rate"];}}
			$o=new P();$s=&$o->scale;`,
		`class P{public $scale=2;function read($r){return $r[2]*$this->scale;}}
			$o=new P();unset($o->scale);`,
	} {
		checkPlanBudget(t, checkedPlan(t, src+suffix, "row.return", true), in, false)
	}
	for _, body := range []string{
		`return $r[2]*$r["rate"]+1;`,
		`$x=$r["rate"];if($x>5){$x*=2;}else{$x+=4;} return $x;`,
		`if($r["flag"]==="no")return 1;return $r[2]-1;`,
		`if($r[2]===3)return 8;return $r["rate"];`,
		`if($r[2]>9)$x=$r["rate"];return $x;`,
	} {
		src := `function readRow($r){` + body + `}$s=0;foreach($items as $v)$s+=readRow($v);return $s;`
		checkPlanBudget(t, checkedPlan(t, src, "row.return", true), in, true)
	}
	for _, src := range []string{
		`function readRow(&$r){return $r[2];}`,
		`function readRow($r){$r[2]=5;return $r[2];}`,
		`function readRow($r){echo 'x';return $r[2];}`,
		`function readRow($r){static $x=1;return $r[2]+$x++;}`,
		`function readRow($r){return strlen($r['flag']);}`,
		`function readRow($r){while($r[2]<0){}return $r[2];}`,
	} {
		p := checkedPlan(t, src+`$s=0;foreach($items as $v)$s+=readRow($v);return $s;`, "row.return", false)
		sameExecution(t, p, php.Limits{}, in)
	}
}

func TestRecordAppend(t *testing.T) {
	const src = `function readRow(array $r):int{return $r[2]*$r["rate"];}
	$a=[42,17];foreach($items as $key=>$v)$a[]=readRow($v);
	return [$a,$key,$v];`
	p := checkedPlan(t, src, "row.return", true)
	checkedPlan(t, src, "foreach.int-call", true)
	in := invoiceRows(t, -1, php.Null())
	ref := checkPlanBudget(t, p, in, true)
	if ref.diagnostic != "" {
		t.Fatal(ref)
	}
	for i := 23; i < 27; i++ {
		sameExecution(t, p, php.Limits{MaxArray: i}, in)
	}
	for n := ref.stats.MemoryCharged - 3600; n <= ref.stats.MemoryCharged; n += 17 {
		sameExecution(t, p, php.Limits{MaxMemory: n}, in)
	}
	for _, change := range []string{`$s=$a;`, `$s=&$a[0];`, `unset($a[1]);`, `$a[-2]=77;`,
		`$a=$items;`, `$a=&$v;`, `$key=&$a;`, `$items[5]["rate"]=&$a[0];`, `$a="s";`, `$a=null;`} {
		q := checkedPlan(t, strings.Replace(src, "foreach(", change+"foreach(", 1), "row.return", true)
		checkPlanBudget(t, q, in, false)
	}
	for _, bad := range []php.Value{php.Null(), php.List(), php.String("s"), php.Bool(true)} {
		checkPlanBudget(t, p, invoiceRows(t, 18, bad), false)
	}
}

func TestRecordDirectCalls(t *testing.T) {
	for i, c := range []struct {
		setup, call string
		fast        bool
	}{
		{`$score = static fn(array $s):int => $s[0]*$weight+$s[1];`, `$score($row)`, true},
		{`$score = static fn(array $s):int => $s[0]*$weight+$s[1];`, `$score(s:$row)`, true},
		{`$score = function($s) use ($weight,$fee) { return $s[1]-$fee+$weight; };`, `$score($row)`, true},
		{`function score($s) { return $s[1]-$s[0]; }`, `score($row)`, true},
		{`$score = function($s) use (&$weight) { return $s[0]*$weight; };`, `$score($row)`, false},
		{`$score = function($s) use ($weight) { $weight = $s[0]; return $s[1]+$weight; };`, `$score($row)`, true},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := `$weight=$initial;$fee=7;` + c.setup + `
				$sum=0; foreach($rows as $row){ $sum+=` + c.call + `; $weight++; }
				return [$sum,$weight,$row];`
			p := checkedPlan(t, src, "row.return", c.fast)
			for j, w := range []php.Value{php.Int(3), php.Float(5), php.String("2"), php.Int(math.MaxInt64), php.Null()} {
				in := map[string]php.Value{"initial": w, "rows": php.List(
					php.List(php.Int(7), php.Int(4)), php.List(php.Int(2), php.Int(8)),
					php.List(php.Int(3), php.Int(1)), php.List(php.Int(0), php.Int(6)),
					php.List(php.Int(9), php.Int(1)), php.List(php.Float(4), php.Int(1)),
					php.List(php.Int(1)),
				)}
				checkPlanBudget(t, p, in, j == 0)
			}
		})
	}
}

func TestRecordCallReferences(t *testing.T) {
	for i, change := range []string{
		`$row[0]+=3;`, `$row[0]=&$a;`, `$row[2]=&$a;`,
		`$row[1]=&$weight;`, `$row[1]=&$row[0];`,
		`foreach($row as &$v) { $v+=1; }`, `$row[0]=PHP_INT_MAX;`,
		`$row[0]="3";`, `$row[1]=null;`, `unset($row[0]);`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := `$weight=3;$score=static fn(array $s):int=>$s[0]*$weight+$s[1];
				$a=7;$row=[1,2,3];$out=[];` + change + `
				for($i=0;$i<7;++$i) {
					$out[]=$score($row);
					++$a;
					$row[1]+=2;
				}
				return [$row,$a,$out];`
			p := checkedPlan(t, src, "row.return", true)
			checkPlanBudget(t, p, nil, true)
		})
	}
}
