//go:build ignore

// Run with go run scripts/checks/arrays.go. This checks observable array
// order against a slice model. It does not run the native PHP interpreter.
package main

import (
	"context"
	"fmt"
	"log"
	"math/rand"
	"slices"
	"strconv"

	php "github.com/AliceSync/go-php"
)

var cases = []struct{ name, source string }{
	{"insert", `$a=['b'=>10,2=>20,'a'=>30]; return array_keys($a)===['b',2,'a'];`},
	{"overwrite", `$a=['b'=>10,2=>20,'a'=>30]; $a['b']=99;
		return $a===['b'=>99,2=>20,'a'=>30];`},
	{"delete-reinsert", `$a=['b'=>10,2=>20,'a'=>30]; $a['b']=99; unset($a[2]); $a[2]=88; $a[]=100;
		return $a===['b'=>99,'a'=>30,2=>88,3=>100];`},
	{"delete-high", `$a=['keep',7=>'drop']; unset($a[7]); $b=array_values($a);
		$same=$a===$b && array_is_list($a); $a[]='new'; $b[]='new';
		return $same && array_keys($a)===[0,8] && array_keys($b)===[0,1];`},
	{"negative", `$a=[-5=>1]; $a[]=2; unset($a[-4]); $a[]=3; return $a===[-5=>1,-3=>3];`},
	{"coercion", `$a=['8'=>1,'08'=>2,'+8'=>3,8=>9,true=>4,1=>5,null=>6,'-0'=>7];
		return $a===[8=>9,'08'=>2,'+8'=>3,1=>5,''=>6,'-0'=>7];`},
	{"equality", `$a=['b'=>3,'a'=>7]; $b=['a'=>7,'b'=>3]; return $a==$b && $a!==$b;`},
	{"copy", `$a=['z'=>['a'=>3,'b'=>4],'y'=>8]; $b=$a; unset($b['z']['a']); $b['z']['a']=5;
		return $a['z']===['a'=>3,'b'=>4] && $b['z']===['b'=>4,'a'=>5];`},
	{"by-value", `$out=[]; $a=['b'=>3,'a'=>2,8=>7];
		foreach ($a as $k=>$v) { $out[$k]=$v; if ($k==='b') { unset($a['a']); $a['x']=10; } }
		return $out===['b'=>3,'a'=>2,8=>7] && $a===['b'=>3,8=>7,'x'=>10];`},
	{"by-reference", `$out=[]; $a=['b'=>3,'a'=>2,8=>7];
		foreach ($a as $k=>&$v) { $out[$k]=++$v; if ($k==='b') { unset($a['a']); $a['x']=10; } }
		unset($v); return $out===['b'=>4,8=>8,'x'=>11] && $a===$out;`},
	{"union", `$a=['z'=>1,7=>2]; $b=[7=>4,'y'=>3,'z'=>9,3=>5];
		return ($a+$b)===['z'=>1,7=>2,'y'=>3,3=>5];`},
	{"spread", `$a=['z'=>1,7=>2]; $b=[7=>4,'y'=>3,'z'=>9,3=>5];
		return [...$a,...$b]===['z'=>9,0=>2,1=>4,'y'=>3,2=>5];`},
	{"asort", `$a=['b'=>3,5=>1,'a'=>3,2=>1]; asort($a);
		return $a===[5=>1,2=>1,'b'=>3,'a'=>3];`},
	{"sort", `$a=['b'=>3,5=>1,'a'=>3,2=>1]; sort($a); return $a===[1,1,3,3];`},
	{"ksort", `$a=['c'=>1,'b'=>3,'a'=>2]; ksort($a); return $a===['a'=>2,'b'=>3,'c'=>1];`},
	{"host", `return $pairs===['z'=>7,2=>4,'a'=>3] && array_keys($mapping)===['08',10,2]
		&& $original===$rebuilt && appendKeys($original)===[0,8] && appendKeys($rebuilt)===[0,1];
		function appendKeys($a) { $a[]=1; return array_keys($a); }`},
}

const stepSource = `
	if ($op===0) { unset($a[$k]); }
	elseif ($op===1) { $a[$k]=$v; }
	else { $a[]=$v; }
	$keys=[]; $values=[];
	foreach ($a as $key=>$val) { $keys[]=$key; $values[]=$val; }
	return [$a, $keys, $values, array_keys($a), array_values($a), array_is_list($a)];`

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func programs(source string, key []byte) []*php.Program {
	p, err := php.Compile(source)
	check(err)
	raw, err := p.MarshalBinary()
	check(err)
	loaded, err := php.LoadProgram(raw)
	check(err)
	scope := []byte("test/array-order/1")
	box, err := p.Seal(key, scope)
	check(err)
	opened, err := php.OpenProgram(key, box, scope)
	check(err)
	return []*php.Program{p, p, loaded, opened}
}

func setupHost(vm *php.VM) {
	check(vm.Set("pairs", []php.Pair{
		{Key: php.String("z"), Value: php.Int(7)},
		{Key: php.Int(2), Value: php.Int(4)},
		{Key: php.String("a"), Value: php.Int(3)},
	}))
	check(vm.Set("mapping", map[string]int{"2": 2, "10": 10, "08": 8}))
	v, err := vm.Eval(context.Background(), `$a=[0,7=>1]; unset($a[7]); return $a;`)
	check(err)
	pairs := v.Pairs()
	rebuilt, err := php.Array(pairs...)
	check(err)
	pairs[0].Value = php.Int(99)
	check(vm.Set("original", v))
	check(vm.Set("rebuilt", rebuilt))
}

// Only scalar keys and values are compared with Go equality.
func verify(result php.Value, want []php.Pair) {
	out := result.Pairs()
	if len(out) != 6 || out[0].Value.Kind() != php.KindArray || !slices.Equal(out[0].Value.Pairs(), want) {
		log.Fatal("Pairs differs from the ordered model")
	}
	list := true
	for i, p := range want {
		if got, ok := out[0].Value.PairAt(i); !ok || got != p {
			log.Fatalf("PairAt differs at entry %d", i)
		}
		v, ok := out[0].Value.Lookup(p.Key)
		if !ok || v != p.Value {
			log.Fatalf("Lookup differs at entry %d", i)
		}
		list = list && p.Key == php.Int(int64(i))
	}
	if _, ok := out[0].Value.PairAt(len(want)); ok {
		log.Fatal("PairAt read past end")
	}
	if out[5].Value != php.Bool(list) {
		log.Fatal("array_is_list differs")
	}
	for col, name := range []string{"foreach keys", "foreach values", "array_keys", "array_values"} {
		values := out[col+1].Value.Pairs()
		if values == nil || len(values) != len(want) {
			log.Fatalf("%s has wrong type or size", name)
		}
		for i, p := range want {
			value := p.Key
			if col%2 == 1 {
				value = p.Value
			}
			if values[i].Key != php.Int(int64(i)) || values[i].Value != value {
				log.Fatalf("%s differs at entry %d", name, i)
			}
		}
	}
}

const steps = 1500

func replay(vm *php.VM, p *php.Program, mode string) int {
	rng := rand.New(rand.NewSource(20261228))
	check(vm.Set("a", php.List()))
	var want []php.Pair
	var next int64
	total := 0
	for i := 0; i < steps; i++ {
		log.SetPrefix(fmt.Sprintf("%s step %d: ", mode, i+1))
		op := rng.Intn(3)
		var k php.Value
		switch {
		case i < 140: // Start packed, then mix deletions, writes and appends.
			op, k = 1, php.Int(int64(i))
		case op == 0 && len(want) > 0:
			k = want[rng.Intn(len(want))].Key
		case rng.Intn(2) == 0:
			k = php.String("k" + strconv.Itoa(rng.Intn(115)))
		default:
			k = php.Int(int64(rng.Intn(215) - 20))
		}
		v := php.Int(int64(i*2 + 5))
		check(vm.Set("op", op))
		check(vm.Set("k", k))
		check(vm.Set("v", v))
		if op == 2 {
			k = php.Int(next)
		}
		pos := slices.IndexFunc(want, func(e php.Pair) bool { return e.Key == k })
		switch {
		case op == 0:
			if pos >= 0 {
				want = slices.Delete(want, pos, pos+1)
			}
		case pos >= 0:
			want[pos].Value = v
		default:
			want = append(want, php.Pair{Key: k, Value: v})
			if k.Kind() == php.KindInt {
				next = max(next, k.Int()+1)
			}
		}
		got, err := vm.Run(context.Background(), p)
		check(err)
		verify(got, want)
		total += len(want)
	}
	return total
}

func main() {
	log.SetFlags(0)
	key, err := php.GenerateKey()
	check(err)
	defer clear(key)
	modes := []string{"baseline", "optimized", "opcode", "sealed"}
	for _, tc := range cases {
		log.SetPrefix(tc.name + ": ")
		for i, p := range programs(tc.source, key) {
			log.SetPrefix(modes[i] + " " + tc.name + ": ")
			vm := php.New(php.WithOptimizations(i != 0))
			if tc.name == "host" {
				setupHost(vm)
			}
			result, err := vm.Run(context.Background(), p)
			check(err)
			if result != php.Bool(true) {
				log.Fatal("expected true")
			}
		}
	}
	log.SetPrefix("replay: ")
	for i, p := range programs(stepSource, key) {
		n := replay(php.New(php.WithOptimizations(i != 0)), p, modes[i])
		fmt.Printf("%s: %d cases, %d states, %d entries checked\n", modes[i], len(cases), steps, n)
	}
}
