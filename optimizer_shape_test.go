package php_test

import (
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Keep a numeric key zero on every row. Accidentally treating a mismatched
// expression as a column read must not silently pass because of a missing key.
func TestRowReductionShapes(t *testing.T) {
	const prelude = `function sideEffect($x) { echo "!"; return $x["price"] + 1; }
    $rows=[]; for($i=0;$i<41;++$i)$rows[]=[91,"on"=>($i%5!=0),"price"=>$i+1,"qty"=>3];
    $s=1; $n=4; foreach($rows as $key=>$x){if($x["on"])$s+=`
	for i, expr := range []string{
		`7`, `sideEffect($x)`, `$x[0]`, `$x["qty"]`, `$x["price"]*$x["qty"]`,
		`$x["price"]+$n`, `$x["price"]*2+1`, `$x["price"]*($n+3)`,
		`$x["qty"]?$n:1`, `++$n`, `$x["qty"]+$x["price"]+$n`, `($x["absent"]??8)`,
		`($n=$x["price"])`, `$x["price"]%7`, `1/($x["price"]-9)`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(prelude + expr + `;} return [$s,$key,$x,$n];`)
			must(t, e)
			for rev := 0; rev < 2; rev++ {
				if rev != 0 {
					b, e := p.MarshalBinary()
					must(t, e)
					p, e = php.LoadProgram(b)
					must(t, e)
				}
				ref := sameExecution(t, p, php.Limits{}, nil)
				for _, k := range []int64{ref.stats.Steps - 1, ref.stats.Steps - 20, ref.stats.Steps - 80} {
					sameExecution(t, p, php.Limits{MaxSteps: k}, nil)
				}
			}
		})
	}
}

func TestRowComparators(t *testing.T) {
	const pre = `$a=[];for($i=0;$i<35;++$i){$a["n".$i]=($i%2)?["q"=>($i%4),"p"=>($i%5),0=>$i]:["p"=>($i%5),"q"=>($i%4),0=>$i];}`
	for i, tc := range []struct {
		expr     string
		eligible bool
	}{
		{`fn($x,$y)=>$x["q"]<=>$y["q"]`, true},
		{`fn(array $x,array $y):int=>($y["q"]*$y["p"])<=>($x["q"]*$x["p"])`, true},
		{`fn($x,$y)=>(2*$x["p"]-($x["q"]+$x[0]))<=>(2*$y["p"]-($y["q"]+$y[0]))`, true},
		{`fn($x,$y)=>$x["p"]<=>$y["q"]`, false},
		{`fn($x,$y)=>($x["p"]+$y["q"])<=>($y["p"]+$x["q"])`, false},
		{`fn($x,$y)=>($x[0]+1)<=>($y[0]+2)`, false},
		{`function($x,$y){echo "!";return $x["p"]<=>$y["p"];}`, false},
		{`fn(int $x,int $y)=>$x["p"]<=>$y["p"]`, false},
	} {
		for j, change := range []string{"", `$a["n31"]["q"]="3";`, `unset($a["n12"]["p"]);`, `$a["n7"]["p"]=9223372036854775807;`, `$a["n6"]["q"]=&$s;$s=32;`, `$a["n16"]=null;`} {
			t.Run(fmt.Sprintf("%d/%d", i, j), func(t *testing.T) {
				method := []string{"usort", "uasort"}[j%2]
				p, err := php.Compile(pre + change + method + "($a," + tc.expr + ");return $a;")
				must(t, err)
				b, err := p.MarshalBinary()
				must(t, err)
				p, err = php.LoadProgram(b)
				must(t, err)
				var dis strings.Builder
				must(t, p.Disassemble(&dis))
				if strings.Contains(dis.String(), "[row.comparator]") != tc.eligible {
					t.Fatalf("unexpected plan for %s", tc.expr)
				}
				ref := sameExecution(t, p, php.Limits{}, nil)
				for _, k := range []int64{ref.stats.Steps / 2, ref.stats.Steps - 1, ref.stats.Steps} {
					sameExecution(t, p, php.Limits{MaxSteps: k}, nil)
				}
				sameExecution(t, p, php.Limits{MaxDepth: 1}, nil)
				sameExecution(t, p, php.Limits{MaxMemory: ref.stats.MemoryCharged - 1}, nil)
			})
		}
	}
}

func TestConcatSnapshotsAndLimits(t *testing.T) {
	for i, src := range []string{
		`$a=[];$s="start";for($i=0;$i<28;++$i){$s.=$i."!"."*";$a[]=$s;}return [$s,$a];`,
		`$s="p";$v=&$s;$a=[];foreach([1,2,3,4,5,6,7] as $x){$a[]=$s;$v.=$x.":".$s."|";}return $a;`,
		`$s="a";$v="b";for($i=0;$i<12;$i++){$s.="X".$v."_";$v.=$i;}return [$v,$s];`,
		`$s="\0";$a=["p"=>"β",0=>4];$s.="a".false.$a["p"].$a[0].null . 1.5;return $s;`,
		`$s="";$v="";foreach([1,2,3] as $i){$s.="i".$i;$v.="i".$i;}return [$s,$v];`,
		`class D{function __toString(){echo "!";return "hello";}}$s="";$x=new D;$s.="a"."|".$x."!";return $s;`,
		`$s="";$a=["v"=>[1]];$s.="A"." ".$a["v"];return $s;`,
		`$s="";$x=1;$s.="A"." ".(++$x)."x";$v=($s.="a"."b"."c");return [$v,$s,$x];`,
		`$s="";$x="1";$s.="a"."b".($x?$x:"x");$s.="a"."b".$x[0];return $s;`,
		`$s="";$s.="a"."b"."c"."d"."e"."f"."g"."h"."i"."j"."k"."l"."m"."n";return $s;`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, err := php.Compile(src)
			must(t, err)
			data, err := p.MarshalBinary()
			must(t, err)
			p, err = php.LoadProgram(data)
			must(t, err)
			ref := sameExecution(t, p, php.Limits{}, nil)
			if ref.diagnostic != "" {
				t.Fatal(ref.diagnostic)
			}
			for k := int64(1); k <= ref.stats.Steps; k += 3 {
				sameExecution(t, p, php.Limits{MaxSteps: k}, nil)
			}
			for k := int64(1); k < ref.stats.MemoryCharged; k += 29 {
				sameExecution(t, p, php.Limits{MaxMemory: k}, nil)
			}
		})
	}
}

func TestIndexRemainderWidth(t *testing.T) {
	p := checkedPlan(t, `$a=$items;for($i=0;$i<64;++$i)$a[$i]%=$m;return [$a,$items,$i];`, "range.update", true)
	bounds := []int64{0, 1, -1, -7, 1<<31 - 1, 1 << 31, 1<<32 - 1, 1 << 32, 1<<32 + 1, 1<<63 - 1, -1 << 63}
	items := make([]php.Value, 64)
	for i := range items {
		items[i] = php.Int(bounds[i%len(bounds)])
	}
	for _, divisor := range append(bounds, 7, 257, -1<<32) {
		in := map[string]php.Value{"items": php.List(items...), "m": php.Int(divisor)}
		checkPlanBudget(t, p, in, false)
	}
}

func TestIndexMap(t *testing.T) {
	xs := make([]php.Value, 80)
	for i := range xs {
		xs[i] = php.Int(int64(i*5 - 140))
	}
	for i, body := range []string{
		`$a[$i]=$a[$i]+1;`, `$a[$i]=($a[$i]*$m+4)%11;`, `++$a[$i];`, `$a[$i]--;`,
		`$a[$i]*=$m;`, `$a[$i]-=$m;`, `$a[$i]+=$i;`, `$a[$i]%=$m;`, `$a[$i]=$a[$i+1]+3;`,
		`$a[$i]=$items[$i]+1;`, `$a[$i]=5*$a[$i];`, `$a[$i]=$a[$i];`, `$a[$i]%=$i;`,
	} {
		for j, prep := range []string{"", `$a[42]=2.5;`, `$a[42]=9223372036854775807;`, `$m=&$a[39];`,
			`$a[57]="2";`, `$n=97;`, `$m=0;`, `unset($a[7]);`, `$m=-9223372036854775807-1;`, `$s=&$a;`} {
			t.Run(fmt.Sprintf("%d/%d", i, j), func(t *testing.T) {
				src := `$a=$items;$n=77;$m=5;` + prep + `for($i=2;$i<=$n;++$i){` + body + `}return [$a,$items,$m,$i];`
				p, err := php.Compile(src)
				must(t, err)
				data, err := p.MarshalBinary()
				must(t, err)
				p, err = php.LoadProgram(data)
				must(t, err)
				if j == 0 && i < 5 {
					var dis strings.Builder
					must(t, p.Disassemble(&dis))
					if !strings.Contains(dis.String(), "[range.update]") {
						t.Fatal(dis.String())
					}
				}
				input := map[string]php.Value{"items": php.List(xs...)}
				ref := sameExecution(t, p, php.Limits{}, input)
				for _, k := range []int64{44, 378, ref.stats.Steps - 1, ref.stats.Steps} {
					sameExecution(t, p, php.Limits{MaxSteps: k}, input)
				}
				for _, k := range []int64{10300, 11200, ref.stats.MemoryCharged - 1, ref.stats.MemoryCharged} {
					sameExecution(t, p, php.Limits{MaxMemory: k}, input)
				}
				sameExecution(t, p, php.Limits{MaxArray: 80}, input)
			})
		}
	}
}
