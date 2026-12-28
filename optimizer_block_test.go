package php_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

const intBlockPre = `$s=0;$n=0;$offset=4;$last=1;`
const intBlockEnd = `}return [$s,$key,$v,$last,$n,$i,$offset];`

func TestIntegerBlocks(t *testing.T) {
	for i, tc := range []struct {
		pre, src string
		selected bool
	}{
		{"", `$s+=$v; if($key>=4)$s-=$items[$key-4]; if($s>$n)$n=$s;`, true},
		{"", `$s+=$v;if($key>=$offset)$s-=$items[$key-$offset]; if($s<$n)$n=$s;`, true},
		{"", `if(2<$v)$s+=$v;if(3!=$key)$last++;if($n<$s)$n=$s;`, true},
		{"", `if($key<$offset)$s+=$v; if($s<=50)$last--; $n+=$last;`, true},
		{"", `if($key===17)$last=$s;if($v!==9)$n++; $s-=$key;`, true},
		{"", `if($key==5)$s+=20;$n=$key; $last=$v;`, true},
		{"", `if($key>=2)$s+=$items[$key-2];$n-=15;`, true},
		{"", `if($key>=0)$last=$items[$key-1];$n-=$v;`, true},
		{`$offset=3;$s=9223372036854775806;`, `$s+=$v;$n-=$s;`, true},
		{`$key=&$v;`, `$s+=$v;$n-=$key;`, true},
		{`$v=&$s;`, `$s+=$v;$n-=$s;`, true},
		{`$s=&$n;`, `$s+=$v;if($s>$n)$n=$s;`, true},
		{`$items[25]=&$s;`, `$s+=$v;$n-=$s;`, true},
		{`$n=1.5;`, `if($key<10)$n--; $s+=$v;`, true},
		{`$i=[4,5,6];`, `$s+=$v;if($key>=2)$s-=$i[$key-2];`, true},
		{"", `if($key===1){$s++;$n++;}$s+=$v;`, false},
		{"", `$s+=($n=$v); $last=$key;`, false},
		{"", `if($v===7)break; $s+=$v;`, false},
		{"", `$key=$key+1;$s+=$key;`, false},
		{"", `$s+=$v;$n=$v;$v=1;`, false},
		{"", `$s+=$v; if ($v>10) echo $key;`, false},
		{"", `$s+=$v; $n=($s===9)?3:4;`, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(intBlockPre + tc.pre + `foreach($items as $key=>$v){` + tc.src + intBlockEnd)
			must(t, e)
			raw, e := p.MarshalBinary()
			must(t, e)
			p, e = php.LoadProgram(raw)
			must(t, e)
			var text strings.Builder
			must(t, p.Disassemble(&text))
			if strings.Contains(text.String(), "[foreach.integers]") != tc.selected {
				t.Fatal(text.String())
			}
			for _, val := range []php.Value{php.Int(7), php.Int(math.MinInt64), php.Null(), php.Float(.75), php.String("3"), php.List()} {
				rows := make([]php.Value, 55)
				for i := range rows {
					rows[i] = php.Int(int64(i%11 - 3))
				}
				rows[27] = val
				data := map[string]php.Value{"items": php.List(rows...)}
				out := sameExecution(t, p, php.Limits{}, data)
				for _, n := range []int64{131, 247, 385, 462, 511, out.stats.Steps - 51, out.stats.Steps - 1} {
					if n > 0 {
						sameExecution(t, p, php.Limits{MaxSteps: n}, data)
					}
				}
				if val == php.Int(7) && i < 4 {
					for n := int64(1); n <= out.stats.Steps; n++ {
						sameExecution(t, p, php.Limits{MaxSteps: n}, data)
					}
				}
			}
			pairs := make([]php.Pair, 55)
			for j := range pairs {
				pairs[j] = php.Pair{Key: php.Int(int64(j)), Value: php.Int(int64(j - 9))}
			}
			pairs[39].Key = php.String("x")
			a, e := php.Array(pairs...)
			must(t, e)
			sameExecution(t, p, php.Limits{}, map[string]php.Value{"items": a})
		})
	}
}

func FuzzIntegerBlocks(f *testing.F) {
	for _, seed := range []string{"\x80\x81\x82\x83\x84", "\xff\x00\xfe", "a", "abcdefgj012345678", "abcdefghijklmnopqrst", "123xyz", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		f.Add(seed, int64(5), uint16(1311))
	}
	f.Fuzz(func(t *testing.T, data string, offset int64, steps uint16) {
		if len(data) == 0 || len(data) > 256 {
			return
		}
		test := intBlockPre + `$offset=$distance; foreach($items as $key=>$v){`
		actions := []string{
			`$s+=$v;`, `$s-=$v;`, `$s+=$key;`, `$s-=1;`, `$n++;`, `$n--;`, `$last=$s;`,
			`if($s>=$n)$n=$s;`, `if($key>=$offset)$s-=$items[$key-$offset];`,
			`if($s<3)$n+=$v;`, `if(0!==$key)$n-=2;`, `if($n<=$s)$s=$last;`, `if($key===9)$last=$n;`,
			`if($v< -2 || $v>4)$s++;`, `if($key>12 && $v===3)$n+=$key;`,
			`if($s<$last)$s++;`, `if($n>$key)$s=$key;`, `if($s!=3)$s-=$offset;`,
		}
		for i := 0; i < min(len(data), 6); i++ {
			test += actions[int(data[i])%len(actions)]
		}
		if data[0]&0x80 != 0 {
			// No iteration key or dependent updates: exercise the
			// independent accumulator fast path with varying bounds.
			test = intBlockPre + `$offset=$distance;foreach($items as $v){`
			if data[0]&1 == 0 {
				test += `if($v<$offset)$s-=$v;if($v>$offset)$n+=$v;`
			} else {
				test += `if($offset<$v)$s+=$v;if($offset>$v)$n-=$v;`
			}
			test += `if($v<$last)$last=$v;`
		}
		p, e := php.Compile(test + intBlockEnd)
		must(t, e)
		v := make([]php.Value, max(len(data), 32))
		for i := range v {
			n := data[i%len(data)]
			v[i] = php.Int(int64(int8(n)))
			if n == 253 {
				v[i] = php.Int(math.MinInt64)
			} else if n == 254 {
				v[i] = php.String("3")
			} else if n == 255 {
				v[i] = php.Int(math.MaxInt64)
			}
		}
		in := map[string]php.Value{"items": php.List(v...), "distance": php.Int(offset)}
		sameExecution(t, p, php.Limits{MaxSteps: int64(steps % 4096)}, in)
	})
}
