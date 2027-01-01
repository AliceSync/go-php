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
		{"one-diff-lazy", `$a=[1=>8];$x=&$a[1];$b=array_diff($a,[7]);unset($x);$b[1]=9;return [$a,$b]===[[1=>8],[1=>9]];`},
		{"one-diff-history", `$a=[7,90=>8];unset($a[90]);$b=array_diff($a,[8],[9]);$c=array_diff($a,[3],[7]);$b[]=6;$c[]=6;return [$b,$c]===[[7,91=>6],[6]];`},
		{"one-diff-string", `class DiffProbe {
 public static $log='';
 public $n;
 function __construct($n){$this->n=$n;}
 function __toString():string{self::$log.=$this->n;return $this->n;}
}
 $x=new DiffProbe("x");$y=new DiffProbe("y");
 $a=array_diff([$x],[$y,$x,new stdClass],[new stdClass]);
 $b=array_diff([$y],[]);
 return $a===[]&&$b===[$y]&&DiffProbe::$log==="xyxy";`},
		{"one-diff-validate", `try{array_diff([2],[2],false);}catch(TypeError $e){return true;}return false;`},
		{"one-diff-alias-chain", `$a=array_intersect([7,8,9],[2,3,4]);$b=[7,8,9];$a[1]=&$b[1];$b=array_replace($a);$a=array_diff($b,[888]);$b[1]=111;return [$a,$b]===[[1=>8],[1=>111]];`},
		{"holes-merge-fresh", `$a=[7,8,9];unset($a[1]);$a=array_merge([],$a);$x=&$a[0];$b=array_values($a);unset($x);$b[0]=11;return $a===[11,9];`},
		{"holes-merge-packed", `$a=[7,8,9];unset($a[1]);$a=array_merge($a,[]);$x=&$a[0];$b=array_values($a);unset($x);$b[0]=11;return $a===[7,9];`},
		{"mixed-merge", `$a=array_merge([9=>7,10=>8]);$x=&$a[0];$b=array_merge([],$a);unset($x);$b[0]=11;return $a===[11,8];`},
		{"mixed-map", `$a=[7,9,"x"=>2];unset($a["x"]);$b=array_map(static fn($v)=>$v,$a);$x=&$b[0];$c=array_values($b);unset($x);$c[0]=8;return $b===[8,9];`},
		{"mixed-map-values", `$a=[7,9,"x"=>2];unset($a["x"]);$b=array_values(array_map(static fn($v)=>$v,$a));$x=&$b[0];$c=array_values($b);unset($x);$c[0]=8;return $b===[7,9];`},
		{"empty-keys-map", `$a=[90=>7];unset($a[90]);$b=array_keys($a);$c=array_keys($a,2,true);$d=array_map(static fn($v)=>$v,$a);$e=array_values($a);$b[]=2;$c[]=2;$d[]=2;$e[]=2;return [$b,$c,$d,$e]===[[91=>2],[91=>2],[91=>2],[2]];`},
		{"empty-sort-chain", `$a=array_intersect([7,8,9],[2,3,4]);sort($a);$b=[7,8,9];$a[0]=&$b[0];$b=array_merge([],$a);$a[1]=112;$a[0]=8;return [$a,$b]===[[8,112],[8]];`},
		{"index-traversal", `$a=[];for($i=1;$i<=265;$i++)$a[$i]=$i;
 $x=&$a[129];$b=array_replace($a,[1=>200]);$b[129]=889;
 $order=[];foreach($a as $k=>&$v){
   if($k===127){unset($a[1],$a[128]);$a[1023]=2;$a['tag']=3;$a[128]=4;$a[1024]=5;}
   if(is_string($k)||$k>=125)$order[]=$k;
 }unset($v);
 return [array_slice($order,0,5),array_slice($order,-5),count($order),$x,$b[128],$a[129],array_key_last($b)]
 ===[[125,126,127,129,130],[265,1023,'tag',128,1024],144,889,128,889,265];`},
		{"replace-prefix-nested", `$a=[1,2,3,4,5,6,7,8,9];$x=&$a[0];$y=&$a[8];$v=[[3],2,3,4,5,6,7,8];$b=array_replace($a,$v);$b[0][0]=99;$b[8]=55;return [$x,$y,$v[0],$b[0]]===[1,55,[3],[99]];`},
		{"replace-prefix-reference", `$a=[1,2,3,4,5,6,7,8];$x=&$a[0];$v=[9,8,7,6,5,4,3,2];$y=&$v[0];$z=&$v[7];unset($z);$b=array_replace($a,$v);$b[0]=44;$b[7]=11;return [$x,$y,$v[7],$b[7]]===[1,44,2,11];`},
		{"replace-prefix-next", `$a=[1,2,3,4,5,6,7,8,9,10];unset($a[9]);$v=[8,7,6,5,4,3,2,1];$b=array_replace($a,$v);$b[]=42;return $b===[8,7,6,5,4,3,2,1,9,10=>42];`},
		{"replace-prefix-mixed", `$a=[1,2,3,4,5,6,7,8];$v=array_reverse([8,7,6,5,4,3,2,1],true);$b=array_replace($a,$v);return $b===[8,7,6,5,4,3,2,1]&&array_key_first($v)===7;`},
		{"replace-doc", `$a=[8=>2,'cfg'=>['left'=>1]];$x=&$a[8];$y=5;
 $b=array_replace($a,[8=>&$y,'cfg'=>['right'=>3],12=>4]);$b[8]=7;
 return $x===2&&$y===7&&$b===[8=>7,'cfg'=>['right'=>3],12=>4];`},
		{"replace-empty-tail", `$a=[90=>1];unset($a[90]);$b=array_replace($a,[2]);$c=array_replace($a,[8=>2]);$b[]=7;$c[]=7;return [$b,$c]===[[2,7],[8=>2,91=>7]];`},
		{"empty-diff", `$a=[90=>1];unset($a[90]);$b=array_diff($a,[]);$b[]=7;$c=array_diff($a,[new stdClass]);$c[]=3;return [$b,$c]===[[7],[3]];`},
		{"empty-replace", `$a=[90=>1];unset($a[90]);$b=array_replace($a);unset($a);$b[0]=3;$b[]=7;return $b===[3,7];`},
		{"empty-reinit", `$a=[90=>1];unset($a[90]);$b=$a;$b[0]=2;$b[]=7;$c=$a;$c['s']=7;$c[0]=2;$c[]=8;return [$b,$c]===[[2,7],['s'=>7,0=>2,91=>8]];`},
		{"empty-wide", `$a=[];for($i=0;$i<24;$i++)$a[]=$i;for($i=0;$i<24;$i++)unset($a[$i]);$a[10]=1;$a[]=2;return $a===[10=>1,2];`},
		{"replace-keys", `return array_replace([9=>1,'x'=>2],['x'=>4,5,9=>6],['v'=>9,9=>8])===[9=>8,'x'=>4,0=>5,'v'=>9];`},
		{"replace-null", `return array_replace(['a'=>1],['a'=>null,'b'=>false])===['a'=>null,'b'=>false];`},
		{"replace-shallow", `$a=['x'=>['a'=>1]];$b=['x'=>['b'=>2]];$c=array_replace($a,$b);$c['x']['b']=8;return $c===['x'=>['b'=>8]]&&$b===['x'=>['b'=>2]]&&$a===['x'=>['a'=>1]];`},
		{"replace-object", `$x=new stdClass;$a=array_replace([],['x'=>$x]);$a['x']->n=2;return $x===$a['x']&&$x->n===2;`},
		{"replace-ref-overwritten", `$a=[2,3];$x=&$a[0];$b=array_replace($a,[4]);$b[0]++;return [$b,$x,$a]===[[5,3],2,[2,3]];`},
		{"replace-ref-both", `$a=[2,3];$b=[4];$x=&$a[0];$y=&$b[0];$q=array_replace($a,$b);$q[0]=7;return [$x,$y,$a,$b]===[2,7,[2,3],[7]];`},
		{"replace-ref-same-key", `$x=2;$a=[&$x,&$x];$b=array_replace($a,[8]);$b[1]++;return [$x,$a,$b]===[3,[3,3],[8,3]];`},
		{"replace-ref-detached", `$a=[2];$x=&$a[0];unset($x);$b=array_replace([5],$a);$b[0]++;return [$a,$b]===[[2],[3]];`},
		{"replace-cursor", `$a=[2,3];$a[9]=0;unset($a[9]);$b=array_replace($a,[]);$c=array_replace([],$a);$b[]=8;$c[]=8;return [$b,$c]===[[2,3,10=>8],[2,3,8]];`},
		{"replace-negative", `$a=array_replace([-8=>9],[-3=>2,-4=>4]);$a[]=5;return $a===[-8=>9,-3=>2,-4=>4,-2=>5];`},
		{"replace-numeric-key", `return array_replace(['2'=>2,'02'=>8,'+2'=>9],[2=>1,'-2'=>7])===[2=>1,'02'=>8,'+2'=>9,-2=>7];`},
		{"replace-callback", `return array_map('array_replace',[[2,3],['k'=>0]],[[9],['k'=>7]])===[[9,3],['k'=>7]];`},
		{"replace-named", `return array_replace(array:[3,1])===[3,1]&&array_replace(...[[1,2],[3]])===[3,2];`},
		{"multi-tagged", `$a=[1,2];$x=&$a[0];$y=&$a[0];unset($x);$b=$a;$b[0]=4;return [$a,$y]===[[4,2],4];`},
		{"multi-tagged-drop", `$a=[2];$x=&$a[0];$y=&$a[0];unset($y,$x);$b=$a;$b[0]=7;return $a===[2];`},
		{"element-local-return", `$f=static function(){$a=[3];$x=&$a[0];return $a;};$a=$f();$b=$a;$b[0]++;return $a===[3];`},
		{"element-local-throw", `$f=static function(&$a){$x=&$a[0];throw new Exception();};$a=[3];try{$f($a);}catch(Throwable $e){}$b=$a;$b[0]++;return $a===[3];`},
		{"element-in-finally", `$a=[3];try{$x=&$a[0];}finally{unset($x);}$b=$a;$b[0]++;return $a===[3];`},
		{"element-in-closure", `$a=[3];$x=&$a[0];$f=function()use(&$x){return ++$x;};unset($x);$b=$a;$b[0]++;return [$f(),$a,$b]===[5,[5],[5]];`},
		{"element-owner-dropped", `$a=[3];$x=&$a[0];$q=[&$x];unset($q,$x);$b=$a;$b[0]++;return $a===[3];`},
		{"element-generator-live", `$a=[3];$f=static function(&$a){$x=&$a[0];yield 1;yield $x;};$g=$f($a);$g->current();$b=$a;$b[0]++;$g->next();return [$g->current(),$a]===[4,[4]];`},
		{"element-generator-dropped", `$a=[3];$f=static function(&$a){$x=&$a[0];yield 1;};$g=$f($a);$g->current();unset($g);$b=$a;$b[0]++;return $a===[3];`},
		{"element-generator-finished", `$a=[3];$f=static function(&$a){$x=&$a[0];yield 1;};$g=$f($a);$g->current();$g->next();$b=$a;$b[0]++;return $a===[3];`},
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
		{"replace-one", "array_replace($a)", false}, {"replace-first", "array_replace($a,[])", false},
		{"replace-last", "array_replace([],$a)", false}, {"replace-repeat", "array_replace($a,[],$a)", false},
		{"assign", "$a", true}, {"values", "array_values($a)", true}, {"merge-left", "array_merge([],$a)", true},
		{"merge-right", "array_merge($a,[])", true}, {"map", "array_map(null,$a)", true}, {"iterator", "iterator_to_array($a)", true},
		{"iterator-list", "iterator_to_array($a,false)", false}, {"diff-match", "array_diff($a,[3])", false},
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
	// A sole table still contains writable reference cells after the
	// external name is gone. A real separation unwraps these cells.
	for _, setup := range []struct{ name, code string }{
		{"variable", "$x=&$a[0];$x=&$a[1];$x=&$a[2];unset($x);"},
		{"foreach", "foreach($a as &$x){}unset($x);"},
	} {
		for _, owner := range []struct {
			name, code string
			shared     bool
		}{
			{"alias", "$h=&$a;", false}, {"copy", "$h=$a;", true},
			{"separated", "$h=$a;$h[]=4;", false}, {"gone", "$h=$a;unset($h);", false},
		} {
			for _, op := range []struct {
				name, code string
				duplicates bool
			}{
				{"write", "$a[0]=1;", false},
				{"sort", "sort($a);", false},
				{"parallel", "array_multisort($a);", false},
				{"custom", "usort($a,static fn($l,$r)=>$l<=>$r);", true},
				{"replace", "$a=array_replace($a);", true},
			} {
				for _, call := range []struct{ name, code string }{
					{"filter", "array_filter($a,$f);"}, {"map", "array_map($f,$a);"},
				} {
					state, want := "writable", "[2,3,4]"
					if owner.shared || op.duplicates {
						state, want = "detached", "[1,2,3]"
					}
					name := strings.Join([]string{"writer", setup.name, owner.name, op.name, call.name, state}, "/")
					code := "$a=[1,2,3];" + setup.code + owner.code + op.code + "$f=static function(&$n){return ++$n;};" + call.code + "return $a===" + want + ";"
					cases = append(cases, referenceCase{name, code})
				}
			}
		}
	}

	// Empty tables can have an append cursor and initialized storage.
	// Forcing a subsequent merge makes the copying decision observable.
	for _, kind := range []struct {
		name, expression string
		packed           bool
	}{
		{"fresh", "[]", false}, {"removed", "$a", true},
		{"copied", "array_replace($a)", false}, {"intersect", "array_intersect([2,3],[])", true},
		{"keys", "array_keys($a)", true}, {"reverse", "array_reverse($a)", true},
		{"iterator", "iterator_to_array([],false)", true}, {"map", "array_map(static fn($x)=>$x,$a)", true},
		{"zip", "array_map(null,[],[])", true}, {"values", "array_values($a)", false},
	} {
		first := 8
		if kind.packed {
			first = 7
		}
		body := fmt.Sprintf(`$a=[1];unset($a[0]);$q=array_merge(%s,[1=>7]);$x=&$q[0];$v=array_values($q);unset($x);$v[0]=8;return $q===[%d];`, kind.expression, first)
		cases = append(cases, referenceCase{"storage/" + kind.name, body})
	}
	for _, op := range []struct {
		name, code   string
		values, user bool
	}{
		{"sort", "sort($a);", true, false}, {"asort", "asort($a);", true, false},
		{"ksort", "ksort($a);", false, false}, {"natural", "natsort($a);", true, false},
		{"usort", "usort($a,static fn($x,$y)=>$x<=>$y);", false, true},
		{"multi", "array_multisort($a);", false, false},
	} {
		for _, key := range []int{2, 90} {
			for _, share := range []bool{false, true} {
				setup, first := "", 7
				if share {
					setup = "$h=$a;"
				}
				if (key == 90 || op.values) && (!share || op.user) {
					first = 8
				}
				name := fmt.Sprintf("sort-empty/%s/%d/copy-%t", op.name, key, share)
				body := fmt.Sprintf(`$a=[%d=>3];unset($a[%d]);%s%s unset($h);$c=$a;$c[]=2;$cursor=array_key_last($c);unset($c);$a[0]=7;$x=&$a[0];$b=array_merge([],$a);unset($x);$b[0]=8;return $cursor===%d&&$a===[%d];`, key, key, setup, op.code, key+1, first)
				cases = append(cases, referenceCase{name, body})
			}
		}
	}
	// Sharing the same variable through a reference differs from keeping
	// the array in a second, by-value variable. On a real separation PHP
	// initializes fresh storage, even for a previously mixed empty array.
	for _, holder := range []struct {
		name, setup string
		copy        bool
	}{
		{"last", "", false},
		{"copy", "$d=$b;", true},
		{"alias", "$d=&$b;", false},
		{"aliases", "$d=&$b;$e=&$d;", false},
		{"container", "$d=[[[$b]]];", true},
		{"member", "$d=[&$b];", false},
		{"closure", "$d=function()use($b){};", true},
		{"capture", "$d=function()use(&$b){};", false},
		{"object", "$d=new stdClass;$d->v=$b;", true},
		{"property", "$d=new stdClass;$d->v=&$b;", false},
		{"discarded", "$d=[$b];unset($d);", false},
		{"indirect", "$d=[$b];$e=&$d[0];unset($d);", true},
	} {
		for _, write := range []struct {
			name, code string
			copy       bool
		}{
			{"direct", "$b[0]=3;$b[]=7;", false},
			{"refcall", "$f=static function(&$c){$c[0]=3;$c[]=7;};$f($b);", false},
			{"valuecall", "$b=(static function($c){$c[0]=3;$c[]=7;return $c;})($b);", true},
			{"replace", "$b=array_replace($b,[3]);$b[]=7;", true},
		} {
			key := 91
			if holder.copy || write.copy {
				key = 1
			}
			src := fmt.Sprintf(`$a=[90=>5];unset($a[90]);$b=$a;unset($a);%s%sreturn $b===[3,%d=>7];`, holder.setup, write.code, key)
			cases = append(cases, referenceCase{"empty/" + holder.name + "/" + write.name, src})
		}
	}
	// A named element alias can now avoid probing any scope. Array
	// literals and captures still exercise the bitmap, map and full
	// traversal as slot numbers and symbol counts cross their cutoffs.
	for _, extra := range []int{30, 31, 32, 60, 61, 62, 80, 124, 125, 126, 127, 140} {
		var pad strings.Builder
		for i := range extra {
			fmt.Fprintf(&pad, "$v%d=%d;", i, i)
		}
		for _, probe := range []struct {
			name, hold string
			want       int
		}{
			{"named", "", 9},
			{"released", "unset($x);", 2},
			{"sibling", "$h=[&$x];unset($x);", 9},
			{"capture", "$f=static function()use(&$x){};unset($x);", 9},
		} {
			body := fmt.Sprintf(`%s$x=2;$a=[&$x];%s$b=$a;$b[0]=9;return $a===[%d];`, pad.String(), probe.hold, probe.want)
			cases = append(cases, referenceCase{fmt.Sprintf("probe/%d/%s", extra, probe.name), body})
		}
	}
	cases = append(cases,
		referenceCase{"repeated-detached", `$x=2;$a=[&$x];unset($x);$b=array_merge($a,$a);$b[0]=7;return [$a,$b]===[[2],[7,2]];`},
		referenceCase{"string-reference", `$s='a';try{$x=&$s[0];}catch(Error $e){return $s==='a';}return false;`},
	)
	// Direct borrowers in a wide scope and a pending argument across a long call.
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

func TestArrayReferenceCallbackDiagnostics(t *testing.T) {
	for _, tc := range referenceCases() {
		if !strings.HasPrefix(tc.name, "writer/") {
			continue
		}
		vm := php.New(php.WithDiagnostics(php.DiagnosticConfig{}))
		v, e := vm.Eval(ctx, tc.source)
		want(t, v, e, php.Bool(true))
		d, e := vm.LastDiagnostics()
		must(t, e)
		warnings := int64(0)
		if strings.HasSuffix(tc.name, "/detached") {
			warnings = 3
		}
		if d.Warnings != warnings || d.Notices != 0 {
			t.Fatalf("%s got %+v want %d warnings", tc.name, d, warnings)
		}
	}
}

func TestArrayReferencePastSnapshot(t *testing.T) {
	for _, op := range []string{"$a[]=4;", "$a[0]=1;", "sort($a);", "array_multisort($a);"} {
		for _, fast := range []bool{true, false} {
			vm := php.New(php.WithOptimizations(fast))
			_, e := vm.Eval(ctx, `$a=[1,2,3];foreach($a as &$v){}unset($v);`)
			must(t, e)
			prior, ok := vm.Get("a")
			if !ok {
				t.Fatal("missing snapshot")
			}
			v, e := vm.Eval(ctx, op+`array_map(static function(&$x){++$x;},$a);return $a[0];`)
			want(t, v, e, php.Int(2))
			must(t, vm.ResetForReuse())
			for i := range 3 {
				if v, ok := prior.Lookup(php.Int(int64(i))); !ok || v != php.Int(int64(i+1)) {
					t.Fatalf("%s mutated past snapshot at %d", op, i)
				}
			}
		}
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

// The binding is made two files deep. In the caller it may use a
// compiled variable slot, an include-only name, or a generator frame.
func referenceModules() map[string]string {
	return map[string]string{
		"open.php": `require 'bind.php';include 'action.php';`,
		"bind.php": `$alias=&$a[0];`,
		"action.php": `
if ($mode === 1) unset($alias);
if ($mode === 2) $alias=&$a[1];
if ($mode === 3) { $other=&$alias;unset($alias); }
if ($mode === 4 || $mode === 5) {
    $keep=static function()use(&$alias){return $alias;};
    unset($alias);
    if ($mode === 5) unset($keep);
}`,
	}
}

func referenceModuleCases() []referenceCase {
	var cases []referenceCase
	const open = `require 'open.php';`
	const pause = `$g=(static function(&$a,$mode){require 'open.php';yield 1;})($a,$mode);$g->current();`
	for _, scope := range []struct {
		name, body    string
		local, exited bool
	}{
		{"main", open, false, false},
		{"main-slot", "$alias=0;" + open, false, false},
		{"extra", open, true, false},
		{"slot", "$alias=0;" + open, true, false},
		{"paused", pause, true, false},
		{"discarded", pause + "unset($g);", true, true},
		{"resumed", pause + "$g->next();", true, true},
	} {
		for mode := range 6 {
			first := 2
			if !scope.exited && (mode == 0 || mode == 3 || mode == 4) {
				first = 9
			}
			for _, op := range []struct{ name, expr string }{
				{"assign", "$a"}, {"slice", "array_slice($a,0)"},
				{"replace", "array_replace($a,[1=>4])"}, {"spread", "[...$a]"},
			} {
				code := fmt.Sprintf(`$a=[2,3];$mode=%d;%s$b=%s;$b[0]=9;return $a[0]===%d;`, mode, scope.body, op.expr, first)
				if scope.local {
					code = "return (static function(){" + code + "})();"
				}
				cases = append(cases, referenceCase{fmt.Sprintf("%s/%d/%s", scope.name, mode, op.name), code})
			}
		}
	}
	return cases
}

func TestArrayReferenceNestedModules(t *testing.T) {
	for _, tc := range referenceModuleCases() {
		t.Run(tc.name, func(t *testing.T) {
			files := referenceModules()
			files["main.php"] = tc.source
			m, err := php.CompileModules(files)
			must(t, err)
			raw, err := m.MarshalBinary()
			must(t, err)
			loaded, err := php.LoadModules(raw)
			must(t, err)
			proj, err := loaded.Prepare(ctx)
			must(t, err)
			for _, install := range []php.Option{php.WithModules(m), php.WithModules(loaded), php.WithProject(proj)} {
				for _, fast := range []bool{true, false} {
					vm := php.New(install, php.WithOptimizations(fast))
					v, e := vm.RunFile(ctx, "main.php")
					want(t, v, e, php.Bool(true))
				}
			}
		})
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
