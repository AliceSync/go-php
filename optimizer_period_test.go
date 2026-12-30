package php_test

import (
	"fmt"
	"math"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestEnumStreamReduction(t *testing.T) {
	const program = `enum Rate:int {case High=7; case Low=-4;}
 function source($lo,$hi,$scale,$bias,$mod,$target) {
   for($i=$lo; $i<$hi; ++$i) {
       yield (($i*$scale+$bias)%%$mod %s $target) ? Rate::High : Rate::Low;
   }
   return $i;
 }
 $g=source($lo,$hi,$scale,$bias,$mod,$target);
 foreach($g as $key=>$v) $s+=$v->value;
 return [$s,$key,$v->value,$g->getReturn()];`
	for _, op := range []string{"===", "!="} {
		t.Run(op, func(t *testing.T) {
			p := checkedPlan(t, fmt.Sprintf(program, op), "yield.enum", true)
			for i, c := range []struct{ lo, n, scale, bias, m, target, sum int64 }{
				{0, 24, 1, 0, 2, 1, 5},
				{0, 5, 1, 0, 2, 1, 1},
				{0, 4, 1, 0, 2, 1, 1},
				{-9, 51, 1, 11, 7, 0, 4},
				{8, 17, 1, -9, 17, 0, 0},
				{9, 16, 1, 0, 5, 4, 0},
				{0, 270, 1, 0, 3, 2, -8342},
				{0, 33, 1, 0, math.MaxInt64, 32, 0},
				{0, 33, 1, 0, math.MaxInt64, math.MaxInt64 - 1, 0},
				{0, 33, 1, 0, 17, -1, 0},
				{0, 33, 1, 0, 17, 17, 0},
				{0, 33, 1, 0, 1, 0, 0},
				{0, 33, 1, 0, 2, 1, math.MaxInt64 - 8},
				{0, 33, 1, 0, 17, 0, math.MinInt64 + 12},
				{-23, 41, 1, 1, 5, 1, 0},
				{7, 60, 9, 8, 7, 4, 0},
				{7, 37, 1, 13, -15, 2, 0},
				{math.MaxInt64 - 45, 45, 1, 0, 5, 3, -1},
				{0, 51, 1, math.MaxInt64 - 22, 17, 0, 0},
			} {
				t.Run(fmt.Sprint(i), func(t *testing.T) {
					input := map[string]php.Value{
						"lo": php.Int(c.lo), "hi": php.Int(c.lo + c.n), "scale": php.Int(c.scale),
						"bias": php.Int(c.bias), "mod": php.Int(c.m), "target": php.Int(c.target), "s": php.Int(c.sum),
					}
					ref := checkPlanBudget(t, p, input, i == 0)
					if ref.diagnostic != "" {
						t.Fatal(ref)
					}
				})
			}
		})
	}
}

func TestEnumStreamCheckpoints(t *testing.T) {
	p := checkedPlan(t, `enum Rate:int {case A=7; case B=-4;}
 function source(){for($i=0;$i<94;++$i)yield $i%5!=1?Rate::A:Rate::B;}
 $g=source();$s=1;
 try{foreach($g as $key=>$v)$s+=$v->value;}
 catch(LogicException $e){$x=[$g->key(),$g->current()];}
 return [$s,$x??null];`, "foreach.enum.reduce", true)
	for _, at := range []int32{2, 4, 6, 8} {
		checkPolls(t, p, at, 4096, 7)
	}

	checkEnumPeriods(t, 31, []int32{2, 4, 6, 8, 99})
}

func checkEnumPeriods(t *testing.T, stride int64, polls []int32) {
	t.Helper()
	const script = `enum Rate:int {case A=7; case B=-4;}
 function source($mod, $target) {
     for ($i=0; $i<94; ++$i) {
         yield ($i+7)%%$mod %s $target ? Rate::A : Rate::B;
     }
 }
 $g=source(%d,%d); $s=1;
 try {
     foreach ($g as %s$v) $s+=$v->value;
 } catch (LogicException $e) {
     $x=[$g->valid(), $g->key(), $g->current()];
     $g->next();
     $x[]=$g->current();
 }
 return [$s,$x??null];`
	// Vary the prefix, the position of the extra jump, and whether the
	// period ever completes. A PHP divisor need not fit a batch's budget.
	for _, op := range []string{"===", "!=="} {
		for _, tc := range []struct{ mod, test int64 }{
			{1, 0}, {2, 0}, {3, 2}, {5, 1}, {12, 0}, {13, 12}, {91, 4},
			{math.MaxInt64, 33}, {math.MaxInt64, math.MaxInt64 - 1}, {5, 5},
		} {
			for _, key := range []string{"$key=>", ""} {
				name := fmt.Sprintf("mod%d%s%d/key%t", tc.mod, op, tc.test, key != "")
				t.Run(name, func(t *testing.T) {
					src := fmt.Sprintf(script, op, tc.mod, tc.test, key)
					p := checkedPlan(t, src, "foreach.enum.reduce", true)
					for _, at := range polls {
						checkPolls(t, p, at, 4096, stride)
					}
				})
			}
		}
	}
}
