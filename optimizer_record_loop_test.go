package php_test

import (
	"fmt"
	"math"
	"testing"

	php "github.com/AliceSync/go-php"
)

const nestedBill = `$s=7;$last=-8;foreach($items as $key=>$v) {
        if (!$v["live"] || $v[2]<2) continue;
        $last=$v["p"]["base"]-($v["p"]["off"]??2);
        $s+=$v[2]*$last;
    }return [$key,$v,$s,$last];`

func TestRecordLoopBudgets(t *testing.T) {
	var rows []php.Value
	for i := 0; i < 27; i++ {
		price := []php.Pair{{Key: php.String("base"), Value: php.Int(int64(i%5 + 2))}}
		if i%3 != 0 {
			off := php.Null()
			if i%3 == 2 {
				off = php.Int(int64(i))
			}
			price = append(price, php.Pair{Key: php.String("off"), Value: off})
			if i%2 == 0 {
				price[0], price[1] = price[1], price[0]
			}
		}
		p, e := php.Array(price...)
		must(t, e)
		item, e := php.Array(php.Pair{Key: php.Int(2), Value: php.Int(int64(i % 9))},
			php.Pair{Key: php.String("p"), Value: p}, php.Pair{Key: php.String("live"), Value: php.Bool(i%4 != 1)})
		must(t, e)
		rows = append(rows, item)
	}
	in := map[string]php.Value{"items": php.List(rows...)}
	for j, src := range []string{nestedBill,
		`$last=2;$s=4; foreach($items as $v){$x=$v[2];$n=$x+$v["p"]["base"];
            if ($n<=$last)continue;
            $s+=$n-($x>$last?$x:$last);$last=$n;}return [$s,$x,$n,$last];`,
		`$s=5;foreach($items as $key=>$v){$x=$v[2];if($x<4) $x*=2;else $x-=1;$s+=$x;}return [$s,$v,$key];`,
		`$s=5;foreach($items as $v){if($v[2]===3) continue;$s-=$v[2];}return [$s,$v];`,
		`$s=9;$last=4;foreach($items as $v){if($v[2]!==0)$last=$v[2]*2; $s+=$last;}return [$s,$v,$last];`,
	} {
		t.Run(fmt.Sprint(j), func(t *testing.T) {
			p := checkedPlan(t, src, "foreach.record", true)
			ref := checkPlanBudget(t, p, in, true)
			if ref.diagnostic != "" {
				t.Fatal(ref)
			}
		})
	}
	for _, prefix := range []string{`$s=&$last;`, `$v=&$last;`, `$key=&$s;`, `$last=&$items[6]["p"]["off"];`, `$items[2][2]=&$s;`,
		`$items[22]["p"]["base"]="4";`, `$items[22]["p"]["off"]=false;`, `unset($items[22]["p"]["base"]);`,
		`$items[22]["p"]=null;`, `$items[22]["p"]="xx";`, `$items[22]["live"]=[];`,
		`$items[22]["p"]["off"]=$bound;`, `$items[22][2]=$bound;`, `$items[22]["live"]=false;unset($items[22][2]);`} {
		in["bound"] = php.Int(math.MaxInt64)
		checkPlanBudget(t, checkedPlan(t, prefix+nestedBill, "foreach.record", true), in, false)
	}
}

func TestRecordLoopFallback(t *testing.T) {
	in := invoiceRows(t, -1, php.Null())
	for _, body := range []string{
		`$x=$v[2];echo $x;`,
		`$x=$v[2]; if ($x>8) break; $s+=$x;`,
		`$x=$v[2]; $v[2]=$x+1; $s+=$x;`,
		`$x=$v[2]; $s+=$key*$x;`,
		`$x=$v[2]; while($x>2){$x-=2;} $s+=$x;`,
		`$x=$v[2]; if ($x>8) return $x; $s+=$x;`,
		`$x=$v[2]; $s+=($v["p"]["off"]??count($v));`,
	} {
		src := `$s=9;foreach($items as $key=>$v){` + body + `}return [$v,$s,$key];`
		checkPlanBudget(t, checkedPlan(t, src, "foreach.record", false), in, false)
	}
}
