package php_test

import (
	"errors"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestCompoundTypes(t *testing.T) {
	const model = `interface A{} interface B{} interface C{}
        class AB implements A,B{}
        class BC implements B,C{}
        class Only implements A{}
        class Child extends AB{}
    `
	for _, tc := range []struct {
		label, src string
		want       php.Value
	}{
		{"parameter", `function f(A&B $v):B&A {return $v;} $x=new Child;return f($x)===$x;`, php.Bool(true)},
		{"return", `function f():(A&B)|(C&B) {return new Only;} try{f();}catch(TypeError $e){return 1;}`, php.Int(1)},
		{"reference", `function f(A&B &$v){$v=new Child;} $x=new AB;f($x);return $x instanceof Child;`, php.Bool(true)},
		{"variadic", `function f((A&B)|(B&C)|null ...$x){return count($x);}return f(new AB,new BC,null,last:new Child);`, php.Int(4)},
		{"variadic-error", `function f(A&B ...$x){}try{f(new AB,new Only);}catch(TypeError $e){return 2;}`, php.Int(2)},
		{"implicit-null", `function f(A&B $v=null):null|(A&B){return $v;}return f()===null && f(new Child) instanceof B;`, php.Bool(true)},
		{"property", `class Bag{public (A&B)|C|null $x=null; public static A&B $y; public const int|(A&B) COUNT=4;}
            $b=new Bag;$b->x=new BC; Bag::$y=new Child;
            try{$b->x=new Only;}catch(TypeError $e){if($b->x instanceof C)return Bag::COUNT;}`, php.Int(4)},
		{"static-error", `class Bag{public static A&B $x;} Bag::$x=new AB;try{Bag::$x=new Only;}catch(TypeError $e){return Bag::$x instanceof B;}`, php.Bool(true)},
		{"promoted", `class Bag{function __construct(public readonly (A&B)|C $item){}}
            $x=new Child;return (new Bag($x))->item===$x && (new Bag(new BC))->item instanceof C;`, php.Bool(true)},
		{"scalar", `function f((A&B)|int|float|null $x){return $x;} return f("3.5")===3.5 && f("3")===3 && f(null)===null && f(new AB) instanceof B;`, php.Bool(true)},
		{"alias", `$f=static fn(A&B $x):(A&B)|C=>$x;return $f(new AB) instanceof A;`, php.Bool(true)},
		{"builtin", `function values():Generator&Iterator {yield 7;} function read(Iterator&Traversable $v){return $v->current();}return read(values());`, php.Int(7)},
		{"exception", `function f(Throwable&Exception $x){return $x->getCode();}return f(new LogicException('x',14));`, php.Int(14)},
		{"self", `class D extends AB {function f(A&self $v):self&B{return $v;}}$a=new D;return $a->f($a)===$a;`, php.Bool(true)},
		{"parent", `class D extends AB {function f(parent&A $v):B&parent{return $v;}}$a=new D;return $a->f(new AB) instanceof A;`, php.Bool(true)},
		{"property-scope", `class ParentBag extends AB { public self&A $x; public static parent&B $y; } class Other extends ParentBag {}
            class Client {function put($a,$b){$a->x=$b; Other::$y=new AB;}}
            $a=new Other; (new Client)->put($a,new ParentBag);
            try{$a->x=new AB;}catch(TypeError $e){return $a->x instanceof ParentBag && Other::$y instanceof B;}`, php.Bool(true)},
		{"trait-scope", `trait Bag { public self $x; } class X extends AB{use Bag;} class Y extends AB{use Bag;}
            $a=new X; $a->x=$a;try{$a->x=new Y;}catch(TypeError $e){return $a->x===$a;}`, php.Bool(true)},
		{"plain-self", `class Pair {public ?self $other=null;} $x=new Pair;$x->other=new Pair;return $x->other instanceof Pair;`, php.Bool(true)},
	} {
		t.Run(tc.label, func(t *testing.T) {
			checkTypePaths(t, model+tc.src, tc.want)
		})
	}
}

func checkTypePaths(t *testing.T, src string, expected php.Value) {
	t.Helper()
	p, err := php.CompileFile("types.php", src)
	must(t, err)
	raw, err := p.MarshalBinary()
	must(t, err)
	img, err := php.LoadProgram(raw)
	must(t, err)
	for _, v := range []*php.Program{p, img} {
		for _, fast := range []bool{true, false} {
			vm := php.New(php.WithOptimizations(fast))
			for i := 0; i < 2; i++ {
				got, e := vm.Run(ctx, v)
				if e != nil || got != expected {
					t.Fatalf("opcode=%v fast=%v pass=%d, %v, %v, want %v", v == img, fast, i, got, e, expected)
				}
				must(t, vm.ResetForReuse())
			}
		}
	}
}

func TestInvalidCompoundTypes(t *testing.T) {
	for _, typ := range []string{
		"A&A", "A&a", "A&int", "array&B", "A&mixed", "?A&B", "?A|B", "?void", "?null", "(A&B)", "A|B&C", "A&B|C", "(A)|C",
		"A&(B&C)", "((A&B)&C)|D", "A&static", "A&parent", "A&self", "A&object", "(A&B)|object", "(A&B)|A",
		"(A&B)|(B&A)", "(A&B)|(B&C&A)", "A&a&B", "A|a", "A|mixed", "void|B", "false|true", "bool|true", "array|iterable",
		"iterable|Traversable", "(A&B)|(A&B&C)", "(A&B)|null|null", "(A&B)|", "A|", "A&&B", "A&?B", "(A&B)|?C",
		strings.Repeat("AB", 512) + "&X",
	} {
		if _, e := php.Compile("function f(" + typ + " $x){}"); !errors.Is(e, php.ErrorKind("ParseError")) {
			t.Errorf("type %q: %v", typ, e)
		}
	}
	for _, src := range []string{
		`namespace X; use Domain\{Foo as A,Foo as B}; function f(A&B $v){}`,
		`class X { public function f(self&X $x){} }`,
		`trait Bag { public self&A $x; }`, `trait Bag { function f(parent&A $x){} }`,
		`try{}catch(A&B $e){}`,
		`function f(): (Generator&Iterator)|null {yield 3;}`,
	} {
		if _, e := php.Compile(src); !errors.Is(e, php.ErrorKind("ParseError")) {
			t.Errorf("%s: %v", src, e)
		}
	}
}

func TestLexicalMagicConstants(t *testing.T) {
	const src = `namespace Lib;
trait Tag {
    public const NAME=__TRAIT__, OWNER=__CLASS__, METHOD=__METHOD__;
    function stamp($default=__METHOD__){
        $f=static
            fn()=>__CLASS__.':'.__TRAIT__.':'.__METHOD__.':'.__FUNCTION__;
        return $default.':'.__TRAIT__.':'.__CLASS__.':'.__FUNCTION__.':'.$f();
    }
}
class Base {use Tag;}
class Next extends Base {}
class Other {use Tag;}
return (new Next)->stamp().'|'.Other::NAME.':'.Other::OWNER.':'.Other::METHOD.':'.__TRAIT__;`
	checkTypePaths(t, src, php.String(`Lib\Tag::stamp:Lib\Tag:Lib\Base:stamp:Lib\Base:Lib\Tag:{closure:Lib\Tag::stamp():6}:{closure:Lib\Tag::stamp():6}|Lib\Tag:Lib\Other::`))
	checkTypePaths(t, `namespace Lib; class X{function f(){function nested(){return __CLASS__.':'.__METHOD__.':'.__TRAIT__;}return nested().':'.__METHOD__;}} return (new X)->f();`, php.String(`:Lib\nested::Lib\X::f`))
	checkTypePaths(t, `return (fn()=>(fn()=>__METHOD__)())();`, php.String("{closure:{closure:types.php:1}:1}"))
	checkTypePaths(t, `namespace N;function f($x=__METHOD__){return __CLASS__.$x.':'.__FUNCTION__;}return f().':'.__FUNCTION__.__METHOD__;`, php.String(`N\f:N\f:`))
}
