package php

import (
	"context"
	"math/rand"
	"strconv"
	"testing"
)

// Check the packed, inline and indexed layouts against an ordered reference
// map. Repeated threshold crossings exercise removal, copying and promotion.
func TestArrayLayouts(t *testing.T) {
	r := rand.New(rand.NewSource(1136))
	x := makeArray(0).arr()
	values := map[key]Value{}
	var order []key
	pool := make([]key, 0, 24)
	for i := 0; i < 12; i++ {
		pool = append(pool, key{i: int64(i)})
	}
	for _, s := range []string{"", "A", "010", "10.5", "word", "汉字", "a\x00b"} {
		pool = append(pool, stringKey(s))
	}
	pool = append(pool, key{i: -2}, key{i: 1 << 62})
	for i := 0; i < 6000; i++ {
		k := pool[r.Intn(len(pool))]
		if i < 12 {
			k = pool[i]
		}
		if i >= 12 && r.Intn(2) == 0 {
			x.remove(k)
			if _, ok := values[k]; ok {
				delete(values, k)
				for pos, v := range order {
					if v == k {
						order = append(order[:pos], order[pos+1:]...)
						break
					}
				}
			}
		} else {
			val := Int(int64(i))
			if _, ok := values[k]; !ok {
				order = append(order, k)
			}
			values[k] = val
			x.put(k, val)
		}
		if i%13 == 0 {
			x = x.clone(nil)
		}
		if len(order) != len(x.items) {
			t.Fatal("count", i)
		}
		list := true
		for j, v := range order {
			if v.text || v.i != int64(j) {
				list = false
			}
			if x.items[j] != (Pair{v.value(), values[v]}) {
				t.Fatal("order", i, j)
			}
		}
		if list != x.packed() {
			t.Fatal("list", i)
		}
		for _, probe := range pool {
			want, exists := values[probe]
			got, ok := x.lookup(probe)
			if ok != exists || got != want {
				t.Fatal("lookup", i, probe)
			}
		}
	}
}

// Only a published tree of plain data can reuse ownership validation.
// In particular, a reference may later point to a different owner or value.
func TestArrayValidationCache(t *testing.T) {
	vm := New()
	evaluate := func(src string) Value {
		t.Helper()
		v, err := vm.Eval(context.Background(), src)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	input := evaluate(`return [['id'=>1,'rows'=>[4,5,6]],['id'=>2,'rows'=>[]]];`)
	start := make(chan struct{})
	errors := make(chan error, 32)
	for i := 0; i < cap(errors); i++ {
		go func() {
			<-start
			local := New(WithLimits(Limits{MaxArray: 3}))
			for j := 0; j < 80; j++ {
				if err := local.Set("x", input); err != nil {
					errors <- err
					return
				}
			}
			errors <- nil
		}()
	}
	close(start)
	for i := 0; i < cap(errors); i++ {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
	}
	if input.arr().shape.Load() == 0 || New(WithLimits(Limits{MaxArray: 2})).Set("x", input) == nil {
		t.Fatal("nested width lost")
	}
	if err := vm.Set("x", input); err != nil {
		t.Fatal(err)
	}
	copy := evaluate(`$x[0]['rows'][0]=new stdClass;return $x;`)
	if err := vm.accept(copy); err != nil {
		t.Fatal(err)
	}
	if New().accept(copy) == nil {
		t.Fatal("object crossed a VM boundary")
	}
	if val := evaluate(`return $x[0]['rows'][1];`); val != Int(5) {
		t.Fatal(val)
	}
	v, _ := input.Lookup(Int(0))
	rows, _ := v.Lookup(String("rows"))
	if first, _ := rows.Lookup(Int(0)); first != Int(4) {
		t.Fatal("original modified")
	}
	for _, src := range []string{
		`return [[new stdClass]];`,
		`return [[fn()=>2]];`,
		`$n=1;return [[&$n]];`,
		`$a=[];$a[]=&$a;return [$a];`,
		`$a=[1];foreach($a as &$v){}return [$a];`,
	} {
		x := evaluate(src)
		if err := vm.accept(x); err != nil {
			t.Fatal(err)
		}
		if x.arr().shape.Load() != 0 || New().accept(x) == nil {
			t.Fatalf("cached or accepted %s", src)
		}
	}
	pure := evaluate(`return [1,2];`)
	if err := vm.accept(pure); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 256; i++ {
		pure = List(pure)
	}
	if err := vm.accept(pure); err != nil {
		t.Fatal(err)
	}
	if vm.accept(List(pure)) == nil {
		t.Fatal("nested depth limit bypassed")
	}
}

func TestIterationOrderChanges(t *testing.T) {
	// Preserve insertions after deletions through dense, string and mixed layouts.
	r := run{memory: 1 << 20}
	a := makeArray(0).arr()
	for i := 0; i < 139; i++ {
		a.append(Int(int64(i)))
	}
	a.startOrder(&r)
	next := int64(0)
	for i := 0; i < 138; i += 2 {
		off := a.refOffset(&next)
		if a.items[off].Value != Int(int64(i)) {
			t.Fatalf("unexpected next %d", i)
		}
		a.remove(key{i: int64(i)})
		a.remove(key{i: int64(i + 1)})
		a.put(stringKey(strconv.Itoa(i)+"z"), Int(int64(i)))
	}
	if a.items[a.refOffset(&next)].Value != Int(138) {
		t.Fatal("last numeric key")
	}
	for i := 0; i < 138; i += 2 {
		if a.items[a.refOffset(&next)].Value != Int(int64(i)) {
			t.Fatal(i)
		}
	}
	if a.refOffset(&next) != len(a.items) {
		t.Fatal("missing end")
	}
}

// Growth must not keep the old embedded pointers alive through the header.
func TestShortArrayGrowth(t *testing.T) {
	for n := 1; n <= inlinePairs; n++ {
		for _, grow := range []string{"reserve", "append", "string"} {
			a := makeArray(n).arr()
			for j := 0; j < n; j++ {
				a.append(List(Int(int64(j))))
			}
			old := a.items
			switch grow {
			case "reserve":
				a.reserve(37)
			case "append":
				a.append(Int(42))
			case "string":
				a.put(stringKey("more"), Int(99))
			}
			for j, was := range old {
				if was != (Pair{}) || a.items[j].Value.arr().items[0].Value != Int(int64(j)) {
					t.Fatalf("growth %s n=%d i=%d", grow, n, j)
				}
			}
		}
	}
}

func TestHostContainerAgreement(t *testing.T) {
	ints, wide := make([]int, 128), make([]int64, 129)
	for i := range ints {
		ints[i] = 17*i - 278
		wide[i] = int64(i-65) << 56
	}
	for _, x := range []any{
		ints, wide,
		[]int{-9, 42, 77, 9312}, []int64{1 << 62, -1 << 63}, []int(nil), []Value{Int(17), List(Bool(false))}, []string{"a", "", "z"}, []any{3, "4", nil, true, List(Int(4))},
		map[string]int64{"0": 12, "-0": 3, "08": 4, "-12": 5, "": 8}, map[string]string{"1": "1", "alpha": "x", "0": "test"},
		map[string]any{"2": 2, "1": 1, "-5": true, "a": "x", "b": nil, "c": 0, "d": 4, "e": 1, "f": 5}, map[string]Value{"01": Int(3), "3": Bool(true)},
	} {
		reference := converter(DefaultLimits())
		want, err := reference.container(x, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, err := FromGo(x)
		if err != nil || got.Kind() != KindArray || got.Len() != want.Len() || got.arr().shape.Load() != want.arr().shape.Load() {
			t.Fatalf("%T %v", x, err)
		}
		for j, p := range got.Pairs() {
			if p != want.arr().items[j] {
				t.Fatalf("%T %d: %v", x, j, p)
			}
		}
		for _, depth := range []int{63, 64} {
			fast, slow := converter(DefaultLimits()), converter(DefaultLimits())
			_, e1 := fast.value(x, depth)
			_, e2 := slow.container(x, depth)
			if (e1 == nil) != (e2 == nil) {
				t.Fatalf("%T depth=%d: %v %v", x, depth, e1, e2)
			}
		}
	}
}

func TestPairAt(t *testing.T) {
	for _, v := range []Value{Null(), String("ab"), Bool(false), List()} {
		if p, ok := v.PairAt(0); ok || p != (Pair{}) {
			t.Fatal(p, ok)
		}
	}
	vm := New()
	v, err := vm.Eval(context.Background(), `$x=["nested"=>7];$items=["07"=>null,"7"=>4,1000=>2,"last"=>5];$items["ref"]=&$x;
	unset($items[1000]);$items[1000]=9;return $items;`)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range v.Pairs() {
		got, ok := v.PairAt(i)
		if !ok || got != p {
			t.Fatalf("position %d: %v %t, want %v", i, got, ok, p)
		}
	}
	for _, i := range []int{-1, v.Len(), 1000, int(^uint(0) >> 1)} {
		if p, ok := v.PairAt(i); ok || p != (Pair{}) {
			t.Fatal(p, ok)
		}
	}
	zero, ok := v.PairAt(0)
	if !ok || zero.Key != String("07") || !zero.Value.IsNull() {
		t.Fatal(zero)
	}
	end, ok := v.PairAt(v.Len() - 1)
	if !ok || end.Key != Int(1000) || end.Value != Int(9) {
		t.Fatal(end)
	}
	// Read the nested value through a reference without Pairs marking
	// that new child shared first. Later PHP writes must separate it.
	if _, err = vm.Eval(context.Background(), `$x=["nested"=>77];`); err != nil {
		t.Fatal(err)
	}
	child, ok := v.PairAt(3)
	if !ok || child.Key != String("ref") || child.Value.Kind() != KindArray {
		t.Fatal(child, ok)
	}
	if _, err = vm.Eval(context.Background(), `$x["nested"]=99;`); err != nil {
		t.Fatal(err)
	}
	old, _ := child.Value.Lookup(String("nested"))
	after, _ := v.PairAt(3)
	changed, _ := after.Value.Lookup(String("nested"))
	if old != Int(77) || changed != Int(99) {
		t.Fatal(old, changed)
	}
}

func BenchmarkArrayIteration(b *testing.B) {
	in := make([]Value, 128)
	for i := range in {
		in[i] = Int(int64(i))
	}
	v := List(in...)
	for _, method := range []string{"Pairs", "PairAt"} {
		b.Run(method, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				var sum int64
				if method == "Pairs" {
					for _, p := range v.Pairs() {
						sum += p.Value.Int()
					}
				} else {
					for j := 0; j < v.Len(); j++ {
						p, _ := v.PairAt(j)
						sum += p.Value.Int()
					}
				}
				if sum != 8128 {
					b.Fatal(sum)
				}
			}
		})
	}
}

func TestLocalArrayStorage(t *testing.T) {
	p := linkedImage(t, `
 function project($v){$a=array_column($v,"v","id");return array_sum($a)+array_key_last($a);}
 function display($v){$a=[];foreach($v as $x)$a[]=sprintf("<%d>",$x);return implode(":",$a);}`)
	vm := New()
	if _, err := vm.Run(nil, p); err != nil {
		t.Fatal(err)
	}
	rows := make([]map[string]int64, 96)
	for i := range rows {
		rows[i] = map[string]int64{"v": int64(i + 1), "id": int64(i % 48)}
	}
	// A duplicate index must update the value, preserving the first position.
	serve := func() {
		v, e := FromGo(rows)
		if e != nil {
			t.Fatal(e)
		}
		total, e := vm.Call(nil, "project", v)
		if e != nil || total != Int(48*(49+96)/2+47) {
			t.Fatal(total, e)
		}
	}
	serve()
	backing := vm.spare
	if backing == nil || len(backing.items) != 0 || cap(backing.items) < 96 {
		t.Fatal("no retained private backing")
	}
	expect := String("<1>:<5>:<-13>")
	before, e := vm.Call(nil, "display", List(Int(1), Int(5), Int(-13)))
	if e != nil || before != expect || vm.spare != backing {
		t.Fatal(before, e)
	}
	for _, pair := range backing.items[:3] {
		if pair != (Pair{}) {
			t.Fatal("retained a string")
		}
	}
	serve()
	if vm.spare != backing || before != expect {
		t.Fatal("changed snapshot")
	}
	if err := vm.ResetForReuse(); err != nil || vm.spare != nil {
		t.Fatal("crossed session boundary", err)
	}
}
