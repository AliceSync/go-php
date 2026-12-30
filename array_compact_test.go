package php_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Uniqueness after PHP key conversion is what permits direct insertion
// from Go string maps. Cover the reflect and concrete conversion paths.
func TestStringMapKeyBoundaries(t *testing.T) {
	keys := []string{"", "-0", "0", "00", "-01", "+1", "1", "01", " 1", "1 ", "1.0", "1e0", "1_0", "10", "-1", "--1", "9223372036854775807", "9223372036854775808", "-9223372036854775808", "-9223372036854775809"}
	slices.Sort(keys)
	input := map[string]int64{}
	var entries []php.Pair
	for i, key := range keys {
		input[key] = int64(i)
		entries = append(entries, php.Pair{Key: php.String(key), Value: php.Int(int64(i))})
	}
	want, err := php.Array(entries...)
	must(t, err)
	type custom map[string]int64
	for _, src := range []any{input, custom(input)} {
		v, err := php.FromGo(src)
		must(t, err)
		if v.Len() != len(keys) || !slices.Equal(v.Pairs(), want.Pairs()) {
			t.Fatalf("%T: %#v", src, v.Pairs())
		}
		for i, k := range keys {
			if n, ok := v.Lookup(php.String(k)); !ok || n != php.Int(int64(i)) {
				t.Fatal(k, n, ok)
			}
		}
	}
}

func TestOffsetUpdates(t *testing.T) {
	for i, src := range []string{
		`$a=[1,2];$x=$a;$a[1]+=7;$a[1]-=2;`,
		`$a=["07"=>[1,2],7=>[3,4]];$x=$a["07"];$a["07"][1]+=9;$a["7"][0]-=7;`,
		`$a=[[1,2]];$x=$a;$a[0][1]+=3;`,
		`$x=1;$a=[&$x];$a[0]+=7;$a[0]=9;`,
		`$x=[1];$a=[&$x];$a[0][0]+=7;`,
		`$a=[1,2];foreach($a as &$v){$a[0]+=1;$a[1]=2;}unset($v);`,
		`$a=[PHP_INT_MAX,PHP_INT_MIN,0];$a[0]+=1;$a[1]-=1;$a[2]-=PHP_INT_MIN;`,
		`$a=[1,2];$a[null]+=4;$a[true]+=6;$a[2.5]=7;$a[3.5]+=1;`,
		`$a=["2",3];$a[0]+=3;$a[1]*=2;$a[1]+=0.5;`,
		`$a=[[["x"=>3]]];$a[0][0]["x"]-=1;`,
		`$a=[1,2];$a[2]=($a=[3,4]);$a[2][1]+=1;`,
		`$a=[];$a["k"]=1;$a["v"]=$a;$a["v"]["k"]+=5;`,
		`$a=[1,2];$x=$a;$a[[]]+=1;`,
		`$a=[1,2];$x=$a;$a[[]]=1;`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, err := php.Compile(src + `return [$a,$x];`)
			must(t, err)
			checkPlanBudget(t, p, nil, true)
			for n := 1; n <= 6; n++ {
				sameExecution(t, p, php.Limits{MaxArray: n}, nil)
			}
		})
	}
}

// Change a live array from packed to dense to hashed, then back to a
// tiny list. The next visited element is determined by insertion order.
func TestCursorAcrossIndexChanges(t *testing.T) {
	for _, fast := range []bool{true, false} {
		vm := php.New(php.WithOptimizations(fast))
		v, err := vm.Eval(context.Background(), `
			$a=[0,1,2,3,4,5,6,7,8,9,10,11];
			$out=[];
			foreach ($a as $k => &$v) {
				$out[]=$k;
				if ($k===0) {
					unset($a[1]);$a['tmp']=12;unset($a['tmp']);
					unset($a[2],$a[3],$a[4]);
					$a[]=13;
					$a['last']=14;
				}
			}
			return $out;`)
		must(t, err)
		expect := php.List(php.Int(0), php.Int(5), php.Int(6), php.Int(7), php.Int(8), php.Int(9), php.Int(10), php.Int(11), php.Int(12), php.String("last"))
		if !slices.Equal(v.Pairs(), expect.Pairs()) {
			t.Fatal(v.Pairs())
		}
	}
}

// A named slice follows the reflection path and provides a per-row
// reference for key normalization, field order, limits and errors.
func TestFromGoRecordBatch(t *testing.T) {
	type generic []map[string]any
	rows := []map[string]any{
		nil, {}, {"id": 1, "k": []int{1, 2}}, {"k": []int{4}, "id": 2},
		{"k": 3, "same-size": nil}, {"same-size": true, "k": "v"},
		{"-2": 7, "2": 8}, {"2": 1, "-2": 2}, {"": true, "00": "a"}, {"": false, "00": "b"},
	}
	for n := 7; n <= 9; n++ {
		for j := range 3 {
			m := map[string]any{}
			for k := range n {
				m[fmt.Sprintf("field%d", k)] = j + k
			}
			rows = append(rows, m)
		}
	}
	vm := php.New()
	must(t, vm.Set("a", rows))
	must(t, vm.Set("b", generic(rows)))
	got, err := vm.Eval(ctx, `if ($a !== $b) return false;
		$copy=$a; $a[3]["k"][0]=90; $a[6][]=3; $a[8][]=10;
		return $copy===$b && $a[2]["k"][0]===1 && $copy[3]["k"][0]===4
			&& array_keys($a[6])===[-2,2,3] && array_keys($a[8])===["","00",0];`)
	want(t, got, err, php.Bool(true))
	loop := []map[string]any{{"a": 1}, {"a": nil}}
	loop[1]["a"] = loop
	for _, bad := range [][]map[string]any{
		loop, {{"a": 1, "b": 2}, {"a": uint64(1) << 63, "b": make(chan int)}},
		{{"b": 1, "c": 2}, {"a": make(chan int), "b": uint64(1) << 63}},
	} {
		_, fast := php.FromGo(bad)
		_, slow := php.FromGo(generic(bad))
		if fast == nil || slow == nil || fast.Error() != slow.Error() {
			t.Fatalf("conversion errors differ: %v, %v", fast, slow)
		}
	}
}
