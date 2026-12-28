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
