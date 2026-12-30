package php_test

import (
	"bytes"
	php "github.com/AliceSync/go-php"
	"math"
	"testing"
)

// Arbitrary PHP is only compiled and round-tripped. Fuzzing never launches
// a PHP executable or passes random source to a host function.
func FuzzCompileImage(f *testing.F) {
	for _, s := range []string{
		workloads, extended, general, linesBody, `$x=1;$y=&$x;$a=[&$y];return $a;`,
		`spl_autoload_register(function($c){include_once "$c.php";});class T extends Base{}return new T;`,
		`$s="a\0\xff"; $f=fn($a)=>$a.$s; return $f("\x80");`,
		`class T {static $x=6; function f(){return self::$x++;}}`,
		`$a->b[$k]=$x; $b=($o?->key()??0);`,
		`function g($x=2){try {yield from [1,2];}finally{echo $x;}}`,
		`foreach ($a as &$v){if($v) break;}$x=match($v){5=>9,default=>1};`,
		`echo $x?->name; $f=foo(...);[$a,$b]=[1,2];`,
		`namespace App; use Lib\{Base, Mix as X, function load}; function f((Base&X)|null $x):Base&X{return $x;}`,
		`function rows(){yield 2;yield 3;}function sum(...$xs){return $xs;}return sum(...rows(), ...[4]);`,
		`trait Info {function what(){return fn()=>[__METHOD__,__CLASS__,__TRAIT__];}}class X {use Info;}`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 8192 {
			return
		}
		p, e := php.Compile(src)
		if e != nil {
			return
		}
		b, e := p.MarshalBinary()
		if e != nil {
			t.Fatal(e)
		}
		q, e := php.LoadProgram(b)
		if e != nil {
			t.Fatal(e)
		}
		again, e := q.MarshalBinary()
		if e != nil || !bytes.Equal(b, again) {
			t.Fatal("encoding was not canonical", e)
		}
	})
}

func FuzzSpecializations(f *testing.F) {
	var progs []*php.Program
	for _, src := range []string{
		`$s=$initial;for($i=$lo;$i<=$hi;++$i)$s+=$i*$m+$offset;return $s;`,
		`$s=$initial;for($i=$lo;$i<=$hi;++$i)$s+=($i*$m+$offset)%$mod;return $s;`,
		`$s=$initial;foreach($items as $key=>$v){if($v%4==0)$s+=$v;elseif($v>=0)$s-=3;else ++$s;}return $s;`,
		`$a=[];foreach($items as $v)$a[]=($v*$m+$offset)%$mod;sort($a);return $a;`,
		`$s=$initial;foreach($items as $v)$s+=(($v^17)&101)*$m;return $s;`,
		`$s=0.0;foreach($items as $v)$s=$s*0.83+$v*0.87;return $s;`,
		`$s=0;$rates=[0=>2,3=>17,9=>5];foreach($items as $v)$s+=$rates[$v%$mod]??7;return $s;`,
		`$s='';for($i=$lo;$i<$hi;++$i)$s.="x\0".$i."";return $s;`,
		`function make($lo,$hi,$m){for($i=$lo;$i<=$hi;++$i)yield $i*$m;return $i;}$s=$initial;$g=make($lo,$hi,$m);foreach($g as $key=>$v)$s+=$v;return [$s,$g->getReturn()];`,
		`usort($items,fn($x,$y)=>($x%13)<=>($y%13));return $items;`,
		`$a=[];foreach($items as $key=>$v){$a[$v]=($a[$v]??0)+1;}return $a;`,
		`$s=5;foreach($items as $key=>$v){$s+=$key%4==3?$v*2+1:$v-3;}return $s;`,
		`function score($x){if($x<25)return 4+2*($x+1);if($x%3===0)return 30;return 29-$x*9;}$s=0;foreach($items as $v)$s+=score($v);return $s;`,
		`$a=$items;for($i=0;$i<61;++$i)$a[$i]=($a[$i]*13+$initial)%$m;return [$a,$items,$i];`,
		`$s=$initial;foreach($items as $key=>$v){$s+=$v;}return [$s,$key,$v];`,
		`function evalCost($x,$y,$z){return ($x-$y)*$z;}return [evalCost(3,4,5),evalCost(z:$m,x:$initial,y:$lo)];`,
		`$a=$items;usort($a,fn($x,$y)=>$x<=>$y);$a=$items;usort($a,fn($x,$y)=>($x%7)<=>($y%7));return $a;`,
		`function adjust($items){for($i=0;$i<55;$i++)$items[$i]=($items[$i]*5+3)%37;return $items[34];}return [adjust($items),adjust($items),$items];`,
	} {
		p, e := php.Compile(src)
		if e != nil {
			f.Fatal(e)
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
	for i := range progs {
		f.Add(byte(i), int64(47), int64(8), uint16(4500), []byte("1B90X59ra1b23k"))
	}
	f.Fuzz(func(t *testing.T, idx byte, m, start int64, steps uint16, src []byte) {
		if len(src) == 0 || len(src) > 192 {
			return
		}
		vals := make([]php.Value, 64+len(src))
		for i := range vals {
			vals[i] = php.Int(int64(int8(src[i%len(src)])))
		}
		switch src[0] % 8 {
		case 0:
			vals[37] = php.Float(3.14)
		case 1:
			vals[42] = php.Int(math.MaxInt64)
		case 2:
			vals[54] = php.Int(math.MinInt64)
		case 3:
			vals[51] = php.String("17")
		}
		offset := int64(int8(src[0]))
		lo := int64(int8(src[len(src)-1]))
		in := map[string]php.Value{"items": php.List(vals...), "lo": php.Int(lo), "hi": php.Int(lo + int64(len(vals))), "initial": php.Int(start), "m": php.Int(m), "mod": php.Int(offset % 21), "offset": php.Int(offset)}
		sameExecution(t, progs[int(idx)%len(progs)], php.Limits{MaxSteps: int64(steps) + 1, MaxMemory: 1 << 18, MaxArray: 300}, in)
	})
}

func TestInterpolatedIndexNames(t *testing.T) {
	for _, src := range []string{`"$a[$]"`, `"$a[$1]"`, `"$a[$abc-2]"`, "\"$a[$x\x00y]\""} {
		if _, err := php.Compile(src); err == nil {
			t.Fatalf("invalid index %q", src)
		}
	}
	p, e := php.Compile(`$a=["key"=>9];$index="key";$索引=$index;return "$a[$index].$a[$索引]";`)
	must(t, e)
	data, e := p.MarshalBinary()
	must(t, e)
	p, e = php.LoadProgram(data)
	must(t, e)
	v, e := php.New().Run(ctx, p)
	want(t, v, e, php.String("9.9"))
}
