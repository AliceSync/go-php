package php_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestEnumPlanSessions(t *testing.T) {
	p := classExample(t, `enum Flag:int {case Yes=CODE;case No=-1;}
		$a=Flag::cases();$a[0]=$a[1];
		if(Flag::cases()[0]!==Flag::Yes || Flag::from(CODE)!==Flag::Yes ||
			Flag::Yes->value!==CODE || Flag::tryFrom(-2)!==null){return null;}
		return Flag::Yes;`, true)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			vm := php.New()
			for j := 0; j < 48; j++ {
				if err := vm.Define("CODE", seed*100+j); err != nil {
					t.Error(err)
					return
				}
				v, err := vm.Run(nil, p)
				if err != nil || v.Kind() != php.KindObject || vm.SetValue("$ok", v) != nil || php.New().SetValue("bad", v) == nil {
					t.Error("enum identity", seed, j, err)
					return
				}
				if j%3 == 0 {
					err = vm.Reset()
				} else {
					err = vm.ResetForReuse()
				}
				if err != nil || vm.SetValue("old", v) == nil {
					t.Error("old case survived", seed, j, err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestEnumPlanLimits(t *testing.T) {
	for _, n := range []int{1, 8, 9, 16} {
		var cases strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&cases, "case K%d='k%d';", i, i)
		}
		src := fmt.Sprintf(`enum E:string {%s}
			$v=E::from('k%d');return [$v->name,E::cases()[%d]===$v,E::tryFrom('X')];`, cases.String(), n-1, n-1)
		p := classExample(t, src, true)
		ref := checkPlanBudget(t, p, nil, true)
		if ref.diagnostic != "" {
			t.Fatal(ref)
		}
		if n > 1 && sameExecution(t, p, php.Limits{MaxArray: n - 1}, nil).diagnostic == "" {
			t.Fatal("expected array limit")
		}
		bad := classExample(t, "enum E:string {"+cases.String()+"case DUP='k0';}return E::K0;", true)
		if r := checkPlanBudget(t, bad, nil, true); !strings.Contains(r.diagnostic, "duplicate enum backing") {
			t.Fatal(r)
		}
	}
	for _, src := range []string{
		`enum E{}return E::cases();`,
		`enum E{case A;case B;}return [E::A===E::cases()[0],E::B->name];`,
	} {
		if r := checkPlanBudget(t, classExample(t, src, true), nil, true); r.diagnostic != "" {
			t.Fatal(r)
		}
	}
}

func TestEnumPlanRetry(t *testing.T) {
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(fast))
		p := classExample(t, `enum E:int{case A=1;case B=CODE;}return E::A;`, true)
		if _, err := vm.Run(nil, p); err == nil {
			t.Fatal("missing constant")
		}
		must(t, vm.Define("CODE", 42))
		v, err := vm.Eval(nil, `return E::from(42)===E::B;`)
		must(t, err)
		if v != php.Bool(true) {
			t.Fatal(v)
		}
		cycle := classExample(t, `enum Cycle:int{case A=Cycle::B;case B=1;}return Cycle::B;`, true)
		if _, err = vm.Run(nil, cycle); err == nil || !strings.Contains(err.Error(), "circular enum") {
			t.Fatal(err)
		}
	}
}

func TestEnumTraitCollision(t *testing.T) {
	for _, members := range []string{"use T;case A=1;", "case A=1;use T;"} {
		p, err := php.Compile("trait T{public const A=2;}enum E:int{" + members + "}return E::A;")
		must(t, err)
		if r := sameExecution(t, p, php.Limits{}, nil); !strings.Contains(r.diagnostic, "conflicting enum case") {
			t.Fatal(r)
		}
	}
}

func TestEnumOrderedSessions(t *testing.T) {
	for _, n := range []int{8, 9, 100} {
		var src strings.Builder
		src.WriteString("enum E{")
		for i := 0; i < n; i++ {
			fmt.Fprintf(&src, "case C%d;", i)
		}
		src.WriteString("} return E::C0;")
		vm := php.New()
		v, err := vm.Eval(nil, src.String())
		must(t, err)
		first, err := vm.Eval(nil, `$a=E::cases();$a[0]=null;return E::cases()[0];`)
		want(t, first, err, v)
	}
}
