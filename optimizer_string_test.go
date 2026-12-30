package php_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Walk through decimal carries and row-size boundaries with materialized
// results, including NUL bytes, references and a nonempty destination.
func TestRangeConcatBatches(t *testing.T) {
	for name, expr := range map[string]string{
		"integer": `$i`,
		"prefix":  `"9\0前".$i`,
		"suffix":  `$i."99"`,
		"both":    `"000".$i."\0|"`,
		"width":   `"012345678901234567890123456789".$i`,
		"long":    `"0123456789012345678901234567890123".$i."!"`,
	} {
		t.Run(name, func(t *testing.T) {
			src := `$s="seed";$x=&$s;for ($i=$lo;$i<$hi;++$i){$x.=` + expr + `;}return [$i,$s,$x];`
			p := checkedPlan(t, src, "range.concat", true)
			for _, lo := range []int64{math.MinInt64, -39, 0, 6, 9, 10, 27, 67, 91, 98, 105, 178, 199, 969, 9975, 99999991, 1e18 - 57, math.MaxInt64 - 124} {
				in := map[string]php.Value{"lo": php.Int(lo), "hi": php.Int(lo + 124)}
				obs := sameExecution(t, p, php.Limits{}, in)
				if obs.diagnostic != "" {
					t.Fatalf("start %d: %s", lo, obs.diagnostic)
				}
				for _, used := range []int64{obs.stats.MemoryCharged, obs.stats.MemoryCharged / 2, obs.stats.MemoryCharged / 10} {
					sameExecution(t, p, php.Limits{MaxMemory: used - 1}, in)
				}
			}
		})
	}
}

func TestRangeConcatCheckpoints(t *testing.T) {
	p := checkedPlan(t, `$s="x";try{for($i=87;$i<157;++$i)$s.="row-".$i."|";}catch(LogicException $e){$s.="caught";}return [$s,$i];`, "range.concat", true)
	for _, when := range []int32{2, 3, 4, 5} {
		checkPolls(t, p, when, 4096, 1)
	}
	// Exercise partial progress at every allocation boundary of a shorter run.
	p = checkedPlan(t, `$s="x";for($i=94;$i<109;++$i)$s.="9".$i."|";return $s;`, "range.concat", true)
	ref := sameExecution(t, p, php.Limits{}, nil)
	if ref.diagnostic != "" {
		t.Fatal(ref.diagnostic)
	}
	for n := int64(1); n <= ref.stats.MemoryCharged; n++ {
		sameExecution(t, p, php.Limits{MaxMemory: n}, nil)
	}
	for n := int64(1); n <= ref.stats.Steps; n++ {
		sameExecution(t, p, php.Limits{MaxSteps: n}, nil)
	}
}

// The expected bytes are produced independently of the optimizer
// and interpreter. Cover each starting residue in a full hundred.
func TestRangeConcatEveryStart(t *testing.T) {
	p := checkedPlan(t, `$s="";for($i=$lo;$i<$hi;++$i)$s.="9:".$i."|8";return $s;`, "range.concat", true)
	vm := php.New()
	for _, base := range []int64{0, 100, 900, 9900, 1e15 - 100, math.MaxInt64 - 256} {
		for k := 0; k < 100; k++ {
			start := base + int64(k)
			end := start + int64(4+k%93)
			var out strings.Builder
			for i := start; i < end; i++ {
				fmt.Fprintf(&out, "9:%d|8", i)
			}
			must(t, vm.Set("lo", start))
			must(t, vm.Set("hi", end))
			got, err := vm.Run(ctx, p)
			if err != nil || got != php.String(out.String()) {
				t.Fatalf("[%d,%d) got %q %v want %q", start, end, got, err, out.String())
			}
		}
	}
}
