package php_test

import (
	"fmt"
	"math"
	"math/rand"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestColumnAndLookupGuards(t *testing.T) {
	xs := make([]php.Value, 94)
	for i := range xs {
		xs[i] = php.Int(int64(i % 17))
	}
	for j, src := range []string{
		`$s=0;foreach($a as $key=>$v){if($v['on'])$s+=$v['units']*$v['price'];}return [$s,$key,$v];`,
		`$s=1;foreach($a as $v)$s+=$v['units']+$v['price'];return $s;`,
		`$s=1;foreach($a as $v)$s+=$v['units']-$v['price'];return $s;`,
		`$s=3;foreach($a as $v)$s+=$v['units'];return $s;`,
	} {
		p, e := php.Compile(src)
		must(t, e)
		for scenario := 0; scenario < 8; scenario++ {
			rows := make([]php.Value, len(xs))
			for i := range rows {
				cols := []php.Pair{
					{Key: php.String("on"), Value: php.Bool(i%3 != 0)},
					{Key: php.String("units"), Value: php.Int(int64(i * 3))},
					{Key: php.String("price"), Value: xs[i]},
				}
				if i == 55 {
					switch scenario {
					case 1:
						cols[0], cols[2] = cols[2], cols[0]
					case 2:
						cols = cols[:1]
					case 3:
						cols[1].Value = php.Float(2.75)
					case 4:
						cols[2].Value = php.Int(math.MaxInt64)
					case 5:
						cols[0].Value = php.String("0")
					case 6:
						cols[2].Value = php.List(php.Int(2))
					case 7:
						cols[1].Value = php.Int(math.MinInt64)
					}
				}
				rows[i], e = php.Array(cols...)
				must(t, e)
			}
			t.Run(fmt.Sprintf("rows%d/%d", j, scenario), func(t *testing.T) {
				in := map[string]php.Value{"a": php.List(rows...)}
				sameExecution(t, p, php.Limits{}, in)
				sameExecution(t, p, php.Limits{MaxSteps: 623}, in)
			})
		}
	}
	for i, src := range []string{
		`$s=3;$r=[0=>3,7=>null,8=>22];foreach($items as $v)$s+=$r[$v]??9;return $s;`,
		`$s=3;$r=[0=>3,7=>null,8=>22];foreach($items as $v)$s+=$r[$v%11]??5;$r[0]=7;return [$s,$r];`,
		`$s=3;$r=[0=>3,7=>null,8=>22];foreach($items as $v)$s+=$r[$v]??5;$r[0]=7;return [$s,$r];`,
		`$s=4;$r=[0=>3,7=>"18",8=>22];foreach($items as $v)$s+=$r[$v%11]??2;return $s;`,
		`$s=9;$r=[-1=>10,17=>22];foreach($items as $v)$s+=$r[$v%14]??1;return $s;`,
		`$s=3;$r=[0=>3,7=>null,8=>22];$s=&$r[0];foreach($items as $v)$s+=$r[$v]??9;return $s;`,
		`$s=7;$r=[0=>3,7=>4,8=>22];$v=&$r[0];foreach($items as $v)$s+=$r[$v%11]??3;return $s;`,
	} {
		t.Run(fmt.Sprintf("lookup%d", i), func(t *testing.T) {
			p, e := php.Compile(src)
			must(t, e)
			in := map[string]php.Value{"items": php.List(xs...)}
			sameExecution(t, p, php.Limits{}, in)
			for k := int64(97); k <= 1100; k += 104 {
				sameExecution(t, p, php.Limits{MaxSteps: k}, in)
			}
		})
	}
}
func TestFloatRounding(t *testing.T) {
	rng := rand.New(rand.NewSource(64832))
	for _, src := range []string{
		`$s=0.0;foreach($items as $key=>$v)$s=$s*0.739+$v*0.261;return [$key,$s];`,
		`$s=0.1;foreach($items as $v)$s=$s*0.81-$v;return $s;`,
		`$s=0.0;foreach($items as $v)$s+=$v;return $s;`,
		`$s=0.7;foreach($items as $v)$s-=$v*0.003;return $s;`,
	} {
		p, e := php.Compile(src)
		must(t, e)
		for j := 0; j < 50; j++ {
			xs := make([]php.Value, 96)
			for i := range xs {
				if i%4 == 0 {
					xs[i] = php.Int(int64(rng.Uint64()))
				} else {
					xs[i] = php.Float(math.Ldexp(rng.Float64()-.5, rng.Intn(200)-100))
				}
			}
			if j%5 == 1 {
				xs[43] = php.String("24.5")
			}
			if j%5 == 2 {
				xs[54] = php.Float(math.Copysign(0, -1))
			}
			if j%5 == 3 {
				xs[67] = php.Float(math.Inf(-1))
			}
			if j%5 == 4 {
				xs[89] = php.Null()
			}
			sameExecution(t, p, php.Limits{}, map[string]php.Value{"items": php.List(xs...)})
		}
	}
}
func TestProjectionSort(t *testing.T) {
	for _, method := range []string{"usort", "uasort", "uksort"} {
		for _, compare := range []string{
			`fn($x,$y)=>$x<=>$y`,
			`fn(int $x,int $y):int=>($y%4)<=>($x%4)`,
			`fn($x,$y)=>($x*3-1)<=>($y*3-1)`,
			`fn($x,$y)=>($x%5)<=>($y%7)`,
			`function($x,$y){echo ".";return $x<=>$y;}`,
		} {
			p, e := php.Compile(`$a=$items;` + method + `($a,` + compare + `);return $a;`)
			must(t, e)
			for _, n := range []int{15, 16, 17, 50, 128, 300} {
				vs := make([]php.Value, n)
				for i := range vs {
					vs[i] = php.Int(int64((i*113+9)%n - 31))
				}
				if n == 50 {
					vs[32] = php.Int(math.MinInt64)
				}
				if n == 300 {
					vs[117] = php.String("25")
				}
				in := map[string]php.Value{"items": php.List(vs...)}
				base := sameExecution(t, p, php.Limits{}, in)
				for _, k := range []int64{24, 109, 437, base.stats.Steps - 1} {
					sameExecution(t, p, php.Limits{MaxSteps: k}, in)
				}
				sameExecution(t, p, php.Limits{MaxDepth: 1}, in)
			}
		}
	}
}
