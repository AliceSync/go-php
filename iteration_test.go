package php_test

import (
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestLiveForeach(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"explicit_values":   {`$n=1;$a=[&$n,3];$b=array_values($a);$n=7;return $a[0].':'.$b[0];`, "7:7"},
		"explicit_spread":   {`$n=3;$a=['t'=>&$n,&$n];$b=[4,...$a];$b[1]+=9;return $b["t"].':'.$a[0].':'.$n;`, "12:12:12"},
		"borrowed_copy":     {`$d=[1,2];foreach($d as &$v){$v++;}unset($v);$e=array_values($d);$f=[...$d];$g=$d;$d[0]=90;return $d[0].':'.$e[0].':'.$f[0].':'.$g[0];`, "90:2:2:2"},
		"retained_last":     {`$a=[1,3];foreach($a as &$v){$v+=1;}$b=$a;$b[0]=8;$v=10;return $a[0].':'.$b[0].':'.$b[1];`, "2:8:10"},
		"last_released":     {`$a=[2,3];foreach($a as &$v){++$v;}unset($v);$b=$a;$b[1]=70;return $a[1].':'.$b[1];`, "4:70"},
		"alias":             {`$a=[4,7,3];foreach($a as $k=>&$v){if($k===1)$y=&$v;}unset($v);$b=$a;$b[0]=9;$b[1]=11;return $a[0].':'.$a[1].':'.$y;`, "4:11:11"},
		"closure":           {`$a=[8,3];foreach($a as $k=>&$v){if(!$k)$inc=function() use (&$v){$v++;};}unset($v);$b=$a;$b[1]=7;$inc();return $a[0].':'.$b[0].':'.$a[1];`, "9:9:3"},
		"local":             {`function alter(&$a){foreach($a as &$v){$v++;}}$a=[8,2,7];alter($a);$b=$a;$a[2]=1;return $a[2].':'.$b[2];`, "1:8"},
		"nested_last":       {`$a=[1,2,3];foreach($a as &$v){foreach($a as &$x){++$x;}}unset($v,$x);$b=$a;$b[2]=66;return $a[0].':'.$a[2].':'.$b[2];`, "4:6:66"},
		"generator_end":     {`function alter(&$a){foreach($a as &$v){yield ++$v;}}$a=[3,7];foreach(alter($a) as $j){}$b=$a;$a[1]=1;return $a[1].':'.$b[1];`, "1:8"},
		"sort_alias":        {`$n=8;$a=[2,&$n,3];sort($a);$a[2]=6;return $n.':'.$a[2];`, "6:6"},
		"explicit_rebind":   {`$a=[2,3];foreach($a as &$v){$v++;}$q=7;$v=&$q;$b=$a;$a[1]=1;return $a[1].':'.$b[1].':'.$v;`, "1:4:7"},
		"unset_then_spread": {`$a=[3,6];foreach($a as &$v){}unset($v);$b=[...$a];$a[0]=8;$b[1]=12;return $b[0].':'.$a[1];`, "3:6"},
		"nested_copy":       {`$a=[[1],[2]];foreach($a as &$v){$v[0]+=1;}unset($v);$b=$a;$a[0][0]=9;return $a[0][0].':'.$b[0][0];`, "9:2"},
		"borrow_active":     {`$a=[1,3,4];foreach($a as $i=>&$v){if($i===0)$b=array_values($a);}unset($v);$a[0]=9;return $a[0].':'.$b[0];`, "9:1"},
		"borrow_spread":     {`$a=[1,3,4];foreach($a as $i=>&$v){if($i===0)$b=[...$a];}unset($v);$a[0]=9;return $a[0].':'.$b[0];`, "9:9"},
		"borrow_late":       {`$a=[1,3,4];foreach($a as $i=>&$v){if(!$i)$b=array_values($a);$v++;}unset($v);return $b[0].':'.$b[1].':'.$b[2];`, "2:4:5"},
		"literal":           {`$s='';for($i=2;$i<4;$i++)foreach([4,$i] as &$v){$s.=++$v;} return $s.':'.$v;`, "5354:4"},
		"call":              {`function data(){return [['a'=>6,7]];} $s='';foreach(data()[0] as $k=>&$n){$s.=$k.($n*=2);}return $s;`, "a12014"},
		"live": {`$a=['a'=>3,'b'=>9,'c'=>7,'d'=>8];$s='';
            foreach($a as $k=>&$n) {
                $s.=$k.$n;
                if($k==='b'){unset($a['a'],$a['c'],$a['b']);$a['a']=1;$a[]=6;}
            }
            return $s;`, "a3b9d8a106"},
		"nested": {`$a=[7,8,9,10];$s='';
            foreach($a as $k=>&$v){
                foreach($a as $j=>&$x){
                    $s.=$k.$j;
                    if($j===1){unset($a[1],$a[2]);}
                }
            } return $s;`, "0001033033"},
		"both": {`$a=[1,3,5]; $s='';
            foreach($a as $k=>&$n){$s.=$k;unset($a[$k]); if($n===1){$a[]=7;}}
            unset($n);$a[]=23;$a[]=14;foreach($a as $k=>&$n){$s.=$n;}return $s;`, "01232314"},
		"suspend": {`function rows(){$a=[1,2,3,4];foreach($a as $k=>&$v){yield $v;if($k===1)unset($a[0],$a[1]);}}
            $s='';foreach(rows() as $n){$s.=$n;}return $s;`, "1234"},
		"slot": {`$a=[[1,2],[3,4]];foreach($a[0] as &$v){$v+=6;} $v=3;return $a[0][0].':'.$a[0][1];`, "7:3"},
	} {
		t.Run(name, func(t *testing.T) {
			p, e := php.Compile(tc.src)
			must(t, e)
			b, e := p.MarshalBinary()
			must(t, e)
			q, e := php.LoadProgram(b)
			must(t, e)
			for _, program := range []*php.Program{p, q} {
				for _, fast := range []bool{false, true} {
					out, e := php.New(php.WithOptimizations(fast)).Run(ctx, program)
					want(t, out, e, php.String(tc.want))
				}
			}
		})
	}
}

func TestReferenceBoundaries(t *testing.T) {
	vm := php.New()
	for _, expr := range []string{"array_values($a)", "[...$a]", "['k'=>1]+$a"} {
		v, err := vm.Eval(ctx, "$n=1;$a=[&$n];return "+expr+";")
		must(t, err)
		if err = php.New().Set("foreign", v); err == nil {
			t.Fatal("exported reference accepted", expr)
		}
		must(t, vm.Set("n", int64(77)))
		if val, ok := v.Lookup(php.Int(0)); !ok || val != php.Int(77) {
			t.Fatal(expr, val)
		}
	}
	_, err := vm.Eval(ctx, `$a=[1,2];foreach($a as &$x){$x++;}`)
	must(t, err)
	must(t, vm.Set("x", int64(13)))
	v, err := vm.Eval(ctx, `unset($x);$b=$a;$a[1]=8;return $b[1];`)
	want(t, v, err, php.Int(13))
}
