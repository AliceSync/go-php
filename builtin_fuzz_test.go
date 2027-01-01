package php_test

import (
	"math"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Data never becomes source. No PHP executable, extension or Go binding is
// used in fuzzing. Check exact output, errors and accounting in both modes.
func FuzzBuiltinInputs(f *testing.F) {
	sources := []string{
		`return sprintf($s,$n,$other,$s,1.25);`,
		`return number_format($n,$n,$s,$other);`,
		`return [trim($s,$other),ltrim($other,$s),intval($s,$n)];`,
		`return explode($other,$s,$n);`,
		`$c=0;$v=str_replace(count:$c,search:[$other,'a'],replace:[$s,$other],subject:[$s,$other]);return [$v,$c];`,
		`return [mb_strtoupper($s),mb_strtolower($other),mb_strpos($s,$other,$n)];`,
		`return [mb_strtoupper($s,$other),mb_strtolower($s,$other),mb_strpos($s,$s,$n,$other)];`,
		`$x=[$n=>$s,$other=>$n,0=>null,'x'=>true];return [array_slice($x,$n,$n),array_reverse($x),array_chunk($x,$n)];`,
		`$x=[$s,$other,$n,true,null,1,'1'];return [array_unique($x,$n),array_search($s,$x),array_filter($x),array_sum($x)];`,
		`return array_reduce([$n,1,0,-1],static fn($x,$v)=>($x+$v)%5,$n);`,
		`return strlen(trim(string:$s));`,
		`return implode($other,explode($s,$other));`,
		`return implode($s,explode($other,$s));`,
		`return array_sum(array_filter([0,$n,null,$s,$other,2,3,4,5]));`,
		`return array_sum(array_map(fn($a)=>$a+1,[$n=>0,'x'=>1,$other=>3,4,5,6,7,8,9]));`,
		`return array_column([[$s=>1],[$s=>2],[$other=>$n],['z'=>null],[$s=>$other]],$s,$other);`,
		`return array_sum(array_reverse(array_slice([$n=>1,$other=>-2,3,$n,5,6,7,8,9,0],$n,4)));`,
		`return array_sum(array_values(array_reverse([0,$n,null,$s,$other,2,3,4,5])));`,
		`return strlen(implode($s,explode($other,trim(string:$s))));`,
		`return implode($other,explode($s,ltrim($other)));`,
		`return strlen(sprintf("%08d / %s %% %u",$n,$s,$n));`,
		`$r=[];for($i=0;$i<14;$i++)$r[]=['id'=>$i%6,'p'=>$s,''=>0];$r[9]=[$s=>$n,$other=>4];return [array_column($r,'p','id'),array_column($r,'p')];`,
		`$r=[$s,$other];$a=[];for($i=0;$i<18;$i++)$a[]=$r[$i%2];return implode($s,$a);`,
		`$r=[$n,0,2];$a=[&$r[0],&$r[1],$r[2]];$m=array_map(function(&$item){return ++$item;},$a);return [$a,$r,$m];`,
		`return sprintf("[%03d]%-4s:%s",$n,$other,implode("::",explode("-",trim($s))));`,
		`return sprintf("%04d/%08s%%",$n,implode($other,explode("a",trim($s))));`,
		`return strlen(sprintf("%100s/%d",$s,$n));`,
		`$r=[['a'=>1],['a'=>3],[$s=>$n],['a'=>$other],[],['a'=>null]];return array_values(array_filter($r,static fn($x)=>$x['a']%3===1));`,
		`$a=['k'=>$s,$other=>$n,0=>true];$b=array_values(array_map(null,$a));$b[0]=$n;return [$a,$b];`,
		`$r=[$s,$other,'A--','BB','xxx','0',$s,$other,$s];$total=$n;foreach($r as $x){$total+=strlen(implode("b",explode("-",trim($x))));}return [$total,$x];`,
		`$r=[$s,"b","c","d","e",$other,$s];$total=$n;foreach($r as $x){$total+=strlen(ltrim($x));}return [$total,$x];`,
		`return strlen(number_format($n,$n%36,$s,$other));`,
		`return sprintf("total %03d: %12s %%",$n,number_format($n/10,$n%36,$s,$other));`,
		`return strlen(sprintf("%d:%u:%s",$n,$n,number_format($n,$n%36,$s,$other)));`,
		linesBody + `return lines([$s,$other,"/a/b/","a","//","",$s,$other,"\0/", "8"]);`,
		`function readText($rows){$a=[];foreach($rows as $k=>$v)$a[]=sprintf("%04d:%08s",$k-3,ltrim($v));return implode("|",$a);}return readText([$s,"x","y","z",$n=>$other,$s]);`,
		`function show($v){$a=[];foreach($v as $item)$a[]=sprintf("%s",$item);return implode($a);}return [show(["a","b","c","d",$n,$s,$other]),show([$s,$other,"","", "tail"])];`,
		`function totals($v){$a=array_column($v,"v","i");return array_sum($a)+array_key_last($a);} $r=[];for($i=0;$i<16;$i++)$r[]=["i"=>$i%11,"v"=>$i];$r[14]=["i"=>$s,"v"=>$n];return [totals($r),totals($r)];`,
		`function labels($lo,$hi){$out="\0";for($i=$lo;$i<$hi;++$i)$out.="99:".$i."|";return $out;} $k=$n%1000000;return labels($k,$k+73);`,
		`function readInts($v){$a=array_reverse($v);return array_sum($a);}return [readInts([1,2,3,$s,5,$n,7,8,$other]),readInts([$n,$s,3,4,5,6,7,8])];`,
		`$rows=[];for($i=0;$i<66;$i++)$rows[]=$i%3-1;$rows[31]=$n;$rows[32]=2;$rows[33]=-2;$total=0;foreach($rows as $key=>$v)$total+=$v;return [$total,$key,$v,array_sum($rows),array_reduce($rows,static fn($a,$b)=>$a+$b,0)];`,
		`$v=[];for($i=0;$i<39;$i++)$v[]=$i%7;$v[strlen($s)%39]=$other;$v[8]=$n;$v[9]=1;return [array_sum($v),array_reduce($v,static fn($a,$b)=>$b+$a,$n)];`,
	}
	// Keep the earlier operation numbers stable for saved inputs.
	totals := len(sources) - 2
	sources = append(sources,
		`$a=[$s=>1,$n=>2,$other=>3];$x=&$a[$n];$v=4;$b=array_replace($a,[$s=>&$v],[$other=>5]);$b[$n]=6;return [$a,$b,$x,$v];`,
		`$a=[1,2,3,4,5,6,7,8,9];$i=strlen($s)%9;$x=&$a[$i];$b=array_replace($a,[[$s],$n,$other,4,5,6,7,8]);$b[0][0]="x";$b[$i]=44;return [$x,$b,$a];`,
		`$a=[$n,2,3,-3,0,-1,1,1024];$b=[$n%11,-3,-1,$n];return [array_unique($a),array_diff($a,$b),array_intersect($a,$b),array_diff([$s],[$other,$n])];`,
		`$a=[$n,2,-3,4,5,6,7,8,9];foreach($a as &$v){}unset($v);$i=strlen($s)%9;$x=&$a[$i];$b=array_filter($a,static fn($v)=>($v*3-1)%8);$b[$i]=7;return [$x,$a,$b,array_map(static fn($v)=>($v*7+3)%8,$a)];`,
		`$a=[$n=>$s];unset($a[$n]);$b=$a;if(strlen($other)%2)unset($b);sort($a);$a[0]=7;$x=&$a[0];$q=array_merge([],$a);unset($x);$q[0]=$other;$q[]=8;return [$a,$b??null,$q];`,
		`$a=[$s=>1,2,3,$n=>4];$x=&$a[$s];$c=iterator_to_array($a,false);$b=array_values($a);unset($x);$c[0]=6;$b[0]=$other;return [$a,$b,$c];`,
	)
	var programs []*php.Program
	for i, src := range sources {
		p, e := php.Compile(src)
		if e != nil {
			f.Fatal(e)
		}
		programs = append(programs, p)
		f.Add(byte(i), "AΣ\u0301\xf0\x90", "x", int64(-1))
		f.Add(byte(i), "\xff\x00a..z", "UTF-16LE", int64(2))
	}
	f.Add(byte(0), "%2$'.8s %1$*3$d", "%", int64(3))
	f.Add(byte(0), "%'.2147483647d", "", int64(math.MaxInt64))
	f.Add(byte(0), "%99999999999999999$f", "0", int64(7))
	f.Add(byte(0), "%*.*g", "1", int64(math.MinInt64))
	f.Add(byte(1), ".", ",", int64(math.MaxInt64))
	f.Add(byte(totals), "", "", int64(math.MaxInt64))
	f.Add(byte(totals+1), "x", "-1", int64(math.MinInt64))
	f.Fuzz(func(t *testing.T, k byte, s, other string, n int64) {
		if len(s) > 4096 || len(other) > 4096 {
			return
		}
		sameExecution(t, programs[int(k)%len(programs)], php.Limits{MaxMemory: 128 << 10, MaxArray: 256, MaxSteps: 20000, MaxDepth: 16},
			map[string]php.Value{"s": php.String(s), "other": php.String(other), "n": php.Int(n)})
	})
}
