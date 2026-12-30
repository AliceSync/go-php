package php_test

import (
	"errors"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestGeneratorUnpack(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want php.Value
	}{
		{`function rows(){yield 'a'=>1;yield -5=>2;yield 'b'=>3;yield 'a'=>4;yield '5'=>5;yield '05'=>6;}
            $a=['head',...rows(), 'end'];return $a===[0=>'head','a'=>4,1=>2,'b'=>3,2=>5,'05'=>6,3=>'end'];`, php.Bool(true)},
		{`function rows(){yield from ['x'=>1,'y'=>3];} function f($y,$x){return $x*10+$y;}return f(...rows());`, php.Int(13)},
		{`function rows(){yield 8=>'a';yield 'foo'=>'b';yield ''=>'c';}
            function f(...$args){return $args;}return f(...rows())===['a','foo'=>'b',''=>'c'];`, php.Bool(true)},
		{`function rows(){yield 'a'=>2;yield 'a'=>4;yield 'a'=>5;}
            function f(...$args){return 1;}$g=rows();try{f(...$g);}catch(Error $e){return $g->current();}`, php.Int(4)},
		{`function rows(){yield 'name'=>1;yield '2'=>3;yield 4;}
            function f(...$args){return 1;}$g=rows();try{f(...$g);}catch(Error $e){return $g->current();}`, php.Int(3)},
		{`function rows(){yield true=>9;yield 2;} $g=rows();try{$x=[...$g];}catch(Error $e){return $g->current();}`, php.Int(9)},
		{`function rows(){yield 3;throw new LogicException('no',12);} $x=[1];try{$x=[...rows()];}catch(LogicException $e){return $x[0]+$e->getCode();}`, php.Int(13)},
		{`function rows(){yield 4;yield 8;return 3;} $g=rows();$g->current();$a=[...$g];return $a[0]+$a[1]+$g->getReturn();`, php.Int(15)},
		{`function rows(){yield 4;yield 8;} $g=rows();$g->next();try{$a=[...$g];}catch(Exception $e){return $g->current();}`, php.Int(8)},
		{`function rows(){yield 1;} $g=rows();$a=[...$g];try{$b=[...$g];}catch(Exception $e){return $a[0];}`, php.Int(1)},
		{`function rows(){yield [1];} $a=[...rows()];$b=$a;$a[0][0]=5;return $b[0][0];`, php.Int(1)},
		{`function f(...$x){return $x;}return f(...[''=>3])===[''=>3];`, php.Bool(true)},
		{`function f($x){return $x;}try{f(...[''=>4]);}catch(Error $e){return true;}`, php.Bool(true)},
		{`function rows(){yield 10;yield -20;}function f($a,$b,$c){return $a+$b+$c;}return f(...rows(),... [7]);`, php.Int(-3)},
	} {
		p, e := php.Compile(tc.src)
		if e != nil {
			t.Fatal(tc.src, e)
		}
		image, e := p.MarshalBinary()
		must(t, e)
		loaded, e := php.LoadProgram(image)
		must(t, e)
		for _, prog := range []*php.Program{p, loaded} {
			for _, fast := range []bool{true, false} {
				v, err := php.New(php.WithOptimizations(fast)).Run(ctx, prog)
				if err != nil || v != tc.want {
					t.Fatalf("%s fast=%t got %v %v want %v", tc.src, fast, v, err, tc.want)
				}
			}
		}
	}
}

func TestUnpackEvaluationOrder(t *testing.T) {
	p, e := php.Compile(`
        function values(&$log){$log.='a';yield 1;$log.='b';}
        function after(&$log){$log.='c';return 2;}
        function total($a,$b){return $a+$b;}
        $log='';
        $n=total(...values($log), b:after($log));
        return $log.$n;`)
	must(t, e)
	var listing strings.Builder
	must(t, p.Disassemble(&listing))
	if !strings.Contains(listing.String(), "PREPARE_UNPACK") {
		t.Fatal(listing.String())
	}
	raw, e := p.MarshalBinary()
	must(t, e)
	p, e = php.LoadProgram(raw)
	must(t, e)
	v, e := php.New().Run(ctx, p)
	want(t, v, e, php.String("abc3"))
	if _, e = php.Compile(`f(...[1],2);`); !errors.Is(e, php.ErrorKind("ParseError")) {
		t.Fatal(e)
	}
}

func TestUnpackLimits(t *testing.T) {
	for _, action := range []string{`$a=[...stream()];`, `collect(...stream());`, `collect(...stream(), tail:1);`} {
		for _, l := range []php.Limits{{MaxSteps: 150}, {MaxMemory: 4096}, {MaxArray: 8}, {MaxDepth: 1}} {
			p, e := php.Compile(`function stream(){for($i=0;$i<512;$i++)yield $i;} function collect(...$args){} try{` + action + `}catch(Throwable $e){return 'caught';}`)
			must(t, e)
			for _, fast := range []bool{true, false} {
				v, e := php.New(php.WithLimits(l), php.WithOptimizations(fast)).Run(ctx, p)
				if !errors.Is(e, php.ErrLimit) || !v.IsNull() {
					t.Fatal(action, l, v, e)
				}
			}
		}
	}
}
