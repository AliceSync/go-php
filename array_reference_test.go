package php_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

type referenceCase struct{ name, source string }

// These are fixed PHP programs shared with the optional native test.
// Each returns a strict boolean so plain go test needs no PHP executable.
func referenceCases() []referenceCase {
	cases := []referenceCase{
		{"ordinary", `$a=[2,3];$b=$a;$b[0]=9;return [$a[0],$b[0]]===[2,9];`},
		{"one-left", `$a=[2,3];$x=&$a[0];$y=&$x;unset($x);$b=$a;$b[0]=9;return [$a[0],$y]===[9,9];`},
		{"all-unset", `$a=[2,3];$x=&$a[0];$y=&$x;unset($x,$y);$b=$a;$b[0]=9;return [$a[0],$b[0]]===[2,9];`},
		{"rebound", `$a=[2,3];$x=&$a[0];$x=&$a[1];$b=$a;$b[0]++;$b[1]++;return [$a,$b,$x]===[[2,4],[3,4],4];`},
		{"literal", `$x=2;$a=[&$x];unset($x);$b=$a;$b[0]=9;return [$a,$b]===[[2],[9]];`},
		{"duplicate-member", `$x=2;$a=[&$x,&$x];unset($x);$b=$a;$b[0]=9;return [$a,$b]===[[9,9],[9,9]];`},
		{"removed-member", `$a=[2,3];$a[1]=&$a[0];unset($a[1]);$b=$a;$b[0]=9;return [$a,$b]===[[2],[9]];`},
		{"removed-index", `$a=['k'=>2,4=>8];$x=&$a['k'];unset($x);$b=$a;$b['k']++;$b[]=7;return $a===['k'=>2,4=>8]&&$b===['k'=>3,4=>8,5=>7];`},
		{"nested-value", `$a=[[2]];$x=&$a[0];unset($x);$b=$a;$b[0][0]=9;return [$a,$b]===[[[2]],[[9]]];`},
		{"nested-before", `$a=[[2]];$x=&$a[0][0];$b=$a;$b[]=3;unset($x);$b[0][0]=9;return $a===[[2]];`},
		{"nested-after", `$a=[[2]];$x=&$a[0][0];$b=$a;$b[0][]=3;unset($x);$b[0][0]=9;return $a===[[9]];`},
		{"nested-owner", `$a=[2];$q=[[[&$a[0]]]];$b=$a;$b[0]=9;return [$a[0],$q[0][0][0]]===[9,9];`},
		{"nested-drop", `$a=[2];$q=[[[&$a[0]]]];unset($q[0][0]);$b=$a;$b[0]=9;return $a===[2];`},
		{"foreach-unset", `$a=[2,3];foreach($a as &$v){}unset($v);$b=$a;$b[0]=9;$b[1]=8;return $a===[2,3];`},
		{"foreach-escape", `$a=[2,3];foreach($a as &$v){$x=&$v;break;}unset($v);$b=$a;$b[0]=9;return $x===9&&$a[0]===9;`},
		{"foreach-release", `$a=[2,3];foreach($a as &$v){$x=&$v;}unset($v,$x);$b=$a;$b[1]=9;return $a===[2,3];`},
		{"function-return", `$make=static function(){$x=2;return [&$x];};$a=$make();$b=$a;$b[0]=9;return $a===[2];`},
		{"exception", `$a=[2];$f=static function(&$x){throw new Exception;};try{$f($a[0]);}catch(Exception $e){}$b=$a;$b[0]=9;return $a===[2];`},
		{"closure-live", `$a=[2];$x=&$a[0];$f=function()use(&$x){return $x;};unset($x);$b=$a;$b[0]=9;return $f()===9&&$a===[9];`},
		{"closure-gone", `$a=[2];$x=&$a[0];$f=function()use(&$x){return $x;};unset($x,$f);$b=$a;$b[0]=9;return $a===[2];`},
		{"capture-value", `$a=[2];$x=&$a[0];$f=fn()=>$x;unset($x);$b=$a;$b[0]=9;return $f()===2&&$a===[2];`},
		{"static", `$a=[2];$f=static function(&$a){static $x=2;$a[0]=&$x;};$f($a);$b=$a;$b[0]=9;return $a===[9];`},
		{"property", `$a=[2];$o=new stdClass;$o->v=&$a[0];$b=$a;$b[0]=9;return $o->v===9&&$a===[9];`},
		{"property-gone", `$a=[2];$o=new stdClass;$o->v=&$a[0];unset($o->v);$b=$a;$b[0]=9;return $a===[2];`},
		{"paused", `$a=[2];$f=function(&$x){yield 0;};$g=$f($a[0]);$g->rewind();$b=$a;$b[0]=9;return $a===[9];`},
		{"finished", `$a=[2];$f=function(&$x){yield 0;};$g=$f($a[0]);foreach($g as $v){}$b=$a;$b[0]=9;return $a===[2];`},
		{"discarded", `$a=[2];$f=function(&$a){foreach($a as &$v){yield 0;}};$g=$f($a);$g->rewind();unset($g);$b=$a;$b[0]=9;return $a===[2];`},
		{"self", `$a=[2];$a[]=&$a;$b=$a;unset($a);$c=$b;$b[0]=9;$b[1][0]=11;return [$b[0],$b[1][0],$c[0],$c[1][0]]===[9,11,2,11];`},
		{"cyclic-array", `$a=[2];$q=[];$q[]=&$q;$q[]=&$a[0];unset($q);$b=$a;$b[0]=9;return $a===[9];`},
		{"broken-array", `$a=[2];$q=[];$q[]=&$q;$q[]=&$a[0];unset($q[0],$q);$b=$a;$b[0]=9;return $a===[2];`},
		{"cyclic-object", `$a=[2];$o=new stdClass;$o->v=&$a[0];$o->me=$o;unset($o);$b=$a;$b[0]=9;return $a===[9];`},
		{"broken-object", `$a=[2];$o=new stdClass;$o->v=&$a[0];$o->me=$o;unset($o->me,$o);$b=$a;$b[0]=9;return $a===[2];`},
		{"zip", `$a=[2];$x=&$a[0];unset($x);$b=array_map(null,$a,$a);$b[0][0]=9;return [$a,$b]===[[9],[[9,9]]];`},
		{"removed-during-filter", `$a=[2,3];$q=[&$a[0],&$a[1]];$b=array_filter($a,function($v)use(&$q){if($v===3)unset($q[1]);return true;});unset($q);$b[0]=8;$b[1]=9;return $a===[8,3];`},
		{"packed-cursor", `$a=[2,3];unset($a[1]);$x=&$a[0];$b=array_merge([],$a);unset($x);$b[0]=9;$b[]=4;return $a===[2]&&$b===[9,2=>4];`},
		{"packed-restored", `$a=[0,1,2,3,4];unset($a[4],$a[3]);$a[3]=6;$a[]=7;return array_keys($a)===[0,1,2,3,4];`},
		{"mixed-restored", `$a=[0,1,2,3,4];$a['k']=1;unset($a['k'],$a[4],$a[3]);$a[3]=6;$a[]=7;return array_keys($a)===[0,1,2,3,5];`},
		{"sparse-grow", `$a=[0,1,2,3,4];$a[15]=5;unset($a[15]);$x=&$a[0];$b=array_merge([],$a);unset($x);$b[0]=9;$b[]=8;return $a[0]===0&&array_key_last($b)===16;`},
		{"sparse-convert", `$a=[0,1,2,3];$a[8]=5;unset($a[8]);$x=&$a[0];$b=array_merge([],$a);unset($x);$b[0]=9;$b[]=8;return $a[0]===9&&array_key_last($b)===4;`},
		{"retained-width", `$a=[];for($i=0;$i<9;$i++)$a[]=$i;for($i=8;$i>=0;$i--)unset($a[$i]);$a[0]=2;$a[15]=1;unset($a[15]);$b=array_merge($a,[]);$b[]=8;return array_key_last($b)===16;`},
		{"non-list", `$a=[8=>2];$x=&$a[8];$b=array_merge([],$a);unset($x);$b[0]=9;return $a===[8=>9]&&$b===[9];`},
		{"mixed-history", `$a=[2,3];$a['k']=1;unset($a['k']);$x=&$a[0];$b=array_values($a);unset($x);$b[0]=9;return array_is_list($a)&&$a===[9,3];`},
		{"sorted", `$a=[2,3];asort($a);$x=&$a[0];$b=array_values($a);unset($x);$b[0]=9;return $a===[9,3];`},
		{"subset-cursor", `$a=[2,3,2,4];unset($a[3]);$b=array_intersect($a,[2]);$c=array_unique($a,SORT_NUMERIC);$b[]=7;$c[]=8;return $b===[2,2=>2,4=>7]&&$c===[2,3,4=>8];`},
		{"active-loop", `$a=[2];$q=[&$a[0]];foreach($q as $v){unset($q);$b=$a;$b[0]=9;}return $a===[9];`},
		{"active-reference-loop", `$a=[2];$q=[&$a[0]];foreach($q as &$v){unset($q,$v);$b=$a;$b[0]=9;}return $a===[9];`},
		{"loop-replace", `$a=[2];$q=[&$a[0]];foreach($q as &$v){$q=[];unset($v);$b=$a;$b[0]=9;}return $a===[2];`},
		{"loop-new-source", `$a=[1,2];$s=[];foreach($a as &$v){$s[]=$v;if(count($s)===1)$a=[5,6];}return $s===[1,5,6];`},
		{"loop-rebind", `$a=[1,2];$x=[5,6];$s=[];foreach($a as &$v){$s[]=$v;if(count($s)===1)$a=&$x;}return $s===[1,2]&&$a===[5,6];`},
		{"loop-cow", `$a=[1,2,3];$s=[];foreach($a as $k=>&$v){$s[]=$k;$v++;if($k===0){$b=$a;unset($a[1]);$a[]=4;}}return $s===[0,2,3]&&$a===[2,2=>4,5]&&$b===[2,2,3];`},
		{"loop-sort", `$a=[3,1,2];$s=[];foreach($a as $k=>&$v){$s[]=$v;if($k===0)sort($a);}return $s===[3,2,3]&&$a===[1,2,3];`},
		{"suspended-replace", `$f=static function(&$a){foreach($a as &$v)yield $v;};$a=[2,3];$g=$f($a);$g->rewind();$a=[5,6];$g->next();return $g->current()===5;`},
		{"loop-break", `$a=[2];foreach([&$a[0]] as $v){break;}$b=$a;$b[0]=9;return $a===[2];`},
		{"loop-unwind", `$a=[2];try{foreach([&$a[0]] as $v){throw new Exception;}}catch(Exception $e){}$b=$a;$b[0]=9;return $a===[2];`},
		{"loop-suspended", `$a=[2];$f=static function(&$a){foreach([&$a[0]] as $v){yield 1;}};$g=$f($a);$g->rewind();$b=$a;$b[0]=9;return $a===[9];`},
		{"loop-discarded", `$a=[2];$f=static function(&$a){foreach([&$a[0]] as $v){yield 1;}};$g=$f($a);$g->rewind();unset($g);$b=$a;$b[0]=9;return $a===[2];`},
		{"pending-array", `$a=[2];$f=static function(&$a){$b=$a;$b[0]=9;return $b;};$q=[&$a[0],$f($a)];return $a===[9]&&$q===[9,[9]];`},
		{"pending-argument", `$a=[2];$f=static function(&$a){$b=$a;$b[0]=9;return $b;};$q=array_merge([&$a[0]],$f($a));return $a===[9]&&$q===[9,9];`},
		{"transferred-argument", `$a=[2];$f=static function($q,&$a){unset($q);$b=$a;$b[0]=9;};$f([&$a[0]],$a);return $a===[2];`},
		{"filter-input", `$a=[2];$q=[&$a[0]];$b=array_filter($q,function($v)use(&$a,&$q){unset($q[0]);$c=$a;$c[0]=9;return true;});return $a===[9]&&$b===[9];`},
		{"map-partial-result", `$a=[2];$q=array_map(static function($v)use(&$a){if($v===1)return [&$a[0]];$c=$a;$c[0]=9;return $c;},[1,2]);return $a===[9]&&$q===[[9],[9]];`},
		{"map-unwind", `$a=[2];try{array_map(static function($v)use(&$a){if($v===1)return [&$a[0]];throw new Exception;},[1,2]);}catch(Exception $e){}$b=$a;$b[0]=9;return $a===[2];`},
		{"unpack-early-ref", `$a=[2];$g=static function(&$a){$a[0]+=3;return [0];};$f=static function(&$v,$y){return ++$v;};return [$f(...$a,...$g($a)),$a]===[6,[6]];`},
		{"unpack-early-value", `$a=[2];$x=&$a[0];$g=static function(&$a){$a[0]+=3;return [0];};$f=static function($v,$y){return ++$v;};return [$f(...$a,...$g($a)),$x]===[3,5];`},
		{"unpack-early-replace", `$a=[2];$g=static function(&$a){$a=[7];return 1;};$f=static function(&$v,$y){return ++$v;};return [$f(...$a,y:$g($a)),$a]===[3,[7]];`},
		{"unpack-early-named", `$a=['v'=>2];$x=&$a['v'];$g=static function(&$a){unset($a['v']);return 0;};$f=static function(&$v,$y){return ++$v;};return [$f(...$a,y:$g($a)),$a,$x]===[3,[],3];`},
		{"unpack-early-offset", `$a=[2];$g=static function(&$a){$a[0]++;return [1];};$f=static function($l,$m,&$v,$y){return ++$v;};return [$f(0,...[1],...$a,...$g($a)),$a]===[4,[4]];`},
		{"unpack-early-generator", `$a=[2];$g=static function(&$a){$a[0]++;yield 1;};$f=static function(&$v,$s){return ++$v;};return [$f(...$a,...$g($a)),$a]===[4,[4]];`},
		{"unpack-first-class", `$a=[2];$g=static function(&$a){$a[0]++;return [1];};$h=static function(&$v,$s){return ++$v;};$f=$h(...);return [$f(...$a,...$g($a)),$a]===[4,[4]];`},
		{"unpack-iterator-temp", `$g=static function(){yield 5;};$f=static function(&$x){return ++$x;};return $f(...$g())===6;`},
		{"unpack-iterator-builtin", `$a=[3,1];$g=static function()use($a){yield 'array'=>$a;};return sort(...$g())&&$a===[3,1];`},
		{"unpack-early-sort", `$a=[[3,1,2]];$g=static function(&$a){$a[0][0]=4;return [SORT_NUMERIC];};sort(...$a,...$g($a));return $a===[[1,2,4]];`},
		{"unpack-early-count", `$a=['xy','z','xyxy',0];$x=&$a[3];$g=static function(&$a){$a=[];return [];};$s=str_replace(...$a,...$g($a));return [$s,$x,$a]===['zz',2,[]];`},
		{"sort-revisit", `$a=['b','a'];$x=&$a[0];unset($x);$b=$a;sort($b);$b[1]='z';return $a===['b','a']&&$b===['a','z'];`},
		{"unpack", `$a=[2,3];$b=$a;$f=function(&$v,&$s){$v++;$s+=2;};$f(...$a);$c=$a;$c[0]=9;return [$a,$b,$c]===[[3,5],[2,3],[9,5]];`},
		{"unpack-named", `$a=['s'=>2,'v'=>3];$f=function(&$v,&$s){$v++;$s+=3;};$f(...$a);return $a===['s'=>5,'v'=>4];`},
		{"unpack-alias", `$a=[2];$b=&$a;$f=function(&$v,&$s){$v++;$s+=2;};$f(...$a,...$b);return $a===[5];`},
		{"unpack-expression", `$a=[[2]];$o=new stdClass;$o->p=[3];$f=function(&$v){return ++$v;};return [$f(...$a[0]),$f(...$o->p),$a,$o->p]===[3,4,[[2]],[3]];`},
		{"unpack-existing", `$a=[2];$x=&$a[0];$b=$a;$f=function(&$v){$v++;};$f(...$b);return [$a,$b,$x]===[[3],[3],3];`},
		{"unpack-builtin", `$a=['array'=>[3,1,2]];$b=$a;sort(...$a);return $a===['array'=>[1,2,3]]&&$b===['array'=>[3,1,2]];`},
	}
	// A live cell is shared when the member is actually copied. With
	// lazy operators, unsetting it between assignment and write matters.
	for _, op := range []struct {
		name, expr string
		lazy       bool
	}{
		{"assign", "$a", true}, {"values", "array_values($a)", true}, {"merge-left", "array_merge([],$a)", true},
		{"merge-right", "array_merge($a,[])", true}, {"map", "array_map(null,$a)", true}, {"iterator", "iterator_to_array($a)", true},
		{"diff-empty", "array_diff($a,[])", true}, {"merge", "array_merge($a)", false}, {"spread", "[...$a]", false},
		{"union", "$a+[]", false}, {"slice", "array_slice($a,0)", false}, {"chunk", "array_chunk($a,2)[0]", false},
		{"combine", "array_combine([0,1],$a)", false}, {"intersect", "array_intersect($a)", false},
		{"filter", "array_filter($a)", false}, {"unique", "array_unique($a)", false}, {"reverse", "array_reverse($a,true)", false},
	} {
		for _, when := range []struct {
			name, before, after string
			shared              bool
		}{
			{"live", "", "", true},
			{"unset-before", "unset($x);", "", false},
			{"unset-after", "", "unset($x);", !op.lazy},
			{"after-write", "", "$b[1]=51;unset($x);", true},
			{"retired-copy", "", "$b[1]=51;unset($x,$b);$b=$a;", false},
		} {
			first := 2
			if when.shared {
				first = 9
			}
			code := fmt.Sprintf(`$a=[2,3];$x=&$a[0];%s$b=%s;%s$b[0]=9;return [$a[0],$b[0]]===[%d,9];`, when.before, op.expr, when.after, first)
			cases = append(cases, referenceCase{op.name + "/" + when.name, code})
		}
	}
	// Cover the full binding scan when the quick variable probe is
	// bounded, and a pending argument across a long call.
	var scope strings.Builder
	for i := 0; i < 140; i++ {
		fmt.Fprintf(&scope, "$pad%d=%d;", i, i)
	}
	cases = append(cases,
		referenceCase{"wide-live", scope.String() + `$a=[2];$x=&$a[0];$b=$a;$b[0]=9;return $a===[9];`},
		referenceCase{"wide-dropped", scope.String() + `$a=[2];$x=&$a[0];unset($x);$b=$a;$b[0]=9;return $a===[2];`},
		referenceCase{"long-call", `$a=[2];$g=static function(&$a){$b=$a;$b[0]=9;return $b;};$f=static function(...$v){return $v[0][0];};return $f([&$a[0]],` + strings.Repeat("1,", 255) + `$g($a))===9;`},
	)
	return cases
}

func TestArrayReferenceLifetime(t *testing.T) {
	for _, tc := range referenceCases() {
		t.Run(tc.name, func(t *testing.T) {
			for _, src := range []string{tc.source, "$run=static function(){" + tc.source + "};return $run();"} {
				p, err := php.Compile(src)
				must(t, err)
				data, err := p.MarshalBinary()
				must(t, err)
				q, err := php.LoadProgram(data)
				must(t, err)
				for _, fast := range []bool{true, false} {
					vm := php.New(php.WithOptimizations(fast))
					for _, prog := range []*php.Program{p, q} {
						v, err := vm.Run(ctx, prog)
						if err != nil || v != php.Bool(true) {
							t.Fatalf("fast=%t loaded=%t: %v %v\n%s", fast, prog == q, v, err, src)
						}
						must(t, vm.ResetForReuse())
					}
				}
			}
		})
	}
}

func TestArrayReferenceBudget(t *testing.T) {
	for _, src := range []string{
		`$a=[1,2,3];foreach($a as $k=>&$v){$v++;if($k===0){unset($a[1]);$b=$a;$a[]=4;}}return [$a,$b];`,
		`$a=[2];$g=static function(&$a){$a[0]++;yield 1;};$f=static function(&$v,$s){return ++$v;};return [$f(...$a,...$g($a)),$a];`,
		`$a=[2];foreach([&$a[0]] as $v){$b=$a;$b[0]=9;}return $a;`,
		`$a=[2];$q=array_map(static function($v)use(&$a){if($v===1)return [&$a[0]];$c=$a;$c[0]=9;return $c;},[1,2]);return [$a,$q];`,
		`$a=[2];$f=static function(&$a){$b=$a;$b[0]=9;return $b;};$q=array_merge([&$a[0]],$f($a));return [$a,$q];`,
		`$a=[2,3];$x=&$a[0];unset($x);$b=$a;$b[1]++;$b[0]=9;return [$a,$b];`,
		`$a=[2,3];$q=[&$a[0],&$a[1]];$b=array_chunk($a,1);$b[0][0]=9;return [$a,$q,$b];`,
		`$a=[2,3];$q=[];$q[]=&$q;$q[]=&$a[0];unset($q);$b=[...$a];$b[0]=9;return [$a,$b];`,
		`$a=['v'=>2];$f=static function(&$v){$v++;};$f(...$a);$b=$a;$b['v']=3;return $a;`,
	} {
		p, err := php.Compile(src)
		must(t, err)
		checkPlanBudget(t, p, nil, true)
	}

	// Interrupt a traversal, then use the same VM with a full allowance.
	// Neither a half-copied table nor a partial alias index may escape.
	p, err := php.Compile(`$b=$a;$b[0]=9;return $a[0]===9&&$q[0]===9;`)
	must(t, err)
	for _, fast := range []bool{true, false} {
		vm := php.New(php.WithOptimizations(fast))
		_, err := vm.Eval(ctx, `$a=[2];$q=[&$a[0]];for($i=0;$i<512;$i++)$q[]=$i;`)
		must(t, err)
		for _, test := range []struct {
			l     php.Limits
			kind  php.LimitKind
			limit int64
		}{
			{php.Limits{MaxSteps: 64}, php.LimitSteps, 64},
			{php.Limits{MaxMemory: 2048}, php.LimitMemory, 2048},
		} {
			v, err := vm.Run(limitedContext(t, ctx, test.l), p)
			assertLimit(t, err, test.kind, test.limit, false)
			if v != php.Null() {
				t.Fatal(v)
			}
			v, err = vm.Eval(ctx, `return $a[0]===2&&$q[0]===2;`)
			want(t, v, err, php.Bool(true))
		}
		v, err := vm.Run(ctx, p)
		want(t, v, err, php.Bool(true))
	}
}

func TestArrayReferenceMultipleChunks(t *testing.T) {
	// All 256 chunks can use one scan. A rescan for each result would
	// exhaust the step budget before any member was written.
	const code = `$a=[];$holder=[];
 for($i=0;$i<256;$i++){$a[]=$i;$holder[]=&$a[$i];}
 $c=array_chunk($a,1);$c[0][0]=41;$c[255][0]=42;
 return [$a[0],$a[255],$holder[255]]===[41,42,42];`
	for _, fast := range []bool{true, false} {
		v, e := php.New(php.WithOptimizations(fast), php.WithLimits(php.Limits{MaxSteps: 15000, MaxMemory: 1 << 20})).Eval(ctx, code)
		want(t, v, e, php.Bool(true))
	}
}

func TestArrayReferenceFilterScan(t *testing.T) {
	// A proved integer predicate can reuse its alias index across calls.
	// An arbitrary callback is covered by removed-during-filter above.
	const code = `$a=[];for($i=0;$i<256;$i++){$a[]=$i;$x=&$a[$i];}unset($x);
 $b=array_filter($a,static fn($v)=>$v>0);$b[1]=9;
 return $a[1]===1&&count($b)===255;`
	p, e := php.Compile(code)
	must(t, e)
	limits := php.Limits{MaxSteps: 15000, MaxMemory: 1 << 20}
	sameExecution(t, p, limits, nil)
	v, e := php.New(php.WithLimits(limits)).Run(ctx, p)
	want(t, v, e, php.Bool(true))
}

func TestArrayReferenceUnpackedHostWrite(t *testing.T) {
	for _, fast := range []bool{true, false} {
		vm := php.New(php.WithOptimizations(fast))
		must(t, vm.Register("update", func(c *php.Call, args []php.Value) (php.Value, error) {
			if len(args) != 2 || args[0] != php.Int(2) || args[1] != php.Int(3) {
				t.Fatalf("unexpected arguments %v", args)
			}
			if err := c.SetArg(0, php.Int(7)); err != nil {
				return php.Null(), err
			}
			return php.Null(), c.SetArg(1, php.Int(8))
		}))
		v, e := vm.Eval(ctx, `$a=[4=>2,9=>3];$x=&$a[9];$b=$a;update(...$a);
        return $x===8&&$a===[4=>7,9=>8]&&$b===[4=>2,9=>8];`)
		want(t, v, e, php.Bool(true))
	}
}

func TestArrayReferenceUnpackDispatch(t *testing.T) {
	// The signature must be available before the next argument is
	// evaluated. Looking it up must not call __invoke or autoload.
	const prelude = `
function update(&$v,$y){return ++$v;}
class Editor {
  public function write(&$v,$y){return ++$v;}
  public static function apply(&$v,$y){return ++$v;}
  public function __invoke(&$v,$y){return ++$v;}
}
$o=new Editor;
$m='write';
$g=static function(&$a){$a[0]++;return [7];};
$a=[2];`
	for _, target := range []string{
		"'update'", "update(...)", "$o", "$o->write(...)", "[$o,'write']",
		"'Editor::apply'", "['Editor','apply']",
	} {
		t.Run(target, func(t *testing.T) {
			src := prelude + "$f=" + target + `;$x=$f(...$a,...$g($a));return $x===4&&$a===[4];`
			p, e := php.Compile(src)
			must(t, e)
			raw, e := p.MarshalBinary()
			must(t, e)
			q, e := php.LoadProgram(raw)
			must(t, e)
			for _, prog := range []*php.Program{p, q} {
				sameExecution(t, prog, php.Limits{}, nil)
				v, e := php.New().Run(ctx, prog)
				want(t, v, e, php.Bool(true))
			}
		})
	}
	for _, call := range []string{"update", "Editor::apply", "$o->write", "$o->$m"} {
		src := prelude + "$x=" + call + `(...$a,...$g($a));return $x===4&&$a===[4];`
		p, e := php.Compile(src)
		must(t, e)
		checkPlanBudget(t, p, nil, true)
		v, e := php.New().Run(ctx, p)
		want(t, v, e, php.Bool(true))
	}
}

func TestArrayReferenceHostRemovedKey(t *testing.T) {
	for _, replacement := range []any{nil, []int64{3}} {
		vm := php.New()
		must(t, vm.Register("replace", func(c *php.Call, _ []php.Value) (php.Value, error) {
			if e := c.Set("a", replacement); e != nil {
				return php.Null(), e
			}
			err := c.SetArg(0, php.Int(9))
			return php.Bool(errors.Is(err, php.ErrorKind("Error"))), nil
		}))
		v, e := vm.Eval(ctx, `$a=[5=>2];return replace(...$a)&&!isset($a[5]);`)
		want(t, v, e, php.Bool(true))
	}
}

func TestArrayReferenceScopeAcrossIncludes(t *testing.T) {
	m, err := php.CompileModules(map[string]string{
		"main.php": `function check($drop){
    $a=[2];require 'bind.php';if($drop)require 'release.php';
    $b=$a;$b[0]=9;return $a[0];}
    return [check(false),check(true)]===[9,2];`,
		"bind.php":    `$extra=[&$a[0]];`,
		"release.php": `unset($extra);`,
	})
	must(t, err)
	for _, fast := range []bool{true, false} {
		v, e := php.New(php.WithModules(m), php.WithOptimizations(fast)).RunFile(ctx, "main.php")
		want(t, v, e, php.Bool(true))
	}
}
