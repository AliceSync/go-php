package php_test

import (
	"fmt"
	"math"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Write only bounded data and generated expressions to the in-process VM.
// Mix familiar optimizable shapes with one-token changes that must fall
// back. Arguments are never interpolated from arbitrary source text.
func FuzzRecordExpressions(f *testing.F) {
	var progs []*php.Program
	compile := func(src string) {
		p, e := php.Compile(src)
		if e != nil {
			f.Fatal(e, src)
		}
		b, e := p.MarshalBinary()
		if e != nil {
			f.Fatal(e)
		}
		p, e = php.LoadProgram(b)
		if e != nil {
			f.Fatal(e)
		}
		progs = append(progs, p)
	}
	for _, expr := range []string{`7`, `$x["p"]`, `$x[0]`, `$x["q"]*$x["p"]`, `$x["p"]+$x["q"]`,
		`$x["p"]-$x["q"]`, `$x["p"]+2*$x["q"]`, `$x["q"]??3`, `$x["p"]%$m`, `$x["p"]+($x["q"]??0)`, `++$n`, `cb($x["p"])`} {
		for _, line := range []string{`if($x["on"])$s+=%s;`, `$v=$x["g"];$a[$v]=($a[$v]??0)+(%s);`, `$s+=(%s);`} {
			compile(`function cb($v){echo "c";return $v+1;}$s=2;$n=0;$a=[];foreach($items as $key=>$x){` +
				fmt.Sprintf(line, expr) + `}return [$s,$a,$v,$key,$n];`)
		}
	}
	compile(`$s="";foreach($items as $key=>$x){$s.=$key.":".$x["g"]." ".$x["p"].";";}return $s;`)
	compile(`usort($items,fn($x,$y)=>($x["p"]*$x["q"])<=>($y["p"]*$y["q"]));return $items;`)
	compile(`function stream($items){foreach($items as $key=>$x){$v=$x["g"];yield $key=>[$v,$x];}}
    $g=stream($items);$a=[];foreach($g as $key=>[$v,$x]){if($key%3===0)$a[]=$g->current();else $a[]=$v;}return $a;`)
	compile(`$s="";foreach($items as $key=>$x){$last=$x["on"]?"visible":"";$s.=$key."=".$x["g"]." ".$last;}return [$s,$last];`)
	compile(`function selectRows($a){foreach($a as $v){if(!$v["on"])yield $v["g"]=>$v["p"]+5;}yield -3;return $v;}
    $s=0;$g=selectRows($items);foreach($g as $key=>$x){$s+=$key%2===0?$x*2:$x;}return [$s,$g->getReturn()];`)
	compile(`function projectRows($a){foreach($a as $j=>$v)yield $j=>$v["q"]*$v["p"];return $j;}
    $s=9;$g=projectRows($items);foreach($g as $key=>$x){$s+=$x*2+3;}return [$s,$g->getReturn()];`)
	compile(`function readRows($a){foreach($a as $x){if($x['q']>2)yield $x['g']=>$x['p']+1;}}
        $s=0;$n=13;$g=readRows($items);foreach($g as $key=>$v){$s+=$v*$key;if(--$n<=0)break;}
        return [$s,$key,$v,$g->current(),$g->key(),$g->send(6)];`)
	compile(`function streamRows($a){foreach($a as $key=>$x){if($x['on'])yield $key=>$x['q']*$x['p'];}}
        $s=10;$g=streamRows($items);foreach($g as $key=>$v){if($s>=100)break;$s+=$key+$v;}
        return [$s,$key,$v,$g->current(),$g->key()];`)
	compile(`enum E:int{case A=5;case B=6;case C=8;}$s=20;
        foreach($items as $x){$v=match($x['g']){0,1=>E::A,"x","00"=>E::B,default=>E::C};$s+=$v->value*($x['p']-$x['q']);}
        return [$s,$x,$v->name];`)
	compile(`$s=1;foreach($items as $key=>$x){$v=$items[9]['p']+($items[17]['q']??5);$s+=$v;}return [$s,$v];`)
	compile(`function fee(array $r):int{if($r["on"]!==true)return 1;$x=$r["p"];$y=$r["q"];if($x>4)$y-=7;return $x*$y;}
		$s=2;foreach($items as $key=>$x)$s+=fee($x);return [$s,$key,$x];`)
	compile(`class Price{function __construct(private int $x){} function f($r){if($r["q"]>$this->x)return $r["p"]+1;return $r["q"]*5;}}
		$o=new Price(20);$a=[];foreach($items as $x)$a[]=$o->f($x);return $a;`)
	compile(`$s="head";$last=1;foreach($items as $key=>$x){if($x["g"]==="x"||$x["on"]!==true)continue;
		$last=$x["p"]*$x["q"];$s.=$key.":".$last."\n";}return [$s,$last];`)
	compile(`function proj($rows){foreach($rows as $x){if($x["on"]===false&&$x["g"]!=="x")continue;yield $x[0]=>$x["q"];}}
		$g=proj($items);$n=37;$s=0;foreach($g as $key=>$v){if($v>$n)break;$s+=$key*$v;$n-=$v;}return [$s,$n,$g->current(),$g->key()];`)
	compile(`$a=[];foreach($items as $x){$n=match($x["g"]){0,"00"=>5,"x"=>-3,default=>1};
		$v=$x["g"];$a[$v]=($a[$v]??0)+$n*$x["p"];}return [$a,$n,$v];`)
	compile(`$s=0;$last=0;foreach($items as $v){$x=$v["p"];$n=$x+$v["q"];if($n<=$last)continue;
		$s+=$n-($x>$last?$x:$last);$last=$n;}return [$s,$n,$last];`)
	compile(`$s=9;foreach($items as $v){if(!$v["on"]||$v["q"]<2)continue;
		$x=$v["p"]-($v["col"]["off"]??3);$s+=$v["q"]*$x;}return [$x,$s,$v];`)
	compile(`$s=2;$last=3;foreach($items as $key=>$v){if($v["p"]!==0)$last=$v["q"]*2; $s+=$last;}return [$s,$key,$last];`)
	for i := range progs {
		f.Add(uint8(i), uint16(2000), uint16(53000), []byte("1019b05bxyz0327"))
	}
	f.Fuzz(func(t *testing.T, idx uint8, step, memory uint16, data []byte) {
		if len(data) < 1 || len(data) > 96 {
			return
		}
		rows := make([]php.Value, 24+len(data))
		for i := range rows {
			k := data[i%len(data)]
			v := php.Int(int64(int8(k)))
			label := php.Int(int64(k % 13))
			if k&1 != 0 {
				label = php.String([]string{"0", "00", "+8", "x", "", "-1", "\\0"}[int(k)%7])
			}
			q := php.Int(int64(int8(data[(i+1)%len(data)])))
			if i == 17 {
				switch k % 7 {
				case 0:
					q = php.Int(math.MaxInt64)
				case 1:
					v = php.Int(math.MinInt64)
				case 2:
					q = php.Null()
				case 3:
					v = php.Float(-.5)
				case 4:
					q = php.String("4")
				case 5:
					label = php.Bool(false)
				}
			}
			values := []php.Pair{{Key: php.Int(0), Value: php.Int(49)}, {Key: php.String("g"), Value: label}, {Key: php.String("on"), Value: php.Bool(k%5 != 1)}, {Key: php.String("p"), Value: v}, {Key: php.String("q"), Value: q}}
			if k == 253 {
				values = values[:4]
			} else if k == 250 {
				values[0], values[4] = values[4], values[0]
			}
			if int(idx)%len(progs) == len(progs)-2 {
				var fields []php.Pair
				if k%4 != 0 {
					fields = append(fields, php.Pair{Key: php.String("off"), Value: q})
				}
				child, e := php.Array(fields...)
				must(t, e)
				values = append(values, php.Pair{Key: php.String("col"), Value: child})
			}
			row, err := php.Array(values...)
			must(t, err)
			rows[i] = row
		}
		in := map[string]php.Value{"items": php.List(rows...), "m": php.Int(int64(int8(data[0]) % 5))}
		sameExecution(t, progs[int(idx)%len(progs)], php.Limits{MaxSteps: int64(step) + 1, MaxMemory: int64(memory) + 1, MaxArray: 256}, in)
	})
}
