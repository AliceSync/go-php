package php_test

import (
	"fmt"
	"math"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestIntegerReductions(t *testing.T) {
	rows := make([]php.Value, 37)
	for i := range rows {
		rows[i] = php.Int(int64(i*17%29 - 13))
	}
	for i, body := range []string{
		`$s+=$v;if($v<$min)$min=$v;if($max<$v)$max=$v;if($v<0)++$n;`,
		`$s-=$v;if($v<=$min)$min=$v;if($max<=$v)$max=$v;if(3!=$v)$n-=2;`,
		`if($v>$max)$max=$v;if($min>$v)$min=$v;if(0===$v)$s+=4;if($v!==$k)--$n;`,
		`if($v<0)$s-=$v;if($v>0)$n+=$v;`,
		`if($k>$v)$s+=$v;if($k<$v)$n-=$v;`,
		`if($s<$v)$s-=$v;if($v>$n)$n+=$v;`,
		`$s+=$v;if($v<$s)$n++;if($min<$s)$min=$s;`,
		`if($v>$s)$s=$v;if($v<$s)$s-=1;$n+=$v;`,
		`$s-=$v;$n+=$s;$max-=$n;`,
		`$s+=$v;if($v<$min)$min=$v; if($n++>4)break;`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			for _, pre := range []string{"", `$s=&$n;`, `$v=&$max;`, `$items[11]=&$s;`, `$n=9223372036854775806;`, `$s=-9223372036854775807-1;`} {
				src := `$s=0;$min=55;$max=-55;$n=0;$k=2;` + pre + `foreach($items as $v){` + body + `}return [$min,$max,$s,$n,$v,$k];`
				p := checkedPlan(t, src, "foreach.reductions", i < 6)
				inputs := map[string]php.Value{"items": php.List(rows...)}
				checkPlanBudget(t, p, inputs, pre == "" && i < 6)
				for _, x := range []php.Value{php.Int(math.MaxInt64), php.Int(math.MinInt64), php.Float(0.25), php.String("3"), php.Null(), php.List()} {
					mixed := append([]php.Value(nil), rows...)
					mixed[22] = x
					inputs["items"] = php.List(mixed...)
					sameExecution(t, p, php.Limits{}, inputs)
				}
			}
		})
	}
}
