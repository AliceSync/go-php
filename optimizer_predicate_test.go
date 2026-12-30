package php_test

import (
	php "github.com/AliceSync/go-php"
	"strings"
	"testing"
)

func TestBooleanMatchGuards(t *testing.T) {
	for _, src := range []string{
		`$a=[];foreach($items as $x)$a[]=match(true){$x>=9=>1,$x>=2=>2,default=>3};return $a;`,
		`$a=[];foreach($items as $x)$a[]=match(false){$x<5=>1,$x<2=>2,default=>3};return $a;`,
		`$a=[];foreach($items as $x)$a[]=match(true){$x===0||$x===1=>1,$x>=2&&$x<7=>2,default=>3};return $a;`,
		`$a=[];foreach($items as $x)$a[]=match(true){$x==="0"=>1,$x===false=>2,$x!==null=>3,default=>4};return $a;`,
		`$a=[];foreach($items as $x)$a[]=match(true){$x===1=>1,$x===9=>2};return $a;`,
		`function logEvent($x){echo $x;return $x;}$a=[];foreach($items as $x)$a[]=match(true){
			$x===0=>logEvent("a"),$x===1=>logEvent("b"),logEvent($x)===3=>logEvent("c"),default=>9};return $a;`,
	} {
		p := checkedPlan(t, src, "match.guards", true)
		for _, cases := range [][]php.Value{
			{php.Int(1), php.Int(9), php.Int(4), php.Int(15), php.Int(0), php.Int(7), php.Int(2)},
			{php.Int(0), php.String("0"), php.Bool(false), php.Null(), php.String("2"), php.Float(.2), php.List()},
			{php.String(strings.Repeat("0", 1025)), php.String("4"), php.String("x")},
		} {
			checkPlanBudget(t, p, map[string]php.Value{"items": php.List(cases...)}, true)
		}
	}
}

func TestGuardScope(t *testing.T) {
	for _, src := range []string{
		`class Rule{private $cut=3;public function f($r,$n){return match(true){!$r['ok']=>0,$n>$this->cut=>11,default=>2};}}
			$o=new Rule();return [$o->f(["ok"=>true],6),$o->f(["ok"=>false],5),$o->f([],1)];`,
		`class Rule{function __get($k){echo $k;return 7;}public function f($r,$n){return match(true){
			!$r['ok']=>0,$n>$this->cut=>11,default=>2};}}
			$o=new Rule();return [$o->f(["ok"=>false],9),$o->f(["ok"=>true],9)];`,
		`class Rule{public int $cut;function f($x){return match(true){$x<1=>5,$x>$this->cut=>6,default=>7};}}
			$o=new Rule();return [$o->f(0),$o->f(2)];`,
		`enum Flow:string{case Start="s";case Next="n";case End="e";
			function advance($event){return match(true){
			$this===self::Start&&$event==="go"=>self::Next,
			$this===self::Next&&$event==="ok"=>self::End,
			$this===self::End||$event==="reset"=>self::Start,
			default=>throw new Exception("invalid")};}}
			$v=Flow::Start;$a=[];foreach(["go","ok","stop","reset"]as $x){$v=$v->advance($x);$a[]=$v->value;}return $a;`,
		`class X{const A=3;const B=4;function check($v){return match(true){$v===self::A=>1,$v===self::B=>2,default=>3};}}
			$o=new X();return $o->check(4);`,
	} {
		p := checkedPlan(t, src, "match.guards", true)
		checkPlanBudget(t, p, nil, true)
	}
	for _, expr := range []string{
		`match(true){++$x>=3=>7,$x>=1=>5,default=>0}`,
		`match(true){$x>1&&++$x<3=>7,$x>=1=>5,default=>0}`,
		`match(true){$x==1=>7,$x=="4"=>5,default=>0}`,
		`match($x){$x>1=>7,$x>=1=>5,default=>0}`,
	} {
		sameExecution(t, checkedPlan(t, "$x=2;return "+expr+";", "match.guards", false), php.Limits{}, nil)
	}
}

// Warm the same access sites with two classes and two row layouts, then
// change the private field, unset it and force visibility and hook checks.
// The expected values and hook count were checked against PHP 8.5.
func TestHotGuardScopes(t *testing.T) {
	const src = `class ParentRule {
    private int $cut=4;
    protected int $base=2;
    public int $hits=0;
    function rate($row,$amount){
        return match(true){!$row["on"]=>0,$amount>$this->cut=>10,default=>1};
    }
    function direct(){return $this->cut+$this->base;}
    function change($n){$this->cut=$n;}
    function clearCut(){unset($this->cut);}
    function __get($n){++$this->hits;return 99;}
}
class ChildRule extends ParentRule {
    private int $cut=12;
    protected int $base=5;
    function own(){return $this->cut;}
}
$a=new ParentRule;
$b=new ChildRule;
$total=0;
for($i=0;$i<80;$i++){
    $row=$i%2 ? ["n"=>0,"on"=>true] : ["on"=>true,"n"=>0];
    $o=$i%2 ? $a : $b;
    $total+=$o->direct()+$o->rate($row,8);
}
$b->change(9);
$c=[$a->direct(),$b->direct(),$b->own(),$b->rate($row,8)];
$b->clearCut();
$skip=$b->rate(["on"=>false],9);
$result=[$total,$c,$skip,$b->hits,$b->rate($row,8),$b->direct(),$b->cut,$b->hits,$b->own()];
return $result===[1400,[6,14,12,1],0,0,1,104,99,3,12];`
	p := checkedPlan(t, src, "match.guards", true)
	var base php.Stats
	for _, opt := range []bool{false, true} {
		for _, adaptive := range []bool{false, true} {
			vm := php.New(php.WithOptimizations(opt), php.WithAdaptive(adaptive))
			for j := 0; j < 3; j++ {
				v, err := vm.Run(ctx, p)
				want(t, v, err, php.Bool(true))
				stats, err := vm.LastStats()
				must(t, err)
				if base.Steps == 0 {
					base = stats
				}
				if stats != base {
					t.Fatalf("budget mismatch %+v / %+v", stats, base)
				}
				h, err := vm.AdaptiveStats()
				must(t, err)
				if (h.Properties != 0) != (adaptive && opt) {
					t.Fatal(h)
				}
				must(t, vm.ResetForReuse())
			}
		}
	}
}

func TestLiteralConstantCollisions(t *testing.T) {
	const src = `
	class A {const N=1;} class B {const N=2;} class C {const N=3;}
	class D {const N=4;} class E {const N=5;} class F {const N=6;}
	function a(){return A::N;} function b(){return B::N;}
	function c(){return C::N;} function d(){return D::N;}
	function e(){return E::N;} function f(){return F::N;}
	$s=0;for($i=0;$i<23;$i++)$s+=a()+b()+c()+d()+e()+f()+b()+a();
	return $s;`
	p := checkedPlan(t, src, "class.literal", true)
	checkPlanBudget(t, p, nil, false)
	v, err := php.New().Run(ctx, p)
	want(t, v, err, php.Int(23*24))
}
