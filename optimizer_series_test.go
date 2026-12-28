package php_test

import (
	"math"
	"math/rand"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestRemainderCycles(t *testing.T) {
	const src = `for ($i=$first; $i<$n; ++$i) $s+=($i*$scale+$bias)%$m; return [$s,$i];`
	p := checkedPlan(t, src, "range.reduce", true)
	check := func(first, n, scale, bias, mod, total int64, steps bool) {
		t.Helper()
		args := map[string]php.Value{
			"first": php.Int(first), "n": php.Int(n), "scale": php.Int(scale),
			"bias": php.Int(bias), "m": php.Int(mod), "s": php.Int(total),
		}
		ref := sameExecution(t, p, php.Limits{}, args)
		if steps {
			for k := int64(1200); k <= ref.stats.Steps+1; k += 23 {
				sameExecution(t, p, php.Limits{MaxSteps: k}, args)
			}
		}
	}
	check(0, 257, 6, 7, 15, 1, true)
	check(-9, 151, 6, 70, 12, 50, true)
	check(12, 219, 14, 27, 7, 0, false)
	check(0, 500, 0, 17, 11, math.MaxInt64-5000, false)
	check(0, 500, 1, 7, 1, math.MaxInt64, false)
	check(0, 500, -1, 900, 5, 4, false)
	check(0, 500, 300, 40, 99991, math.MaxInt64-70000, false)
	check(0, 500, 2, 7, math.MaxInt64/2, 0, false)
	check(0, 500, math.MaxInt64/36, 20, 89, 0, false)
	rng := rand.New(rand.NewSource(35))
	for j := 0; j < 180; j++ {
		first := rng.Int63n(128)
		check(first, first+125+rng.Int63n(4096), rng.Int63n(500), rng.Int63n(511), 1+rng.Int63n(401), rng.Int63n(1000), false)
	}
}
