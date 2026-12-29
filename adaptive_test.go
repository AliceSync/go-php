package php_test

import (
	php "github.com/AliceSync/go-php"
	"testing"
)

const adaptiveSource = `
 interface Cost {public function cost(int $n): int;}
 class Model implements Cost {
  public int $fee=2;
  public function cost(int $n): int {return $n+1;}
 }
 class L1 extends Model {}
 class L2 extends L1 {}
 class L3 extends L2 {}
 class L4 extends L3 {}
 class L5 extends L4 {}
 class Other extends Model {
  public int $fee=11;
  public function cost(int $n): int {return $n-1;}
 }
 function quote($o,$n){
  $s=0;
  for($i=0;$i<$n;$i++){
   if ($o instanceof Cost) $s+=$o->cost($i)+$o->fee;
  }
  return $s;
 }
 return new L5;
`

func TestAdaptiveSites(t *testing.T) {
	p, err := php.Compile(adaptiveSource)
	must(t, err)
	image, err := p.MarshalBinary()
	must(t, err)
	loaded, err := php.LoadProgram(image)
	must(t, err)
	for _, code := range []*php.Program{p, loaded} {
		var baseline php.Stats
		for _, mode := range []string{"off", "on", "baseline"} {
			vm := php.New(php.WithOptimizations(mode != "baseline"), php.WithAdaptive(mode != "off"))
			a, err := vm.Run(ctx, code)
			must(t, err)
			b, err := vm.NewObject(ctx, "Other")
			must(t, err)
			for _, tc := range []struct {
				obj php.Value
				add int64
			}{{a, 3}, {b, 10}, {a, 3}, {b, 10}} {
				v, e := vm.Call(ctx, "quote", tc.obj, php.Int(80))
				want(t, v, e, php.Int(3160+80*tc.add))
			}
			s, err := vm.LastStats()
			must(t, err)
			if mode == "off" {
				baseline = s
			} else if s != baseline {
				t.Fatalf("stats %s: %v vs %v", mode, s, baseline)
			}
			h, e := vm.AdaptiveStats()
			must(t, e)
			if mode == "on" {
				if h.Methods == 0 || h.Properties == 0 || h.TypeChecks == 0 {
					t.Fatalf("missing specialization %+v", h)
				}
			} else if h != (php.AdaptiveStats{}) {
				t.Fatal(h)
			}
			must(t, vm.ResetForReuse())
			if h, e := vm.AdaptiveStats(); e != nil || h != (php.AdaptiveStats{}) {
				t.Fatal(h, e)
			}
		}
	}
}

func TestAdaptiveGuards(t *testing.T) {
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithAdaptive(fast))
		v, e := vm.Eval(ctx, `
 class A {
   public $x=3;
   public $y=8;
   public function price(){return 1;}
   public function __get($name){return 11;}
 }
 class B {
   private $y=9;
   private function price(){return 50;}
   public function __get($name){return 15;}
   public function __call($name,$args){return 6;}
 }
 class C { public int $y=5; public function price(){return 2;} }
 function readFee($obj){return $obj->price()+$obj->y;}
 $a=new A;
 $b=new B;
 $c=new C;
 $n=0;
 for($i=0;$i<30;$i++) $n+=readFee($a);
 unset($a->x);
 $n+=readFee($a);
 unset($a->y);
 $n+=readFee($a);
 $n+=readFee($b);
 for($i=0;$i<30;$i++) $n+=readFee($c);
 unset($c->y);
 try{readFee($c);}catch(Error $e){$n+=10;}
 return $n;`)
		want(t, v, e, php.Int(270+9+12+21+210+10))
	}
}

func BenchmarkAdaptiveSites(b *testing.B) {
	p, err := php.Compile(adaptiveSource)
	if err != nil {
		b.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		tag := "off"
		if enabled {
			tag = "on"
		}
		b.Run(tag, func(b *testing.B) {
			vm := php.New(php.WithAdaptive(enabled))
			o, e := vm.Run(ctx, p)
			if e != nil {
				b.Fatal(e)
			}
			for _, n := range []int64{1, 1000} {
				name := "single"
				if n > 1 {
					name = "loop"
				}
				b.Run(name, func(b *testing.B) {
					for i := 0; i < 10; i++ {
						if _, e := vm.Call(ctx, "quote", o, php.Int(n)); e != nil {
							b.Fatal(e)
						}
					}
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						v, e := vm.Call(ctx, "quote", o, php.Int(n))
						if e != nil || v.Int() != n*(n-1)/2+3*n {
							b.Fatal(v, e)
						}
					}
				})
			}
		})
	}
}
