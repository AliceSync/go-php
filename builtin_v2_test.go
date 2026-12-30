package php

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
)

const iteratorFixture = `class V2It implements Iterator {
 public $log=''; public $i=0;
 function rewind():void{$this->log.='r';$this->i=0;}
 function valid():bool{$this->log.='v';return $this->i<3;}
 function current():mixed{$this->log.='c';return $this->i+1;}
 function key():mixed{$this->log.='k';return $this->i%2;}
 function next():void{$this->log.='n';$this->i++;}
}
class V2All implements IteratorAggregate {
 function __construct(public V2It $it){}
 function getIterator():Traversable{return $this->it;}
}
$it=new V2It;$all=new V2All($it);`

const accessFixture = `class V2Bag implements ArrayAccess {
 public array $a=['x'=>null, 'y'=>2]; public string $log='';
 function offsetExists(mixed $i):bool{$this->log.='E';return array_key_exists($i,$this->a);}
 function offsetGet(mixed $i):mixed{$this->log.='G';return $this->a[$i];}
 function offsetSet(mixed $i,mixed $v):void{$this->log.='S';if($i===null){$this->a[]=$v;}else{$this->a[$i]=$v;}}
 function offsetUnset(mixed $i):void{$this->log.='U';unset($this->a[$i]);}
}
$b=new V2Bag;`

// Only reviewed, local snippets belong here. The phpref build runs the
// identical snippets through a local 64-bit PHP 8.5 CLI, with no eval().
type builtinCase struct{ name, source, throws string }

var builtinCases = []builtinCase{
	{"firstLast", `$a=[9=>1,'a'=>2,3=>4];unset($a[9]);$a[9]=5;return [array_key_first($a),array_key_last(array:$a),array_key_first([]),array_key_last([])]===['a',9,null,null];`, ""},
	{"search", `$a=['1','sku'=>1,null]; return [array_search(1,$a),array_search(1,$a,true),array_search(3,$a),array_search(haystack:$a,needle:null,strict:true)]===[0,'sku',false,1];`, ""},
	{"named", `return count(value:[1,[2,3]],mode:COUNT_RECURSIVE)===4 && array_keys(strict:true,filter_value:null,array:['a'=>null,0,false])===['a'] && array_keys(['2',2],2)===[0,1] && in_array(strict:true,needle:2,haystack:[2]);`, ""},
	{"countCycle", `$a=[1];$a[]=&$a;return count($a,1)===2;`, ""},
	{"nestedCount", `$x=[1,2];$a=[$x,$x];return count($a,1)===6 && count($a,COUNT_NORMAL)===2;`, ""},
	{"base", `return [intval(base:16,value:' -0xFF'),intval('0b11',0),intval('010',0),intval('10.5e2'),intval('1Z',36),intval('10',37),intval('ffffffffffffffff',16)]===[-255,3,8,1050,71,0,PHP_INT_MAX];`, ""},
	{"order", `$a=[5=>'A','b'=>'B',7=>'C','d'=>'D']; return [array_slice($a,-3,-1),array_slice($a,offset:1,preserve_keys:true),array_reverse($a),array_reverse($a,true)]===[['b'=>'B',0=>'C'],['b'=>'B',7=>'C','d'=>'D'],['d'=>'D',0=>'C','b'=>'B',1=>'A'],['d'=>'D',7=>'C','b'=>'B',5=>'A']];`, ""},
	{"merge", `return array_merge([7=>1,'id'=>2],['id'=>3,-9=>4],['a'=>5])===[1,'id'=>3,4,'a'=>5] && array_merge()===[];`, ""},
	{"column", `$a=[['id'=>2,'v'=>null],['id'=>'2','v'=>3],['v'=>8],['id'=>4],false];return [array_column($a,'v','id'),array_column($a,'v')]===[[2=>3,3=>8],[null,3,8]];`, ""},
	{"columnObject", `class V2Row {public $n=null; function __isset($name){return $name==='k';}function __get($name){return 'a';}}$x=new V2Row; return array_column([$x],'n','k')===['a'=>null];`, ""},
	{"refCopy", `$x=1;$a=[&$x];$b=array_slice($a,0);$c=array_column([['a'=>&$x]],'a');$d=array_merge($a,$a);$x=2;return [$b,$c,$d] === [[2],[1],[2,2]];`, ""},
	{"map", `return array_map(fn($x)=>$x+1,['b'=>2,7=>1])===['b'=>3,7=>2] && array_map(null,['a'=>1,'b'=>3],[4])===[[1,4],[3,null]];`, ""},
	{"mapStrict", `declare(strict_types=1);return array_map(fn(int $v)=>$v+1,['2'])===[3];`, ""},
	{"mapRef", `$a=[1,2];$b=array_map(function(&$v){return ++$v;},$a);return $a===[1,2] && $b===[2,3];`, ""},
	{"nestedCallback", `$a=[1,2];$v=array_map(function($n) use (&$a) { $a[]=$n;return array_reduce([$n,$n],fn($p,$x)=>$p+$x,0);},$a);return [$a,$v]===[[1,2,1,2],[2,4]];`, ""},
	{"filter", `$a=['x'=>'0',0=>4,3=>6];return array_filter($a)===[0=>4,3=>6] && array_filter($a,fn($v,$k)=>$k===3&&$v===6,ARRAY_FILTER_USE_BOTH)===[3=>6] && array_filter($a,fn($k)=>is_string($k),ARRAY_FILTER_USE_KEY)===['x'=>'0'];`, ""},
	{"reduce", `return array_reduce([1,2,3],fn($c,$v)=>$c+$v,0)===6 && array_reduce([],fn($c,$v)=>12)===null;`, ""},
	{"sum", `return [array_sum([]),array_sum(['1',true,3,2.5]),array_sum(['2xx','z',null,1])]===[0,7.5,3];`, ""},
	{"flip", `return array_flip(['x'=>2,7=>'s',9=>'2',false])===[2=>9,'s'=>7];`, ""},
	{"chunk", `return array_chunk([9=>1,'id'=>2,8=>3],2)===[[1,2],[3]] && array_chunk([7=>3,4],1,true)===[[7=>3],[8=>4]];`, ""},
	{"combine", `return array_combine([1,'1',2],['x','y','z'])===[1=>'y',2=>'z'] && array_combine([],[])===[];`, ""},
	{"set", `$a=['x'=>1,'y'=>'1',2,3];return array_intersect($a,[1,1,2],[1,3])===['x'=>1,'y'=>'1'] && array_diff($a,['1'],['2'])===[1=>3];`, ""},
	{"unique", `return array_unique([1,'1',2,2])===[1,2=>2] && array_unique(['A','a','b'],SORT_STRING|SORT_FLAG_CASE)===['A',2=>'b'] && array_unique(['2',2,'02'],SORT_NUMERIC)===['2'];`, ""},
	{"trim", `return [trim(" \x00a\t\v"),ltrim("abcX",'a..z'),rtrim('ab123','0..9'),trim("..abc..",'.') ]===['a','X','ab','abc'];`, ""},
	{"explode", `$s=',a,,b,'; return [explode(',',$s),explode(',',$s,-2),explode(',',$s,0),explode(',',$s,2),explode(',','',-1)]===[['','a','','b',''],['','a',''],[$s],['','a,,b,'],[]];`, ""},
	{"implode", `return implode([1,null,'a'])==='1a' && implode(separator:':',array:[1,2,3])==='1:2:3';`, ""},
	{"replace", `$n=0;$v=str_replace(count:$n, subject:['k'=>'aabb','b'], replace:['b','c'],search:['a','b']);return [$v,$n]===[['k'=>'cccc','c'],7];`, ""},
	{"replaceEmpty", `$c=6;return str_replace('', 'x','a',$c)==='a' && $c===0;`, ""},
	{"sortNamed", `$a=[3,1,2];$b=[2,1];sort(flags:SORT_NUMERIC,array:$a);uasort(callback:fn($x,$y)=>$x<=>$y,array:$b);return [$a,$b]===[[1,2,3],[1=>1,0=>2]];`, ""},
	{"namedCallable", `$s='';return is_callable(callable_name:$s,value:'strlen')&&$s==='strlen'&&is_callable('missing',true)&&!is_callable('missing');`, ""},
	{"is", `class V2Counter implements Countable {public $v;function count():int{return 7;}function __toString():string{return 'x';}}$c=new V2Counter;return count($c)===7 && count(value:$c)===7 && is_countable($c) && $c instanceof Stringable && property_exists($c,'v') && method_exists('V2Counter','COUNT') && is_a('V2Counter','Countable',true) && !is_a('V2Counter','Countable') && is_scalar(false);`, ""},
	{"invalidMode", `return count([1],4);`, "ValueError"},
	{"invalidSplit", `return explode('','');`, "ValueError"},
	{"invalidCallback", `return array_map(33,[]);`, "TypeError"},
	{"callbackThrow", `return array_map(fn($x)=>throw new RuntimeException(),[1]);`, "RuntimeException"},
	{"invalidCount", `return array_combine([1],[]);`, "ValueError"},
	{"invalidChunk", `return array_chunk([1],0);`, "ValueError"},
	{"invalidRef", `return str_replace('a','b','a',4);`, "Error"},
	{"missingFilter", `return array_keys([1],strict:true);`, "ArgumentCountError"},
	{"unknownName", `return trim(other:'abc');`, "Error"},
	{"strict", `declare(strict_types=1);return array_search(1,[1],1);`, "TypeError"},
	{"math", `return [abs(-17),abs('1.25'),ceil(-1.2),floor(-1.2),intdiv(-7,3),min([9,0,3]),max('2',2),max(3,7,2)]===[17,1.25,-1.0,-2.0,-2,0,'2',7];`, ""},
	{"decimal", `return [round(1.005,2),round(2.675,2),round(-2.5,mode:PHP_ROUND_HALF_DOWN),round(125,-1,PHP_ROUND_HALF_EVEN),round(2.5,0,PHP_ROUND_HALF_ODD)]===[1.01,2.68,-2.0,120.0,3.0];`, ""},
	{"modes", `return count(RoundingMode::cases())===8 && round(123.4,-1,RoundingMode::PositiveInfinity)===130.0 && round(-123.4,-1,RoundingMode::TowardsZero)===-120.0 && round(1.25,1,RoundingMode::HalfEven)===1.2;`, ""},
	{"format", `return [number_format(200.125,2),number_format(9007199254740993,2),number_format(1234.56,2,',',' '),number_format(-1001,-2),number_format(PHP_INT_MIN,-2)]===['200.13','9,007,199,254,740,993.00','1 234,56','-1,000','-9,223,372,036,854,775,800'];`, ""},
	{"sprintf", `return [sprintf('%+05d %s %%',-7,'AB'),sprintf('%2$s-%1$04X',42,'ID'),sprintf('%*.*f',8,2,1.225),sprintf('%u',-1),sprintf('%e %g',12.5,1e6)]===['-0007 AB %','ID-002A','    1.23','18446744073709551615','1.250000e+1 1.0e+6'];`, ""},
	{"divisionOverflow", `return intdiv(PHP_INT_MIN,-1);`, "ArithmeticError"},
	{"divisionZero", `return intdiv(1,0);`, "DivisionByZeroError"},
	{"modeInvalid", `return round(1,0,9);`, "ValueError"},
	{"emptyMax", `return max([]);`, "ValueError"},
	{"formatMissing", `return sprintf('%s');`, "ArgumentCountError"},
	{"formatInvalid", `return sprintf('%q',1);`, "ValueError"},
	{"iterator", iteratorFixture + `
 $out=[];foreach($all as $k=>$v){$out[]=[$k,$v];}
 $log=$it->log; $it->log='';
 $count=iterator_count($all);
 return is_iterable($all) && $out===[[0,1],[1,2],[0,3]] && $log==='rvcknvcknvcknv' && $count===3 && $it->log==='rvnvnvnv';`, ""},
	{"iteratorCollect", strings.ReplaceAll(iteratorFixture, "V2", "V2B") + `
 function v2sum(iterable $x){$n=0;foreach($x as $v){$n+=$v;}return $n;}
 function v2yield($x){yield from $x;}
 return iterator_to_array($all)===[0=>3,1=>2] && iterator_to_array($all,false)===[1,2,3]
 && [0,...$all] === [0,1,2,3] && v2sum($it)===6 && max(...$all)===3 && iterator_to_array(v2yield($it),false)===[1,2,3];`, ""},
	{"iteratorArray", `return iterator_count([7,8])===2 && iterator_to_array(['k'=>1,5=>2],false)===[1,2] && iterator_to_array(['k'=>1,5=>2],true)===['k'=>1,5=>2];`, ""},
	{"iteratorGen", `class V2List implements IteratorAggregate {function getIterator():Traversable{yield 'a'=>4;yield 'b'=>5;}} $x=new V2List; return iterator_to_array($x)===['a'=>4,'b'=>5] && iterator_count($x)===2 && [...$x]===['a'=>4,'b'=>5];`, ""},
	{"aggregateSend", `class V2Wrapped implements IteratorAggregate {
	function getIterator():Traversable { $sent=yield "x"=>1; yield "y"=>$sent; return 53; }
}
function v2forward($items){return yield from $items;}
$seq=new V2Wrapped;
$direct=v2forward($seq->getIterator());
$wrapped=v2forward($seq);
if($wrapped->key()!=="x" || $direct->current()!==1 || $wrapped->current()!==1) return false;
if($direct->send(7)!==7 || $wrapped->send(7)!==null || $wrapped->key()!=="y") return false;
$direct->next();$wrapped->next();
return $direct->getReturn()===53 && $wrapped->getReturn()===null;`, ""},
	{"aggregateThrow", `class V2Wrapper implements IteratorAggregate {
	function __construct(public Traversable $it){}
	function getIterator():Traversable {return $this->it;}
}
function v2inner(){try {yield 1; yield 2;} catch (RuntimeException $e){yield "inner";}}
function v2outer($it){try {yield from $it;} catch(RuntimeException $e){yield "outer";}}
$child=v2inner(); $outer=v2outer(new V2Wrapper(new V2Wrapper($child)));
if ($outer->current()!==1 || $outer->throw(new RuntimeException())!=="outer" || $child->current()!==1) return false;
$direct=v2outer(v2inner());
return $direct->current()===1 && $direct->throw(new RuntimeException())==="inner";`, ""},
	{"aggregateRewind", `class V2Source implements IteratorAggregate {
	function __construct(public Generator $gen){}
	function getIterator():Traversable{return $this->gen;}
}
function v2read($it){yield from $it;}
$g=(function(){yield 1;yield 2;})(); $src=new V2Source($g); $g->next();
try { v2read($src)->current();return false;} catch (Exception $e) {}
if ($g->current()!==2) return false;
$g->next();
try { v2read($src)->current();return false;} catch (Exception $e) {}
$empty=(function(){if(false)yield 3;})();$empty->valid();
try { v2read(new V2Source($empty))->current();return false;} catch(Exception $e) {}
return true;`, ""},
	{"iteratorNone", `return iterator_count(new stdClass);`, "TypeError"},
	{"badIter", `class V2Bad implements IteratorAggregate {function getIterator(){return 1;}}return iterator_count(new V2Bad);`, "Exception"},
	{"arrayAccess", accessFixture + `
 $reads=[isset($b['x']),empty($b['x']),$b['x']??3,$b['missing']??4];
 $b['y']+=4; $b[]='a'; unset($b['x']); $b['y']++;
 return $reads===[true,true,3,4] && $b->a===['y'=>6,0=>'a'] && $b->log==='EEGEGEGSSUG';`, ""},
	{"arrayAccessCall", strings.ReplaceAll(accessFixture, "V2", "V2B") + `
 function identityV2($x){return $x;}
 $a=isset(identityV2($b)['x']); $b['z']??=123;$b['y']??=55;
 return $a && $b->a===['x'=>null,'y'=>2,'z'=>123] && $b->log==='EESEG';`, ""},
	{"arrayAccessNested", strings.ReplaceAll(accessFixture, "V2", "V2C") + `
 $b['a']=['x'=>2]; $b['a']['x']=55; $b['o']=new stdClass; $b['o']->x=3;
 return $b['a']['x']===2 && $b['o']->x===3;`, ""},
	{"countable", `class V2Count implements Countable {function count():int {throw new LogicException('count failed');}} $x=new V2Count;try{count($x);}catch(LogicException $e){return $e->getMessage()==='count failed';}return false;`, ""},
	{"autoloadQuery", `spl_autoload_register(function($name){if($name==='V2Lazy'){class V2Lazy{public int $x;private function run(){}}}});return method_exists('V2Lazy','run')&&property_exists('V2Lazy','x')&&!property_exists('V2Lazy','run');`, ""},
	{"namespaceLocal", `namespace V2Local;function trim($str,$tail){return $str.$tail;}return trim(tail:'!',str:'?')==='?!' && \trim(string:' ok ')==='ok';`, ""},
	{"namespaceDefault", `namespace V2Fall;return trim(string:' ok ')==='ok' && array_column(column_key:'x',array:[['x'=>3]])===[3];`, ""},
	{"namedSpread", `$fn='array_slice'; return $fn(...['array'=>[5=>'a',6=>'b'],'preserve_keys'=>true,'offset'=>1])===[6=>'b'];`, ""},
	{"namedLazy", `if(false){array_slice(unused:2);} try {return array_slice(offset:1);} catch(ArgumentCountError $e) {return true;}`, ""},
	{"namedSuspended", `function v2paused($a){ yield trim(string:$a); yield array_slice(array:[7=>$a],preserve_keys:true,offset:0); } return iterator_to_array(v2paused(" 1 "))===["1",[7=>" 1 "]];`, ""},
	{"namedWriteback", `$n=0;$r=str_replace(subject:'aba',search:'a',count:$n,replace:'q'); $fn='str_replace';$u=$fn(search:'q',count:$n,replace:'!',subject:$r);return [$u,$n]===['!b!',2];`, ""},
	{"callbackScope", `declare(strict_types=1);class V2Scope {private function plus(int $x):int{return $x+1;}function run(){return is_callable([$this,'plus'])&&array_map([$this,'plus'],['2'])===[3];}}$x=new V2Scope;return $x->run()&&!is_callable([$x,'plus']);`, ""},
	{"callbackPrivate", `class V2Hide {private function x(){return 3;}} return array_map([new V2Hide,'x'],[]);`, "TypeError"},
	{"callbackMagic", `class V2Magic {function __call($name,$args){return $name.$args[0];}static function __callStatic($name,$args){return $name.$args[0];}}$v=new V2Magic;return array_map([$v,'Read'],[2,3])===['Read2','Read3']&&array_map('V2Magic::Write',[7])===['Write7']&&!method_exists($v,'Read');`, ""},
	{"throwableCallback", `$v=new LogicException('yes');return is_callable([$v,'getMessage'])&&method_exists('Throwable','getTrace')&&method_exists($v,'getMessage');`, ""},
	{"callbackNestedBuiltin", `return array_map('TRIM',[' x ','y '])===['x','y'] && array_map('strlen',['a','ab'])===[1,2];`, ""},
	{"sortLocale", `$a=["b\0z","b\0a",'1','01'];sort($a,SORT_LOCALE_STRING);return $a===['01','1',"b\0z","b\0a"]&&array_values(array_unique($a,SORT_LOCALE_STRING))===['01','1',"b\0z"];`, ""},
	{"sortFallback", `$a=['7','11','2'];sort($a,99);return $a===['2','7','11']&&array_unique(['1','01','1.0'],99)===['1'];`, ""},
	{"sortType", `declare(strict_types=1);$a=[2,1];return sort($a,'1');`, "TypeError"},
	{"sortTypeWeak", `$a=[2,1];return sort($a,[]);`, "TypeError"},
	{"isAThrowable", `return is_a(new TypeError(),'Throwable') && is_a('Error','Throwable',true) && is_a('Closure','Closure',true) && !is_a(new stdClass,'self');`, ""},
	{"referencedMap", `$x=1;$a=[&$x,7];$b=array_map(function(&$v){return ++$v;},$a);return [$a,$b,$x]===[[2,7],[2,8],2];`, ""},
	{"referencedFilter", `$x=1;$a=[&$x];$b=array_filter($a,function(&$v){return ++$v;});$c=array_reduce($a,function($p,&$v){return ++$v;},0);return [$a,$b,$c,$x]===[[3],[3],3,3];`, ""},
	{"referencedZip", `$x=1;$a=[&$x];$b=array_map(null,$a,[7]);$c=array_chunk($a,1);$d=array_combine(['a'],$a);$e=array_filter($a);$f=array_reverse($a);$x=9;return [$b,$c,$d,$e,$f]===[[[9,7]],[[9]],['a'=>9],[9],[9]];`, ""},
	{"builtinByRef", `$a=[3,1];$b=[2,1];$c=array_map('sort',[&$a,$b]);return [$a,$b,$c]===[[1,3],[2,1],[true,true]]&&array_map('str_replace',['a'],['b'],['aba'],[3])===['bbb'];`, ""},
	{"callableDisplay", `function V2MyFi(){}class V2Parent{function apply(){}static function anyName(){}function __invoke(){}}class V2Child extends V2Parent{}$o=new V2Child;$names=[];foreach([STRLEN(...),v2MYFI(...),$o->APPLY(...),V2Child::anyname(...),$o(...),$o,[$o,'ApPly']] as $c){if(!is_callable($c,false,$n))return false;$names[]=$n;}return $names===['strlen','V2MyFi','V2Parent::apply','V2Parent::anyName','V2Parent::__invoke','V2Child::__invoke','V2Child::ApPly'];`, ""},
	{"lexicalDisplay", `function V2Label(){return fn()=>fn()=>__FUNCTION__;}$f=V2Label()();return is_callable($f,false,$n)&&$n===$f()&&str_contains($n,'V2Label()');`, ""},
	{"lexicalClass", `trait V2NameTrait{public function name(){return static fn()=>__METHOD__;}}class V2ScopeName{use V2NameTrait;}$f=(new V2ScopeName)->name();return is_callable($f,false,$n)&&$n===$f()&&str_contains($n,'V2NameTrait::name()');`, ""},
	{"magicFirst", `class V2MagicName {function __call($n,$args){return $n;}static function __callStatic($n,$args){return $n;}}$obj=new V2MagicName;$f=$obj->ReadSomething(...);$g=V2MagicName::WriteSomething(...);return is_callable($f,false,$n)&&is_callable($g,false,$m)&&[$f(),$g(),$n,$m]===['ReadSomething','WriteSomething','V2MagicName::ReadSomething','V2MagicName::WriteSomething'];`, ""},
	{"closureInvoke", `$f=fn($n)=>$n+1;$a=[$f,'__invoke'];$g=$a(...);return is_callable($a,false,$n)&&$n==='Closure::__invoke'&&$f->__invoke(2)===3&&array_map($a,[1,2])===[2,3]&&$g(9)===10;`, ""},
	{"firstCaptured", `class V2ObjectCallable{function foo(){return 3;}function bar(){return 4;}} $o=new V2ObjectCallable;$m='foo';$a=[$o,&$m];$f=$a(...);$m='bar';return $f()===3&&$a()===4;`, ""},
	{"throwableDisplay", `$p=new InvalidArgumentException('inner');$e=new LogicException('outer',0,$p);$f=$e->getMessage(...);$s=(string)$e;return $e instanceof Stringable && is_a('Error','Stringable',true)&&is_a('Throwable','Stringable',true)&&is_callable([$e,'__toString'])&&is_callable($f,false,$n)&&$n==='Exception::getMessage'&&$f()==='outer'&&method_exists('Throwable','__toString')&&str_starts_with($s,'InvalidArgumentException: inner in ')&&str_contains($s,"\n\nNext LogicException: outer in ")&&$s===$e->__toString();`, ""},
	{"throwableOverride", `class V2Message extends Exception implements Stringable {public function __toString():string {return 'redacted';}}$x=new V2Message('reason');return (string)$x==='redacted'&&strlen($x)===8&&$x->getMessage()==='reason';`, ""},
	{"columnHints", `$rows=[['a'=>1,'k'=>7],['k'=>3,'a'=>2],['a'=>3,'k'=>'7'],['a'=>4],['q'=>2],['a'=>8,'k'=>'x'],['k'=>0,'a'=>null]];return array_column($rows,'a','k')===[7=>3,3=>2,8=>4,'x'=>8,0=>null];`, ""},
	{"throwableParent", `class V2ParentError extends RuntimeException {function __construct($msg){parent::__construct($msg,20);}function __toString():string{return parent::getCode().'|'.parent::__toString();}}$e=new V2ParentError('reason');return str_starts_with((string)$e,'20|V2ParentError: reason in ') && $e->getCode()===20;`, ""},
	{"throwableParentArgs", `class V2ParentArgs extends Exception {function __toString():string{return parent::__toString(1);}}return (string)new V2ParentArgs();`, "ArgumentCountError"},
	{"formatUnsigned", `return sprintf('%-05u', 7)==='7    ' && sprintf('%.*g',-1,1e16)==='10000000000000000' && sprintf('%.*G',-1,1e17)==='1.0E+17';`, ""},
	{"precisionFloat", `return number_format(71102940294168856.0,-2)==='71,102,940,294,168,900' && strlen(number_format(1.25,325,'.',''))===327;`, ""},
	{"callbackEnumStrict", `declare(strict_types=1);enum V2Flag:int {case Yes=1;}return array_map([V2Flag::class,'from'],['1']) === [V2Flag::Yes] && array_map(V2Flag::tryFrom(...),['1','2']) === [V2Flag::Yes,null];`, ""},
	{"callbackExceptionStrict", `declare(strict_types=1);$e=new Exception('x');array_map([$e,'__construct'],[42]);return $e->getMessage()==='42';`, ""},
	{"introspectEnums", `return method_exists('UnitEnum','cases') && !method_exists('UnitEnum','from') && method_exists('BackedEnum','tryFrom') && !is_callable(['BackedEnum','tryFrom']) && !method_exists('RoundingMode','from') && method_exists('RoundingMode','cases') && method_exists('Stringable','__toString');`, ""},
	{"exceptionProperties", `class V2Trace extends RuntimeException {} $e=new V2Trace('a'); return property_exists($e,'message') && property_exists('TypeError','code') && property_exists($e,'file') && property_exists($e,'line') && !property_exists($e,'trace') && property_exists('Exception','previous') && property_exists('Error','trace') && !property_exists('Throwable','code');`, ""},
	{"internalCallNames", `enum V2Num:int {case One=1;}$gen=(function(){yield 3;})();$e=new InvalidArgumentException();$bad=new TypeError();foreach([[$e->__toString(...),'Exception::__toString'],[$bad->getCode(...),'Error::getCode'],[$e->getFile(...),'Exception::getFile'],[$e->getLine(...),'Exception::getLine'],[$e->getPrevious(...),'Exception::getPrevious'],[$e->getTrace(...),'Exception::getTrace'],[$e->getTraceAsString(...),'Exception::getTraceAsString'],[$e->__construct(...),'Exception::__construct'],[V2Num::tryFrom(...),'V2Num::tryFrom'],[$gen->getReturn(...),'Generator::getReturn'],[$gen->valid(...),'Generator::valid']] as $x){if(!is_callable($x[0],false,$name)||$x[1]!==$name)return false;}return true;`, ""},
	{"columnDense", `$r=[];for($i=0;$i<50;$i++)$r[]=['id'=>$i%10,'v'=>$i,''=>0];$r[48]=['v'=>48,'id'=>7];return array_column($r,'v','id')===[40,41,42,43,44,45,46,48,38,49]&&count(array_column($r,'v'))===50&&array_column($r,'v',null)[42]===42;`, ""},
}

func TestBuiltinParity(t *testing.T) {
	for _, tc := range builtinCases {
		t.Run(tc.name, func(t *testing.T) {
			p, e := CompileFile("case.php", "<?php "+tc.source)
			if e != nil {
				t.Fatal(e)
			}
			b, e := p.MarshalBinary()
			if e != nil {
				t.Fatal(e)
			}
			restored, e := LoadProgram(b)
			if e != nil {
				t.Fatal(e)
			}
			for _, prog := range []*Program{p, restored} {
				for _, fast := range []bool{true, false} {
					v, err := New(WithOptimizations(fast)).Run(context.Background(), prog)
					if tc.throws != "" {
						if !errors.Is(err, ErrorKind(tc.throws)) {
							t.Fatalf("expected %s, got %v (%v)", tc.throws, v, err)
						}
					} else if err != nil || v != Bool(true) {
						t.Fatalf("fast=%t restored=%t: %v %v", fast, prog == restored, v, err)
					}
				}
			}
		})
	}
}

func TestBuiltinNames(t *testing.T) {
	names := BuiltinNames()
	if len(names) == 0 || len(names) != len(builtins) || !slices.IsSorted(names) {
		t.Fatal(names)
	}
	vm := New()
	for i, name := range names {
		if i != 0 && names[i-1] == name || builtins[name] == nil {
			t.Fatal(name)
		}
		if _, ok := builtinSignatures[name]; !ok {
			t.Errorf("missing signature for %s", name)
		}
		if err := vm.Bind(strings.ToUpper(name), func() int64 { return 1 }); !errors.Is(err, ErrBuiltinConflict) {
			t.Errorf("binding %s: %v", name, err)
		}
	}
	names[0] = "modified"
	if BuiltinNames()[0] == "modified" {
		t.Fatal("mutable registry")
	}
}

// Generated once by v0.1.0 (96bd628), from the source below. The
// serialized bytes must neither depend on nor include a dispatch plan.
func TestBuiltinV1Program(t *testing.T) {
	const src = `<?php function total(array $a): int {return count($a)+strlen($a[0]);} return total(["php", "go"]);`
	const image = "R1BITwABAQAAAADKDHYxLnBocAx7bWFpbn0AAgAIAAAAAA4bAgIEAAACBAAABAZwaHAfAgIEAAACBgAABARnbx8CAgYALQIAAAAIY2FsbAp0b3RhbAAAAQECAgAAMQIAAAACCnRvdGFsBmludAIADAICAmEAAgJhCmFycmF5AAAADjgCAAAACmFycmF5EAICAAAAAggAAAIAAQIKAAAAAgppbmRleAAILQIGAAAIY2FsbAxzdHJsZW4AAAEBAgoAAgACCmluZGV4AAgLAgQCBjECBAAAAC0mR1DPWS6akN0SnHfeZtDcsKU3iaNE/dxjxYcGdfQf"
	b, err := base64.StdEncoding.DecodeString(image)
	if err != nil {
		t.Fatal(err)
	}
	p, err := LoadProgram(b)
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := CompileFile("v1.php", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*Program{p, compiled} {
		got, e := program.MarshalBinary()
		if e != nil || !bytes.Equal(got, b) {
			t.Fatalf("v1 image changed: %v", e)
		}
		v, e := New().Run(context.Background(), program)
		if e != nil || v != Int(5) {
			t.Fatalf("v1 execution: %v, %v", v, e)
		}
	}
}

func TestBuiltinShadowedAfterCompilation(t *testing.T) {
	p, e := Compile(`namespace Test;return [trim(string:" A " ),\trim(string:" B ")];`)
	if e != nil {
		t.Fatal(e)
	}
	// Named parameters on Go bindings remain unsupported. Select the host
	// function first and report the unsupported argument, even on a hot site.
	vm := New()
	ctx := context.Background()
	if _, e = vm.Run(ctx, p); e != nil {
		t.Fatal(e)
	}
	if e = vm.Bind("Test\\trim", func(s string) string { return "host" }); e != nil {
		t.Fatal(e)
	}
	if _, e = vm.Run(ctx, p); !errors.Is(e, ErrorKind("Error")) {
		t.Fatalf("overrode host: %v", e)
	}
	if v, e := vm.Eval(ctx, `namespace Test;return [trim("A"),\trim(" B ")]===["host","B"];`); e != nil || v != Bool(true) {
		t.Fatal(v, e)
	}
}

func TestBuiltinBudgets(t *testing.T) {
	for _, tc := range []struct {
		src string
		l   Limits
	}{
		{`return explode(',', 'a,b,c,d');`, Limits{MaxArray: 3}},
		{`return array_merge([1,2],[3,4]);`, Limits{MaxArray: 3}},
		{`return str_replace("a","01234567890123456789","aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa");`, Limits{MaxMemory: 1024}},
		{`return array_map(fn($x)=>$x*2,[1,2,3,4,5,6,7,8,9]);`, Limits{MaxSteps: 12}},
		{`return count([[[[1]]]], COUNT_RECURSIVE);`, Limits{MaxDepth: 3}},
	} {
		_, e := New(WithLimits(tc.l)).Eval(context.Background(), tc.src)
		if !errors.Is(e, ErrLimit) {
			t.Errorf("%s: %v", tc.src, e)
		}
	}
}
