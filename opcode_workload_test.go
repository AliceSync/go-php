package php_test

import (
	"testing"

	php "github.com/AliceSync/go-php"
)

// Exercise exactly the functions timed by the Go and PHP drivers. Compare
// warm and cold calls across all delivery formats, including counters.
func TestWorkloadImages(t *testing.T) {
	key, e := php.GenerateKey()
	must(t, e)
	defer clear(key)
	var rotations []testInput
	for _, tc := range mixedInputs(t) {
		for i, x := range tc.args {
			rotations = append(rotations, testInput{tc.name, x, tc.want[i]})
		}
	}
	for _, set := range []struct {
		file, src string
		cases     []testInput
	}{
		{"workloads.php", workloads, []testInput{{"sum10000", php.Null(), 49995000}, {"sort256", php.Null(), 636}, {"stream256", php.Null(), 384}}},
		{"extended.php", extended, extendedInputs()},
		{"general.php", general, generalInputs(t)},
		{"representative.php", representative, businessInputs(t)},
		{"validation.php", validation, validationInputs(t)},
		{"mixed.php", mixed, rotations},
	} {
		p, e := php.CompileFile(set.file, set.src)
		must(t, e)
		raw, e := p.MarshalBinary()
		must(t, e)
		loaded, e := php.LoadProgramContext(ctx, raw)
		must(t, e)
		aad := []byte(set.file)
		blob, e := p.Seal(key, aad)
		must(t, e)
		opened, e := php.OpenProgramContext(ctx, key, blob, aad)
		must(t, e)
		source, e := php.SealSource(key, set.src, aad)
		must(t, e)
		clear(raw)
		clear(blob)
		for _, tc := range set.cases {
			t.Run(tc.name, func(t *testing.T) {
				var counters [3]php.Stats
				for rev, program := range []*php.Program{p, p, loaded, opened, nil} {
					vm := php.New(php.WithOptimizations(rev != 0))
					var err error
					if program == nil {
						_, err = vm.EvalSealed(ctx, key, source, aad)
					} else {
						_, err = vm.Run(ctx, program)
					}
					must(t, err)
					for k := range counters {
						var v php.Value
						if tc.arg.IsNull() {
							v, err = vm.Call(ctx, tc.name)
						} else {
							v, err = vm.Call(ctx, tc.name, tc.arg)
						}
						want(t, v, err, php.Int(tc.want))
						got, e := vm.LastStats()
						must(t, e)
						if rev == 0 {
							counters[k] = got
						} else if counters[k] != got {
							t.Fatalf("delivery %d call %d counters %+v baseline %+v", rev, k, got, counters[k])
						}
					}
				}
			})
		}
	}
}
