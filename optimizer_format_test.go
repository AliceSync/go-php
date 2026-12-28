package php_test

import (
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestFormatColumns(t *testing.T) {
	for i, tc := range []struct {
		before, body string
		planned      bool
	}{
		{"", `$s.=$key." ".$v["k"]."\n";`, true},
		{"", `$s.=$v["k"];`, true},
		{"", `$last=$v["ok"]?"开":"关";$s.=$key.":".$v["k"].$last."!";`, true},
		{"", `$last=$v["ok"]?7:false;$s.=$last;`, true},
		{"", `$last=$v["ok"]?null:0.125;$s.="!".$last.$key;`, true},
		{"", `$s.="!".$v[7]."/".$v["07"].";";`, true},
		{`$last=&$s;`, `$last=$v["ok"]?"A":"B"; $s.=$last;`, true},
		{`$s=&$key;`, `$s.=$key."|";`, true},
		{`$last=&$v;`, `$last=$v["ok"]?"A":"B"; $s.=$v["k"].$last;`, true},
		{"", `$s.=$key."/".$v.";";`, true},
		{"", `$s.=$key."/".$s;`, false},
		{"", `$s.=$key.$x;`, false},
		{"", `$last=$v["ok"]?$v["k"]:"oops";$s.=$last;`, false},
		{"", `$s.=$v["ok"]?"ok":"no";`, false},
		{"", `$s.=$key.($v["k"]."!");`, false},
		{"", `$s.=$v["k"].(++$last);`, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			for j, change := range []string{"", `unset($items[13]["k"]);`, `$items[19]["k"]=new Text();`, `$items[21]["ok"]=[];`, `$items[7]=null;`, `$items[19]["ok"]=&$s;`, `$items[20]["k"]=[1];`} {
				// Keep the exponential negative case deliberately small.
				n := 25
				if i == 10 {
					n = 6
				}
				p, e := php.Compile(`class Text {function __toString(){ echo "read"; return "object"; }} $items=[];
					for($i=0;$i<` + fmt.Sprint(n) + `;$i++)$items[]=($i%3===0)?
						["ok"=>false,"k"=>"a",7=>$i,"07"=>12]:["k"=>$i,"07"=>4,"ok"=>true,7=>false];
					$s="prefix";$x="end";$last=0;` + change + tc.before + `
					foreach($items as $key=>$v){` + tc.body + `}
					return [$s,$key,$v,$last];`)
				must(t, e)
				b, e := p.MarshalBinary()
				must(t, e)
				p, e = php.LoadProgram(b)
				must(t, e)
				var dis strings.Builder
				must(t, p.Disassemble(&dis))
				if strings.Contains(dis.String(), "[foreach.format]") != tc.planned {
					t.Fatal(dis.String())
				}
				obs := sameExecution(t, p, php.Limits{}, nil)
				for _, diff := range []int64{1, 8, 15, 41, 75, 110, 151, 212, 313} {
					sameExecution(t, p, php.Limits{MaxSteps: max(1, obs.stats.Steps-diff)}, nil)
					sameExecution(t, p, php.Limits{MaxMemory: max(1, obs.stats.MemoryCharged-3*diff)}, nil)
				}
				if j == 0 && i == 2 {
					for d := int64(0); d < 560; d++ {
						sameExecution(t, p, php.Limits{MaxSteps: max(1, obs.stats.Steps-d)}, nil)
					}
					for d := int64(0); d < 2050; d += 7 {
						sameExecution(t, p, php.Limits{MaxMemory: max(1, obs.stats.MemoryCharged-d)}, nil)
					}
				}
			}
		})
	}
}

func TestFormatBuffers(t *testing.T) {
	plain, e := php.FromGo([]any{"a", nil, true, 123, 9.25, -14, false, "长字符串", "b", 23, 57})
	must(t, e)
	p, e := php.Compile(`$s="hello";$n="";$i=0; while($i<4){
		foreach($items as $key=>$v){$s.="[".$key."=".$v."]";}
		$a[]=$s;
		foreach($items as $key=>$v){$n.=$v;}
		$a[]=$n;$i++;
	}return [$a,$s,$n];`)
	must(t, e)
	in := map[string]php.Value{"items": plain}
	x := sameExecution(t, p, php.Limits{}, in)
	for k := int64(1); k < x.stats.Steps; k += 17 {
		sameExecution(t, p, php.Limits{MaxSteps: k}, in)
	}
}
