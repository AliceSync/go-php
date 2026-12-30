//go:build phpref

package scripts_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/internal/phpref"
)

// PHP receives only hex-encoded data on stdin. No test text is evaluated.
func TestNativeJSON(t *testing.T) {
	input := []string{"", "null", "[", "{]", "[}", "[1}", "[1,]", "true", "  false\n", "\"x", "\"\\", "\"\x00\"", "  ", "1\xff",
		`{"0":"a","1":"b"}`, `{"2":5,"1":3,"-0":4,"x":1,"x":7,"01":true}`, `{"\u0000x":1}`, `{"a\u0000x":2}`,
		`["中文","😀","/\n","\\","\"","\t","\u2028","\u2029","<a href='/'>&", null, true, 3, 1.2]`,
		`"\udcff"`, `"\ud800"`, `"\ud83d\ude00"`, `"\uD800\u0000"`, `"\uD800\uZZZZ"`,
		`{"foo":[{},{"x":[[],[1,2,3]]}]}`, `{"8":0, "3":"<>&","000":null,"":0}`,
		`"\ud800\ud801"`, `[1,0,-0,-0.0,1.0,1e17,1e-5,1.2e-5,5e-324]`,
		`["12","12e3","+1","1.2.3","1e999","-0.0","-00","-0.5","-.5"," 1.8 ","0003","1.","08"]`,
		`[9223372036854775807,-9223372036854775808,9223372036854775808,-9223372036854775809,1e400,-1e900]`,
		`{"0":true,"1":false,"2":null,"3":-5}`, "\"\\u0000\\t\\/\\\\\"",
	}
	for _, size := range []int{29, 31, 32, 33, 64, 127, 128, 255, 511, 4095, 4096, 32767, 32768} {
		input = append(input, `"`+strings.Repeat("x", size)+`\/中😀\u4e2d"`)
	}
	for _, n := range []int{31, 32, 63, 64, 65, 127, 128, 129, 256, 257} {
		prefix := `"` + strings.Repeat(`\u4e2d\ud83d\ude00`, n) + strings.Repeat(`\n\\\"\/`, n)
		for _, suffix := range []string{`"`, `\u`, `\ud800`, `\ud800\u`, `\udc00"`, `\`} {
			input = append(input, prefix+suffix)
		}
	}
	input = append(input, "["+strings.Repeat("null,false,true,-450,0,19,3738,9223372036854775807,", 127)+"-9223372036854775808]")
	for _, n := range []int{17, 18, 19, 20, 128, 129} {
		for _, tail := range []string{"", "e-8", ".99"} {
			input = append(input, "[0,-0,1,-1,"+strings.Repeat("9", n)+tail+",-"+strings.Repeat("9", n)+tail+"]")
		}
	}
	rng := rand.New(rand.NewSource(4271))
	for i := range 2048 {
		x := math.Float64frombits(rng.Uint64())
		if !math.IsInf(x, 0) && !math.IsNaN(x) {
			s := strconv.FormatFloat(x, 'g', -1, 64)
			if !strings.ContainsAny(s, ".eE") {
				s += ".0"
			}
			input = append(input, s)
		}
		b := make([]byte, 1+i%54)
		if _, e := rng.Read(b); e != nil {
			t.Fatal(e)
		}
		for i, c := range b {
			if c < 32 || c == '"' || c == '\\' {
				b[i] = '_'
			}
		}
		input = append(input, `"`+string(b)+`"`)
	}
	for i := range 256 {
		input = append(input, string([]byte{byte(i)}), string([]byte{byte(i), 0x80, 0x80, 0x81}))
	}
	// Mutate structured input as data to reach incomplete tokens,
	// mismatched delimiters and invalid UTF-8 both inside and outside keys.
	sources := []string{`[[1, true, null, false],{"empty":{}}]`, `{"a":"\u0041","b":"\uD83D\uDE00","c":"text"}`, `["中文","☀","a\n\tb",2.5,1e-9]`, `{"k":-0.01E+20,"empty":[],"v":false}`}
	alphabet := "[]{}\":,0123.-x\\/tnufr \\u\r\n\t\x00\x02\x13\x7f\x81\xe1\xf0\xff"
	for i := range 8192 {
		s := sources[i%len(sources)]
		pos := rng.Intn(len(s))
		c := alphabet[rng.Intn(len(alphabet))]
		switch i % 5 {
		case 0:
			s = s[:pos]
		case 1:
			s = s[:pos] + s[pos+1:]
		case 2:
			s = s[:pos] + string([]byte{c}) + s[pos:]
		case 3:
			s = s[:pos] + string([]byte{c}) + s[pos+1:]
		case 4:
			s = s[:pos] + string([]byte{c, c}) + s[pos:]
		}
		input = append(input, s)
	}
	compareJSON(t, input)
}

// Exercise every two-byte sequence inside quotes and every byte at
// selected token boundaries, then mix lexical tokens with a fixed seed.
// Limit the output and working set of each PHP process independently.
func TestNativeJSONBoundaries(t *testing.T) {
	const block = 16384
	input := make([]string, 0, block)
	batches := 0
	flush := func() {
		t.Run(strconv.Itoa(batches), func(t *testing.T) { compareJSON(t, input) })
		batches++
		input = input[:0]
	}
	emit := func(s string) {
		input = append(input, s)
		if len(input) == block {
			flush()
		}
	}
	for i := range 65536 {
		emit(string([]byte{'"', byte(i >> 8), byte(i), '"'}))
	}
	for _, first := range []string{
		"", "\"", "t", "false", "1", "0", "0.", "1e", "0e+", "n", "[", "{",
		"[0", "[0,", "{\"k\"", "{\"k\":1", "{\"k\":1,", "{\"k\":",
		"\"\\", "\"\\u", "\"\\u000", "\"\\ud800", "\"\\ud800\\u", "\"\\ud800\\u98", "\"\\ud800\\u982",
	} {
		for i := range 256 {
			for _, last := range []string{
				"", "\"", " ]", "]", "x", "0", "}", "\t", "\"\\u0011\"", "1e12", "null", "true", "\\uAA00\"", "\"\\udfff\"",
				"[]", "[{}]", "{\"k\":false}"} {
				emit(first + string([]byte{byte(i)}) + last)
			}
		}
	}
	// Exercise all four hex positions in a second, consecutive escape.
	// This also reaches the batched reader after a valid first scalar.
	for i := range 4 {
		for c := range 256 {
			s := []byte(`"\u0041\u0000"`)
			s[9+i] = byte(c)
			emit(string(s))
		}
	}
	rnd := rand.New(rand.NewSource(1991))
	symbols := []string{
		"null", "true", "false", "[", "]", "{", "}", ",", ":", "0", "-", "+", ".", "e", "E", "0.2", "5", "42", "9e8",
		" ", "\x01", "\t", "\xfc", "\xe1", "\xef\xbb\xbf", "\"", "\"a\"", "\"\\u005f\"", "\"\\u0000\"", "\"\\ug046\"", "\"\\udfff\"",
		"\"\\uDD5A\\u0010\"", "\"\\udaaa\\u0066\"", "\"\\udaaa\\uDFFF\"", "\"\\uD88D\\uDFFF\"",
		"\"\xfe\"", "\"\\q", "\"\\\"", "\"\x13\"", "😄",
	}
	for range 65536 {
		var s string
		for range 1 + rnd.Intn(9) {
			s += symbols[rnd.Intn(len(symbols))]
		}
		emit(s)
	}
	if len(input) != 0 {
		flush()
	}
}

// Move escapes and malformed sequences across vector, scratch-buffer,
// allocation and polling boundaries. Generate the inputs here instead of
// storing large fixtures. Only the fixed PHP harness sees the hex data.
func TestNativeJSONVectors(t *testing.T) {
	rng := rand.New(rand.NewSource(996813))
	parts := []string{"Z", "WA 0-9 $ A", "茶", "🍵", "字母A", "a`é🙂漢字", "€سö", "\u2028", "\u2029", "👩‍🚀", "\u007f"}
	edges := []string{
		"\ufffd", "🙂", "a", "z", "€", "\u2028", "\u2029", "\n", "\x01", "\\", "/", "\\/", "\\\"",
		"\\u0041", "\\ud800", "\\ud800\\udfff", "\\uDc00", "\\u00xy", "\xe0\x80\x81", "\xed\xa0\x81",
		"\xf4\x90\x80\x80", "\xf5\x80\x80\x82", "\xe1\x80", "\xe0\xa0", "\xf0\x90", "\xf0\x90\x80",
		"\xf0\xa0\xbf!", "\xf4\x8f\xbf\xbf", "\x80", "\xff", "\xc0\x80", "\xc1\xbf", "\xe1\x80B", "\x7f",
		"\\\\u1234", "\x00", "\\u0000", "\\r\\t\\n", "\\udc00\\ud800", "\\uD800\\uD800", "\\u1234\\u4567A\\u7890",
	}
	text := func(n int) string {
		var b strings.Builder
		b.Grow(n)
		for b.Len() < n {
			part := parts[rng.Intn(len(parts))]
			if b.Len()+len(part) > n {
				part = "Z"
			}
			b.WriteString(part)
		}
		return b.String()
	}
	var batch []string
	size := 0
	emit := func(s string) {
		batch = append(batch, s)
		size += len(s)
		// Encoded output can expand many times over the raw input.
		if size >= 300000 {
			compareJSON(t, batch)
			batch = nil
			size = 0
		}
	}
	for _, pivot := range []int{16, 32, 127, 192, 256, 511, 767, 768, 1024, 1536, 2048, 4096, 32768, 65536, 131072} {
		count := len(edges)
		if pivot > 4096 {
			count = 3
		}
		for delta := -4; delta <= 4; delta++ {
			right := text(1024 + rng.Intn(31))
			left := text(pivot + delta)
			for j := range count {
				edge := edges[(j+delta+pivot)%len(edges)]
				body := left + edge + right
				switch rng.Intn(4) {
				case 0:
					emit(`"` + body + `"`)
				case 1:
					emit(`["x",{"03":1,"text":"` + body + `","v":2}]`)
				case 2:
					emit(`{"` + body + `":"\u4e2d\u6587"}`)
				case 3:
					emit(`"` + left + edge + `"`)
				}
			}
		}
	}
	// A long prefix of three-byte characters is consumed before the
	// mixed-text probe. Move separators and malformed input around both
	// boundaries, with enough text remaining to run another probe.
	suffix := strings.Repeat("🙂字a", 150)
	for _, n := range []int{7, 8, 9, 85, 86, 256, 341, 853, 1364} {
		prefix := strings.Repeat("字", n)
		for _, offset := range []int{0, 1, 255, 256, 257, 768} {
			left := prefix + strings.Repeat("x", offset)
			for _, edge := range []string{`\n`, `\u0041`, `\ud83d\ude00`, "🙂", "\u2028", "\x1f", "\xff", "\xe2\x82"} {
				emit(`"` + left + edge + suffix + `"`)
			}
		}
	}
	if len(batch) > 0 {
		compareJSON(t, batch)
	}
}

// Compare error priority when more than one token is invalid. In
// particular a property name may be legal in an associative array
// but invalid in an object. Depth also affects which error is first.
func TestNativeJSONDepth(t *testing.T) {
	rnd := rand.New(rand.NewSource(297114))
	values := []string{
		"", "1e", "42", "  ", "null", "-", "0.", ":", "{", "[", "}", "]", "[}", "{]", "truefalse",
		"\"\x01\"", `"\u0000x"`, "null\u00a0", "null\x80", `"\uD800\uD800"`, "\"\x81\xff\"", `"\uDC00"`,
		`"123"`, "[1,2,3,4,5,6,7,8,9,10]", "-1e+999", "{\"\xff\":\"a\"}", "[1,\x00]", `[0,"中文",null]`,
		"[1 2]", "{\"a\":1,\n\t", "\xff", `["\ufFfF"]`, "\"\xed\xa0\x80\"", "\"\xf4\x90\x81\x81\"",
		"\"\xc0\x84\"", "\"\xe0\x80\x85\"", "\"\xe2\x80\u2029\"", `{"\u0000x":null}`, "{\"\u00a0\\u0000\":1}",
	}
	prefixes := []string{"[", "[0,", "[0,-1,2, 3,4,5,6,\n", `{"a":`, "{\"\xff\":", `{"\u0000x":`, ` {"a":1,"b":`, `{"01":null, "1":`}
	tails := []string{"", "1", "true", "false", "\"\xff\"", `"\uDA00"`, "}", "[", "\x02", "\t  ", "\xc3"}
	pick := func(set []string) string { return set[rnd.Intn(len(set))] }
	vm := php.New()
	call := func(name string, args ...php.Value) php.Value {
		v, err := vm.Call(context.Background(), name, args...)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	var checks int
	for batch := range 20 {
		rows := make([]string, 1024)
		for i := range rows {
			s := pick(values)
			for range rnd.Intn(10) {
				p := pick(prefixes)
				end := "}"
				if p[0] == '[' {
					end = "]"
				}
				if rnd.Intn(8) == 0 {
					end = pick(tails)
				}
				s = p + s + end
			}
			if rnd.Intn(3) == 0 {
				s += pick(tails)
			}
			if batch == 0 && i < len(values) {
				s = values[i]
			}
			rows[i] = hex.EncodeToString([]byte(s))
		}
		data, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		cli := phpref.Run(t, `
foreach(json_decode(stream_get_contents(STDIN),true,16,JSON_THROW_ON_ERROR) as $hex){
    $s=hex2bin($hex); $out=[];
    foreach([1,2,3,4,6,8,15] as $d){
        foreach([0,JSON_INVALID_UTF8_IGNORE] as $f){
            $valid=json_validate($s,$d,$f);
            $check=[(int)$valid,json_last_error()];
            json_decode($s,false,$d,$f); $check[]=json_last_error();
            json_decode($s,true,$d,$f); $check[]=json_last_error();
            $out[]=$check;
        }
    }
    echo json_encode($out,JSON_THROW_ON_ERROR),"\n";
}`, nil, data)
		for _, h := range rows {
			raw, err := hex.DecodeString(h)
			if err != nil {
				t.Fatal(err)
			}
			s := php.String(string(raw))
			var want [][]int64
			if err := cli.Decode(&want); err != nil {
				t.Fatal(err)
			}
			if len(want) != 14 {
				t.Fatal(want)
			}
			for _, d := range []int64{1, 2, 3, 4, 6, 8, 15} {
				for _, f := range []int64{0, 1 << 20} {
					valid := call("json_validate", s, php.Int(d), php.Int(f))
					codes := [4]int64{0, call("json_last_error").Int()}
					if valid == php.Bool(true) {
						codes[0] = 1
					} else if valid != php.Bool(false) {
						t.Fatalf("json_validate returned %v", valid)
					}
					for i, asArray := range []bool{false, true} {
						call("json_decode", s, php.Bool(asArray), php.Int(d), php.Int(f))
						codes[2+i] = call("json_last_error").Int()
					}
					if len(want[0]) != 4 || codes != [4]int64(want[0]) {
						t.Fatalf("input %q depth %d flags %d: [valid, validation error, object error, array error] = %v, PHP %v", raw, d, f, codes, want[0])
					}
					want = want[1:]
					checks += 3
				}
			}
		}
	}
	t.Logf("%d JSON depth and error checks matched PHP", checks)
}

func compareJSON(t *testing.T, input []string) {
	rows := make([]string, len(input))
	for i, s := range input {
		rows[i] = hex.EncodeToString([]byte(s))
	}
	data, e := json.Marshal(rows)
	if e != nil {
		t.Fatal(e)
	}
	cli := phpref.Run(t, `
function record($v){return json_last_error().":".($v===false?"!":$v);}
foreach(json_decode(stream_get_contents(STDIN),true,16,JSON_THROW_ON_ERROR) as $hex){
    $s=hex2bin($hex); $out=[];
    foreach([0,15,512,1048576,2097152,3145728,2097472,2304] as $flags){
        $out[]=record(json_encode($s,$flags));
    }
    $out[]=record(json_validate($s));
    foreach([[false,0,0],[true,2,32],[null,1048577,128],[false,2097152,1344],[true,3145728,16]] as [$assoc,$d,$f]){
        $v=json_decode($s,$assoc,512,$d);
        $type=json_last_error().":".get_debug_type($v).":";
        $out[]=$type.record(json_encode($v,$f));
    }
    echo json_encode($out,JSON_THROW_ON_ERROR),"\n";
}`, nil, data)
	vm := php.New()
	call := func(name string, args ...php.Value) php.Value {
		v, err := vm.Call(context.Background(), name, args...)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	code := func() string { return call("json_last_error").String() + ":" }
	record := func(v php.Value) string {
		if v == php.Bool(false) {
			return code() + "!"
		}
		return code() + v.String()
	}
	failures := 0
	paths := 0
	for i, s := range input {
		var want []string
		if e = cli.Decode(&want); e != nil {
			t.Fatal(i, e)
		}
		if len(want) != 14 {
			t.Fatal(i, want)
		}
		check := func(j int, actual string) {
			paths++
			if want[j] != actual {
				failures++
				if failures <= 8 {
					t.Logf("row=%d part=%d %.128x PHP %.140q VM %.140q", i, j, s, want[j], actual)
				}
			}
		}
		raw := php.String(s)
		for j, flag := range []int64{0, 15, 512, 1048576, 2097152, 3145728, 2097472, 2304} {
			check(j, record(call("json_encode", raw, php.Int(flag))))
		}
		check(8, record(call("json_validate", raw)))
		for j, flags := range []struct {
			assoc          php.Value
			decode, encode int64
		}{
			{php.Bool(false), 0, 0}, {php.Bool(true), 2, 32}, {php.Null(), 1048577, 128}, {php.Bool(false), 2097152, 1344}, {php.Bool(true), 3145728, 16},
		} {
			v := call("json_decode", raw, flags.assoc, php.Int(512), php.Int(flags.decode))
			before := code() + call("get_debug_type", v).String() + ":"
			check(9+j, before+record(call("json_encode", v, php.Int(flags.encode))))
		}
	}
	t.Logf("%d JSON inputs, %d outcomes, %d differences", len(input), paths, failures)
	if failures != 0 {
		t.Fail()
	}
}

// Exercise reentrant callbacks, references, enum values and error state
// with the same fixed script on PHP, source and loaded bytecode.
func TestNativeJSONObjects(t *testing.T) {
	const script = `<?php
declare(strict_types=1);
class Item implements JsonSerializable {
    public int $calls=0;
    public function __construct(private int $mode) {}
    public function jsonSerialize():mixed {
        $this->calls++;
        if ($this->mode===1) return $this;
        if ($this->mode===2) return ['loop'=>$this];
        if ($this->mode===3) return [json_encode($this),json_last_error()];
        if ($this->mode===4) {json_decode('{');throw new LogicException('no',32);}
        return ['z'=>1,'label'=>"茶😀",'n'=>1.0,'fraction'=>0.125];
    }
}
class Base {private int $id=1; protected int $counter=4; public string $name='tea';}
class Child extends Base { public int $count; public int $price=55; }
enum Unit { case EACH; }
enum Code:int { case STOCK=20; }
enum Tag:string { case TAX="value"; }
enum Custom implements JsonSerializable {
    case SHIP;
    public function jsonSerialize():mixed{return ['id'=>$this->name];}
}
function show(mixed $v, int $f, int $d):array {
    json_encode(INF);
    try {
        $s=json_encode(value:$v,flags:$f,depth:$d);
        return [$s,json_last_error(),json_last_error_msg()];
    } catch(Throwable $e) {
        return [get_class($e),$e->getCode(),$e->getMessage(),json_last_error()];
    }
}
$a=[1];$a[]=&$a;
$o=new stdClass;$o->self=$o;
$v = new Item(0); $self = new Item(1); $cycle=new Item(2);
$reenter=new Item(3); $throws=new Item(4);
$cases=[ $v, $self, $cycle, $reenter, $throws, [$v,$v], new Child,
    [Code::STOCK,Tag::TAX,Unit::EACH,Custom::SHIP], [[$v]],
    [$a], $o, [[NAN]], [["\xff"]], ["\xff"=>1,2=>3],
    [true, 0.0,1.2,2.0,1.2e-5,1e17], [0=>true,2=>'o',1=>true],
    fn()=>5, new Exception("hidden") ];
$out=[];
foreach([0,JSON_THROW_ON_ERROR,JSON_PARTIAL_OUTPUT_ON_ERROR|JSON_THROW_ON_ERROR,JSON_PRETTY_PRINT|JSON_UNESCAPED_UNICODE|JSON_INVALID_UTF8_SUBSTITUTE] as $flags){
    foreach([1,8] as $depth) {
        foreach($cases as $value) $out[]=show($value,$flags,$depth);
    }
}
$out[]=[$v->calls,$self->calls,$cycle->calls,$reenter->calls,$throws->calls];
return json_encode($out, JSON_THROW_ON_ERROR);
`
	checkJSONObjects(t, script)
}

func TestNativeJSONScope(t *testing.T) {
	checkJSONObjects(t, `<?php
class ScopeBase {
    private function jsonSerialize():mixed {return "private";}
    public function render(){return [$this->jsonSerialize(),json_encode($this)];}
}
class ScopeChild extends ScopeBase implements JsonSerializable {
    public function jsonSerialize():mixed {return "public";}
}
class ScopeGrandchild extends ScopeChild {
    public function jsonSerialize():mixed {return "overridden";}
}
return json_encode([(new ScopeChild)->render(),(new ScopeGrandchild)->render()]);
`)
}

func TestNativeJSONMutation(t *testing.T) {
	checkJSONObjects(t, `<?php
class Mut implements JsonSerializable {
    public function __construct(public object $o, public int $mode){}
    public function jsonSerialize(): mixed {
       $p=$this->o;
       switch($this->mode) {
         case 0:unset($p->items[2]);break;
         case 1:unset($p->items[1]);break;
         case 2:unset($p->items[0]);break;
         case 3:$p->items[1]=39;break;
         case 4:$p->items[]=44;break;
         case 5:$p->items=[];break;
         case 6:unset($p->b);$p->c=45;break;
         case 7:unset($p->a);break;
         case 8:unset($p->a); $p->z=7;break;
         case 9:$p->z=7;break;
         case 10:$p->b=77;break;
         case 11:unset($p->b);$p->b=78;break;
       }
       return 1;
    }
}
class Declared {public $a; public $b; public $c;}
$out=[];
for($i=0;$i<18;$i++){
    $x=$i < 12 ? new stdClass : new Declared;
    if ($i<6) {$x->items=[new Mut($x,$i),2,3];} else {$x->a=new Mut($x,($i < 12 ? $i : $i-6));$x->b=2;$x->c=3;}
    $out[]=json_encode($x);
}
$x=new stdClass;$x->a=new Mut($x,10);$y=2;$x->b=&$y;$x->c=3;$out[]=json_encode($x);$out[]=$y;
$x=new stdClass;$x->items=[new Mut($x,3),2,3];$z=&$x->items[1];$out[]=json_encode($x);$out[]=$z;
$x=new stdClass;$x->items=[new Mut($x,3),2,3];$w=&$x->items;$out[]=json_encode($x);$out[]=$w[1];
return json_encode($out, JSON_THROW_ON_ERROR);
`)
}

func checkJSONObjects(t *testing.T, script string) {
	t.Helper()
	var expected string
	if e := phpref.Run(t, `error_reporting(E_ERROR); echo json_encode(require 'program.php', JSON_THROW_ON_ERROR);`, []byte(script), nil).Decode(&expected); e != nil {
		t.Fatal(e)
	}
	p, err := php.Compile(script)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := p.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	q, err := php.LoadProgram(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*php.Program{p, q} {
		for _, opt := range []bool{false, true} {
			v, err := php.New(php.WithOptimizations(opt)).Run(context.Background(), program)
			if err != nil {
				t.Fatal(err)
			}
			if v == php.String(expected) {
				continue
			}
			var want, got []json.RawMessage
			if json.Unmarshal([]byte(expected), &want) != nil || json.Unmarshal([]byte(v.String()), &got) != nil || len(want) != len(got) {
				t.Fatalf("unexpected results: %.150s", v)
			}
			count := 0
			for i := range want {
				if string(want[i]) != string(got[i]) {
					count++
					if count <= 10 {
						t.Logf("row %d: PHP %s VM %s", i, want[i], got[i])
					}
				}
			}
			t.Fatalf("%d differences", count)
		}
	}
}

func TestNativeJSONOptions(t *testing.T) {
	const body = `
class TextJSON {function __toString():string{return "[1]";}}
$out=[];
foreach(["","0","1e999","null","bad","{\"k\":[1]}","\"a\xff\""] as $s){
    foreach([0,1,2,512,2147483647,2147483648,4294967297,-1] as $depth) {
        foreach([0,JSON_THROW_ON_ERROR,JSON_INVALID_UTF8_IGNORE,JSON_INVALID_UTF8_SUBSTITUTE] as $flags) {
            json_encode(INF);
            try {
               $v=json_decode(json:$s,flags:$flags,depth:$depth);
               $out[]=[get_debug_type($v),json_last_error(),json_encode($v,JSON_PARTIAL_OUTPUT_ON_ERROR)];
            } catch(Throwable $e){ $out[]=[get_class($e),$e->getCode(),json_last_error()]; }
            json_encode(INF);
            try {
                $out[]=[json_validate(json:$s,flags:$flags,depth:$depth),json_last_error()];
            } catch(Throwable $e){ $out[]=[get_class($e),$e->getCode(),json_last_error()]; }
            json_encode(INF);
            try {
                $out[]=[json_encode(value:[$s],flags:$flags,depth:$depth),json_last_error()];
            } catch(Throwable $e){ $out[]=[get_class($e),$e->getCode(),json_last_error()]; }
        }
    }
}
foreach([false,true,null,0,1,1.5,"1","0","true","no",[],new TextJSON] as $a) {
    try { $out[]=json_decode($a); } catch (Throwable $e){ $out[]=get_class($e); }
    try { $out[]=json_validate($a); } catch (Throwable $e){ $out[]=get_class($e); }
    try { $out[]=get_debug_type(json_decode('{}',$a,128,JSON_OBJECT_AS_ARRAY)); } catch (Throwable $e){ $out[]=get_class($e); }
    try { $out[]=json_encode(1.0,$a); } catch (Throwable $e){ $out[]=get_class($e); }
}
return json_encode($out,JSON_THROW_ON_ERROR);
`
	for _, strict := range []string{"0", "1"} {
		checkJSONObjects(t, "<?php declare(strict_types="+strict+");"+body)
	}
}

func TestNativeJSONEscapes(t *testing.T) {
	checkJSONObjects(t, `<?php
$out=[];
$s="";
foreach([1,2,3,4,5,7,8,15,31,126,127,128,129,255,256,257,513] as $n){
    while(strlen($s)<$n) $s.="\n";
    $value=$s."\"/\x08\x0c\r\t\\\x00";
    foreach([0,JSON_HEX_QUOT,JSON_UNESCAPED_SLASHES,JSON_HEX_QUOT|JSON_UNESCAPED_SLASHES] as $flags){
        $json=json_encode($value,$flags);
        $out[]=[$json,json_validate($json),json_decode($json)===$value];
    }
    $prefix="\"";
    for($i=0;$i<$n;$i++)$prefix.="\\t";
    foreach(["\\z","\\","\\u12","\\ud800"] as $suffix){
        $bad=$prefix.$suffix."\"";
        $out[]=[json_decode($bad),json_last_error(),json_validate($bad),json_last_error()];
    }
}
// Repeated Unicode escapes interspersed with single ASCII bytes. Stop
// at a later escape, an invalid surrogate, an escaped quote or a raw byte.
$run='\u4e2d\u6587A\ud83D\udce6';
for($i=0;$i<9;$i++){
    foreach(['"', '\nX"', '\"end"', '\uDFFF"', '\uD800\u1234"', '\uzzzz"', "\x01\""] as $suffix){
        $json='{"text":"'.$run.$suffix.'}';
        $out[]=[json_decode($json,true),json_last_error(),json_validate($json),json_last_error()];
    }
    $run.=$run;
}
return json_encode($out,JSON_THROW_ON_ERROR);`)
}

func TestNativeJSONNumbers(t *testing.T) {
	// Numeric-looking identifiers stay strings unless JSON_NUMERIC_CHECK is selected.
	var values []string
	for _, sign := range []string{"", "-", "+"} {
		for _, body := range []string{
			"0", "00", "123", "00001234", ".5", "0.", "-.1", "1e12", "12.00e-003", "1e+", "1e-999",
			"0x12", "0_12", "0777", "1_500", "015e+2", "0e-001", "0123456789012345678901",
			"9223372036854775807", "9223372036854775808", "9223372036854775809", "18446744073709551615",
			"1e309", "4.9406564584124654e-324", "2.2250738585072014e-308", "2.2250738585072012e-308",
			"1.7976931348623157e+308", "1.7976931348623159e+308",
			"1.00000000000000011102230246251565404236316680908203125",
			"1.00000000000000011102230246251565404236316680908203126",
		} {
			for _, wrap := range []string{"", " ", "\r\n\t", "\v\f", "\x00", "￥", "\u00a0"} {
				values = append(values, wrap+sign+body+wrap)
			}
		}
	}

	start := len(values)
	for _, n := range []int{18, 19, 20, 21, 23, 64, 128, 256, 512, 1024, 4096, 65536} {
		values = append(values, strings.Repeat("0", n)+"123", strings.Repeat("9", n), strings.Repeat("7", n)+"e-"+strconv.Itoa(n))
	}
	// Just below, on and above the midpoint between 1 and the next double.
	for _, n := range []int{779, 780, 781, 798, 799, 800, 801, 802, 803, 1024, 4096, 19998, 19999, 20000, 20001, 20308, 32001, 52000} {
		for _, last := range []string{"4", "5", "6"} {
			d := "10000000000000001110223024625156540423631668090820312" + last
			zeros := strings.Repeat("0", n-len(d))
			values = append(values, d+zeros+"e-"+strconv.Itoa(n-1), d+zeros+"1e-"+strconv.Itoa(n),
				"0."+strings.Repeat("0", n)+d+"e+"+strconv.Itoa(n+1))
		}
		values = append(values, "0."+strings.Repeat("0", n)+"7e"+strconv.Itoa(n+1),
			"-"+strings.Repeat("4", n)+"e-00000000"+strconv.Itoa(n))
	}
	compareJSON(t, values[start:])

	rng := rand.New(rand.NewSource(165971))
	for len(values) < 131072 {
		n := math.Float64frombits(rng.Uint64())
		if !math.IsInf(n, 0) && !math.IsNaN(n) {
			values = append(values, strconv.FormatFloat(n, 'g', -1, 64))
		}
	}
	vm := php.New()
	ctx := context.Background()
	for i := 0; i < len(values); i += 8192 {
		part := values[i:min(i+8192, len(values))]
		data, err := json.Marshal(part)
		if err != nil {
			t.Fatal(err)
		}
		cli := phpref.Run(t, `
foreach(json_decode(stream_get_contents(STDIN),true,8,JSON_THROW_ON_ERROR) as $n){
    echo json_encode([json_encode($n),json_encode($n,JSON_NUMERIC_CHECK),
        json_encode($n,JSON_NUMERIC_CHECK|JSON_PRESERVE_ZERO_FRACTION)],JSON_THROW_ON_ERROR),"\n";
}`, nil, data)
		for j, s := range part {
			var want []string
			if err = cli.Decode(&want); err != nil || len(want) != 3 {
				t.Fatalf("row %d: %v (width %d)", i+j, err, len(want))
			}
			for k, flags := range []int64{0, 32, 1056} {
				got, err := vm.Call(ctx, "json_encode", php.String(s), php.Int(flags))
				if err != nil || got != php.String(want[k]) {
					t.Fatalf("row %d len %d %.70q flags %d PHP %.70q Go %.70q (%v)", i+j, len(s), s, flags, want[k], got.String(), err)
				}
			}
		}
	}
	t.Logf("%d strings, %d numeric encoding results", len(values), len(values)*3)
}
