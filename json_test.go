package php_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	php "github.com/AliceSync/go-php"
)

func TestPHPJSON(t *testing.T) {
	for _, tc := range []struct {
		label, src string
		want       php.Value
	}{
		{"order", `$x=json_decode('{"z":1,"a":2,"z":3,"5":"five","05":"pad"}');return get_class($x).':'.json_encode($x);`, php.String(`stdClass:{"z":3,"a":2,"5":"five","05":"pad"}`)},
		{"assoc", `$x=json_decode(associative:true,json:'{"5":1,"3":2,"5":3,"05":4,"-0":5,"-1":6,"01":7}');return array_keys($x)===[5,3,"05","-0",-1,"01"]&&$x[5]===3;`, php.Bool(true)},
		{"list", `$x=json_decode('{"0":"a","1":[]}',true);return json_encode($x);`, php.String(`["a",[]]`)},
		{"force", `return json_encode([[],[2,3]],flags:JSON_FORCE_OBJECT);`, php.String(`{"0":{},"1":{"0":2,"1":3}}`)},
		{"sparse", `return json_encode([1=>'a',0=>'b','x'=>2]);`, php.String(`{"1":"a","0":"b","x":2}`)},
		{"empty", `return json_encode([json_decode('{}'),json_decode('[]'),json_decode('{}',true),json_decode('{}',flags:JSON_OBJECT_AS_ARRAY),json_decode('{}',false,flags:JSON_OBJECT_AS_ARRAY)]);`, php.String(`[{},[],[],[],{}]`)},
		{"copy", `$x=json_decode('{"x":[1],"o":{"i":2}}',true);$y=$x;$y['x'][0]=3;$y['o']['i']=4;return json_encode([$x,$y]);`, php.String(`[{"x":[1],"o":{"i":2}},{"x":[3],"o":{"i":4}}]`)},
		{"object", `class A{public int $uninit;public $a='a';protected $secret=1;private $token=2;} class B extends A {public $b=3;}$x=new B;$x->extra='ok';return json_encode($x);`, php.String(`{"a":"a","b":3,"extra":"ok"}`)},
		{"custom", `class Row implements JsonSerializable{function __construct(private int $x){} function jsonSerialize():mixed{return ['n'=>$this->x];}} $v=new Row(3);return json_encode([$v,$v]);`, php.String(`[{"n":3},{"n":3}]`)},
		{"custom-self", `class A implements JsonSerializable{public $x=1;function jsonSerialize():mixed{return $this;}}return json_encode(new A);`, php.String(`{"x":1}`)},
		{"custom-recursion", `class A implements JsonSerializable{function jsonSerialize():mixed{return ['self'=>$this];}}return json_encode(new A,JSON_PARTIAL_OUTPUT_ON_ERROR).':'.json_last_error();`, php.String(`{"self":null}:6`)},
		{"custom-reenter", `class A implements JsonSerializable{function jsonSerialize():mixed{return json_encode($this);}}return json_encode(new A).':'.json_last_error();`, php.String("false:0")},
		{"custom-scope", `class ParentScope {
                private function jsonSerialize():mixed{return "private";}
                public function render(){return $this->jsonSerialize().':'.json_encode($this);}
            }
            class View extends ParentScope implements JsonSerializable{
                public function jsonSerialize():mixed{return "public";}
            }
            return (new View)->render();`, php.String(`private:"public"`)},
		{"custom-throws", `class A implements JsonSerializable{function jsonSerialize():mixed{throw new LogicException("no",72);}}try{json_encode(new A,JSON_PARTIAL_OUTPUT_ON_ERROR);}catch(LogicException $e){return $e->getCode();}`, php.Int(72)},
		{"custom-failure-state", `class A implements JsonSerializable{function jsonSerialize():mixed{json_decode("{");throw new Exception;}}json_encode(INF);try{json_encode(new A);}catch(Exception $e){return json_last_error();}`, php.Int(0)},
		{"depth-error-order", `json_encode([["\xff"]],depth:1);return json_last_error();`, php.Int(5)},
		{"depth-callback", `class A implements JsonSerializable{public $n=0;function jsonSerialize():mixed{return ++$this->n;}} $a=new A;json_encode([[$a]],depth:1);return $a->n.":".json_last_error();`, php.String("1:1")},
		{"enum", `enum E{case A;}enum Price:int{case Low=2;}enum Code:string{case Ready='ready';}return json_encode([Price::Low,Code::Ready,E::A],JSON_PARTIAL_OUTPUT_ON_ERROR).':'.json_last_error();`, php.String("[2,\"ready\",0]:11")},
		{"enum-error-order", `enum E{case A;}json_encode([E::A,"\xff"]);return json_last_error();`, php.Int(11)},
		{"enum-throws", `enum E{case A;}try{json_encode(E::A,JSON_THROW_ON_ERROR);}catch(JsonException $e){return $e->getCode()===JSON_ERROR_NON_BACKED_ENUM;}`, php.Bool(true)},
		{"mutate-items", `class Change implements JsonSerializable {
                function __construct(public stdClass $x){}
                function jsonSerialize():mixed{unset($this->x->items[2]);return 1;}
            }
            $p=new stdClass;$p->items=[new Change($p),2,3];
            return json_encode($p).":".count($p->items);`, php.String(`{"items":[1,2,3]}:2`)},
		{"mutate-fields", `class Change implements JsonSerializable {
                function __construct(public object $x){}
                function jsonSerialize():mixed{unset($this->x->b);$this->x->c=45;return 1;}
            }
            class Declared{public $a;public $b;public $c;}
            $s="";
            foreach([new stdClass,new Declared] as $p){$p->a=new Change($p);$p->b=2;$p->c=3;$s.=json_encode($p);}
            return $s;`, php.String(`{"a":1,"b":2,"c":3}{"a":1,"c":45}`)},
		{"closures", `function g(){yield 1;} return json_encode([fn()=>1,g(),new Exception("x")]);`, php.String("[{},{},{}]")},
		{"line", `return json_encode("a/b中😀\u{2028}\u{2029}\n");`, php.String(`"a\/b\u4e2d\ud83d\ude00\u2028\u2029\n"`)},
		{"raw", `return json_encode("a/b中😀\u{2028}\u{2029}",JSON_UNESCAPED_SLASHES|JSON_UNESCAPED_UNICODE|JSON_UNESCAPED_LINE_TERMINATORS);`, php.String("\"a/b中😀\u2028\u2029\"")},
		{"script", `return json_encode("<\"/'>&",JSON_HEX_TAG|JSON_HEX_QUOT|JSON_HEX_APOS|JSON_HEX_AMP);`, php.String(`"\u003C\u0022\/\u0027\u003E\u0026"`)},
		{"pretty", `return json_encode(["z"=>[1,2],"f"=>[]],JSON_PRETTY_PRINT);`, php.String("{\n    \"z\": [\n        1,\n        2\n    ],\n    \"f\": []\n}")},
		{"surrogate", `return json_decode('"\ud83d\ude00\u4e2d"');`, php.String("😀中")},
		{"number", `return json_encode([0.0,1.0,1.23,1e-5,1e-4,1e16,1e17,1.2345678901234567],JSON_PRESERVE_ZERO_FRACTION);`, php.String(`[0.0,1.0,1.23,1.0e-5,0.0001,10000000000000000.0,1.0e+17,1.2345678901234567]`)},
		{"numeric", `return json_encode(["0012","+23","+.8","1.","12e3","-001","1e999","abc","1.2.3"],JSON_NUMERIC_CHECK);`, php.String(`[12,23,0.8,1,12000,-1,"1e999","abc","1.2.3"]`)},
		{"int", `$v=json_decode('[9223372036854775807,-9223372036854775808,-0,0.0,1e10]');return $v===[PHP_INT_MAX,PHP_INT_MIN,0,0.0,1e10];`, php.Bool(true)},
		{"big", `$v=json_decode('9223372036854775808');$w=json_decode('[-9223372036854775809,9223372036854775808]',flags:JSON_BIGINT_AS_STRING);return is_float($v)&&$w===['-9223372036854775809','9223372036854775808'];`, php.Bool(true)},
		{"overflow", `return is_float(json_decode('1e999'))&&json_encode(INF)===false&&json_last_error()===JSON_ERROR_INF_OR_NAN;`, php.Bool(true)},
		{"nan", `return json_encode([NAN,INF,-INF],JSON_PARTIAL_OUTPUT_ON_ERROR|JSON_THROW_ON_ERROR).':'.json_last_error();`, php.String("[0,0,0]:7")},
		{"array-recursion", `$x=[1];$x[]=&$x;return json_encode($x,JSON_PARTIAL_OUTPUT_ON_ERROR).':'.json_last_error();`, php.String("[1,null]:6")},
		{"object-recursion", `$x=new stdClass;$x->x=$x;return json_encode($x)===false&&json_last_error()===JSON_ERROR_RECURSION;`, php.Bool(true)},
		{"nested", `return json_encode([[1]],JSON_PARTIAL_OUTPUT_ON_ERROR,1).':'.json_last_error();`, php.String("[[1]]:1")},
		{"depth", `return json_encode([],depth:1)==='[]'&&json_decode('[]',depth:1)===null&&json_last_error()===JSON_ERROR_DEPTH&&json_validate('[]',2);`, php.Bool(true)},
		{"invalid-key", `$s='{"\u0000x":2}';return json_validate($s)&&json_decode($s)===null&&json_last_error()===JSON_ERROR_INVALID_PROPERTY_NAME&&json_decode($s,true)["\0x"]===2;`, php.Bool(true)},
		{"invalid-bytes", `return json_encode("\xe1\x80",JSON_INVALID_UTF8_SUBSTITUTE);`, php.String(`"\ufffd"`)},
		{"throw", `json_encode(INF);try{json_decode('{',flags:JSON_THROW_ON_ERROR);}catch(JsonException $e){return $e->getCode().':'.$e->getMessage().':'.json_last_error();}`, php.String("4:Syntax error:7")},
		{"partial-key", `$k="\xff";return json_encode([$k=>$k],JSON_PARTIAL_OUTPUT_ON_ERROR).':'.json_last_error();`, php.String(`{"":null}:5`)},
		{"validate", `return json_validate(json:'{"x":"\u0000"}')&&!json_validate('{"x":1,}')&&json_last_error_msg()==='Syntax error';`, php.Bool(true)},
		{"types", `declare(strict_types=1); try{json_decode(1);}catch(TypeError $e){return json_decode("1")===1;}`, php.Bool(true)},
	} {
		t.Run(tc.label, func(t *testing.T) { checkTypePaths(t, tc.src, tc.want) })
	}
}

func TestNestedBuiltinCalls(t *testing.T) {
	// Exercise both the outer JSON receiver and nested callbacks.
	// An exception must release every receiver before the next call.
	checkTypePaths(t, `class Node implements JsonSerializable {
    public $next;
    public int $calls=0;
    public function jsonSerialize():mixed {
        ++$this->calls;
        if ($this->next===false) throw new LogicException("abort",72);
        if ($this->next===null) return 7;
        $text=json_encode(flags:JSON_THROW_ON_ERROR,value:$this->next);
        return json_decode(json:$text,depth:8,flags:JSON_THROW_ON_ERROR);
    }
}
$a=new Node; $b=new Node; $c=new Node;
$a->next=$b; $b->next=$c;
$out=[];
foreach ([$a,$b,$c,false,null] as $end) {
    $c->next=$end;
    try { $out[]=json_encode(value:$a,flags:JSON_THROW_ON_ERROR); }
    catch (Throwable $e) { $out[]=get_class($e).$e->getCode(); }
}
$out[]=json_encode([$a,$a,$c]);
return json_encode([$out,$a->calls,$b->calls,$c->calls]);`, php.String(`[["JsonException6","JsonException6","JsonException6","LogicException72","7","[7,7,7]"],7,7,8]`))
	// Coercing an outer named parameter can run PHP with its own
	// argument order. The outer binder must keep its other values.
	checkTypePaths(t, `class Term {
    public function __toString(): string {
        return mb_substr(start:1,string:'x订单预览',encoding:'UTF-8',length:4);
    }
}
$src=json_encode(value:['x'=>'ok']);
$obj=json_decode(flags:JSON_THROW_ON_ERROR,json:$src);
return json_encode(value:[
    function_exists(function:'json_decode'),
    class_exists(autoload:false,class:'Term'),
    str_contains(needle:'单',haystack:new Term),
    mb_substr(length:2,encoding:'UTF-8',start:1,string:new Term),
    json_validate(flags:0,json:$src),
    $obj->x
], flags:JSON_UNESCAPED_UNICODE);`, php.String(`[true,true,true,"单预",true,"ok"]`))
}

func TestJSONErrorCodes(t *testing.T) {
	vm := php.New()
	for input, code := range map[string]int64{
		`[1"bad]`: 3, `1"ok"`: 4, `true"\ud800"`: 10, "false\"\xff\"": 5,
		"": 4, " ": 4, "[": 4, "{]": 2, "[}": 2, "[1}": 2, `{"a":1]`: 2, "\"text": 3, `"\q"`: 4, `"\u111"`: 4, `"\ud800"`: 10, `"\udc00"`: 10, `"\ud800\u0000"`: 10, "\x00": 3, "1\xff": 5,
		"\xEF\xBB\xBF{}": 4, "[1,\x00]": 3, "01": 4, "+1": 4, "1e": 4, "1.": 4, "0x1": 4, "false true": 4, "\"\xff\"": 5, "\"a\nb\"": 3,
	} {
		for _, name := range []string{"json_decode", "json_validate"} {
			v, err := vm.Call(ctx, name, php.String(input))
			if err != nil || name == "json_decode" && !v.IsNull() || name == "json_validate" && v != php.Bool(false) {
				t.Fatalf("%s %q: %v %v", name, input, v, err)
			}
			v, err = vm.Call(ctx, "json_last_error")
			if err != nil || v != php.Int(code) {
				t.Errorf("%s %q: %v %v, want %d", name, input, v, err, code)
			}
		}
	}
	for _, s := range []string{`json_validate('[]',flags:JSON_THROW_ON_ERROR);`, `json_decode("[]",true,0);`, `json_validate('[]',2147483648);`} {
		if _, e := vm.Eval(ctx, s); !errors.Is(e, php.ErrorKind("ValueError")) {
			t.Errorf("%s: %v", s, e)
		}
	}
	negativeZero := php.Float(math.Copysign(0, -1))
	v, e := vm.Call(ctx, "json_encode", negativeZero)
	want(t, v, e, php.String("-0"))
	v, e = vm.Call(ctx, "json_encode", negativeZero, php.Int(1024))
	want(t, v, e, php.String("-0.0"))
}

// An incomplete fraction or exponent follows a complete number. PHP
// assigns that prefix before reporting the invalid token after it.
func TestJSONNumberErrorPrecedence(t *testing.T) {
	vm := php.New()
	for _, tc := range []struct {
		token       string
		objectError int64
	}{
		{"0.", 9}, {"-2.e", 9}, {"1e", 9}, {"0E+", 9}, {"-4.23e-", 9},
		{"-", 4}, {".1", 4}, {"+1", 4}, {"[1e]", 4},
	} {
		arg := php.String(`{"\u0000key":` + tc.token + `}`)
		for _, asArray := range []bool{false, true} {
			v, err := vm.Call(ctx, "json_decode", arg, php.Bool(asArray))
			want(t, v, err, php.Null())
			code := tc.objectError
			if asArray {
				code = 4
			}
			v, err = vm.Call(ctx, "json_last_error")
			want(t, v, err, php.Int(code))
		}
		v, err := vm.Call(ctx, "json_validate", arg)
		want(t, v, err, php.Bool(false))
		v, err = vm.Call(ctx, "json_last_error")
		want(t, v, err, php.Int(4))
	}
	checkTypePaths(t, `try {
			json_decode('{"\u0000key":1e+}',flags:JSON_THROW_ON_ERROR);
		} catch (JsonException $e) {
			return $e->getCode()===JSON_ERROR_INVALID_PROPERTY_NAME;
		}
		return false;`, php.Bool(true))
}

func TestJSONRecordEncodings(t *testing.T) {
	p, err := php.Compile(`return [json_encode($rows,$flags,$depth),json_last_error()];`)
	must(t, err)
	row := func(pairs ...php.Pair) php.Value {
		t.Helper()
		v, e := php.Array(pairs...)
		must(t, e)
		return v
	}
	pair := func(k string, v php.Value) php.Pair { return php.Pair{Key: php.String(k), Value: v} }
	records := []php.Value{
		row(pair("", php.Null()), pair("f", php.Bool(false)), pair("t", php.Bool(true)), pair("n", php.Int(math.MinInt64)), pair("m", php.Int(math.MaxInt64)), pair("x", php.String("0.025"))),
		row(pair("foo", php.Float(2)), pair("bar", php.Float(math.Inf(-1)))),
		row(pair("09", php.String("🧪")), pair("2", php.String("two"))),
		row(pair("k", row(pair("k", php.Bool(true))))),
	}
	for _, s := range []string{"中文😀", "é/abc", "¥<>", "日&", "‖'\x00", "中\u2028行", "中\u2029", "字\"\\a", "字\x7f\x80", "abc\xed\xa0\x80", "\n\t\r\b\f", "abc\x1f", strings.Repeat("a", 64), strings.Repeat("仓", 22)} {
		records = append(records, row(pair(s, php.String(s)), pair("key", php.String(s))))
	}
	for _, count := range []int{7, 8, 9} {
		var pairs []php.Pair
		for i := range count {
			pairs = append(pairs, pair(string(rune('a'+i)), php.String("string")))
		}
		records = append(records, row(pairs...))
	}
	for _, size := range []int{62, 63, 64, 65} {
		// Vary both the 64-byte field threshold and total output (254..257).
		records = append(records, row(
			pair(strings.Repeat("a", 56), php.String(strings.Repeat("x", 59))),
			pair(strings.Repeat("b", 64), php.String(strings.Repeat("y", size)))))
	}
	for i, v := range records {
		for _, flags := range []int64{0, 256, 256 | 64, 256 | 2048, 15 | 256, 16, 32, 128, 512, 1024, 1048576 | 256, 2097152 | 256, 4194304, 4194304 | 512 | 256} {
			in := map[string]php.Value{"rows": v, "flags": php.Int(flags), "depth": php.Int(1)}
			sameExecution(t, p, php.Limits{}, in)
			if flags == 256 {
				checkPlanBudget(t, p, in, true)
				in["depth"] = php.Int(0)
				sameExecution(t, p, php.Limits{}, in)
			}
		}
		if i == 0 {
			list := make([]php.Value, 92)
			for j := range list {
				list[j] = v
			}
			checkPlanBudget(t, p, map[string]php.Value{"rows": php.List(list...), "flags": php.Int(256), "depth": php.Int(2)}, false)
		}
	}
}

func TestJSONRecordStrings(t *testing.T) {
	// Repeated keys and distinct strings with the same first and last
	// bytes must survive collisions, escapes and embedded NULs in order.
	row := `{"axz":"auz","ayz":"avz","a\u0000z":"a\u0000z","az":"a\"z","t":"咖啡","empty":"","id":"002","text":"` + strings.Repeat("x", 65) + `"}`
	raw := "[" + strings.Repeat(row+",", 30) + row + "]"
	vm := php.New()
	for _, assoc := range []bool{false, true} {
		v, e := vm.Call(ctx, "json_decode", php.String(raw), php.Bool(assoc))
		must(t, e)
		got, e := vm.Call(ctx, "json_encode", v, php.Int(256))
		must(t, e)
		if got != php.String(raw) {
			t.Fatalf("assoc=%t: %.200q", assoc, got.String())
		}
	}
}

func TestJSONScalarLists(t *testing.T) {
	var data []php.Value
	for i := range 65 {
		data = append(data, php.Null(), php.Bool(i&1 == 0), php.Int(int64(i)),
			php.Int(10), php.Int(99), php.Int(100), php.Int(math.MinInt64), php.Int(math.MaxInt64))
	}
	data[32] = php.Float(1.5)
	data[191] = php.String("\n")
	data[257] = php.List(php.String("x"), php.Int(45))
	data[400] = php.Float(math.Inf(-1))
	for _, src := range []string{
		`return json_encode($rows);`,
		`return [json_encode($rows,JSON_PARTIAL_OUTPUT_ON_ERROR),json_last_error()];`,
		`$items=$rows;$items[42]=&$items[30];$items[514]=&$items[14];return json_encode($items,JSON_THROW_ON_ERROR);`,
		`class NumberValue implements JsonSerializable{function jsonSerialize():mixed{return 12;}}$items=$rows;$items[7]=new NumberValue;return json_encode($items);`,
	} {
		p, e := php.Compile(src)
		must(t, e)
		input := map[string]php.Value{"rows": php.List(data...)}
		ref := checkPlanBudget(t, p, input, false)
		for _, n := range []int64{1, 2, 20, 21, 22, 31, 32, 33, 191, 192, 255, 256, 257, 511, 512, 513, ref.stats.MemoryCharged - 12} {
			sameExecution(t, p, php.Limits{MaxMemory: n}, input)
		}
	}
}

func TestJSONScalarDecoding(t *testing.T) {
	cases := []string{
		"[0,-0,12,1333,null,false,true,0,1]",
		"[true,false,null,1,2,-3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18]",
		"[1,2,3,4,5,null,6,7,8,9,10, 12,13.2,1e3,3,4,5,6,7,8]",
		"[" + strings.Repeat("null,false,true,-123,0,4,5,", 78) + "-9223372036854775808,9223372036854775808]",
		"[" + strings.Repeat("8,", 520) + "[1,2,3,4,5,6,7,8]]",
	}
	for _, end := range []string{"", "]", "nult]", "true]", "true", "tru]", "nullz]", "-]", "-0]", "-00]", "--2]", "012]", "1.]", "0e]", "9e+2]", "5,]", "2}", "1:2]", ".5]", "999999999999999999]", "1000000000000000000]", "9223372036854775807]", "2,[]]", "2,\x00]", "3,\xff]", "\"bad\\x\"]"} {
		cases = append(cases, "[1,false,null,-17,16,99,0,0,"+end)
	}
	for _, src := range []string{
		`return [json_validate($s),json_last_error()];`,
		`return [json_decode($s,true,512,JSON_BIGINT_AS_STRING),json_last_error()];`,
	} {
		p, err := php.Compile(src)
		must(t, err)
		for _, s := range cases {
			in := map[string]php.Value{"s": php.String(s)}
			checkPlanBudget(t, p, in, len(s) < 100)
			for _, n := range []int{7, 8, 9, 255, 256, 257, 511, 512} {
				sameExecution(t, p, php.Limits{MaxArray: n}, in)
			}
		}
	}
}

// Compare with Go's rune encoding across every scalar, including the
// boundaries between UTF-8 lengths and all UTF-16 surrogate pairs.
func TestJSONEscapedScalars(t *testing.T) {
	vm := php.New()
	for base := rune(0); base <= utf8.MaxRune; base += 4096 {
		var src, want strings.Builder
		put := func(unit rune) {
			const digits = "0123456789aBcDeF"
			src.WriteString(`\u`)
			for shift := 12; shift >= 0; shift -= 4 {
				src.WriteByte(digits[unit>>shift&15])
			}
		}
		src.WriteByte('"')
		for c := base; c < base+4096 && c <= utf8.MaxRune; c++ {
			if !utf8.ValidRune(c) {
				continue
			}
			want.WriteRune(c)
			if c <= 0xffff {
				put(c)
			} else {
				hi, lo := utf16.EncodeRune(c)
				put(hi)
				put(lo)
			}
		}
		src.WriteByte('"')
		in := php.String(src.String())
		got, err := vm.Call(ctx, "json_decode", in)
		if err != nil || got != php.String(want.String()) {
			t.Fatalf("decode block starting at %U: %v", base, err)
		}
		ok, err := vm.Call(ctx, "json_validate", in)
		if err != nil || ok != php.Bool(true) {
			t.Fatalf("validate block starting at %U: %v", base, err)
		}
	}
	// A bad digit following a valid escape reaches the batched reader.
	for i := range 4 {
		for c := range 256 {
			if strings.IndexByte("0123456789abcdefABCDEF", byte(c)) >= 0 {
				continue
			}
			raw := []byte(`"\u0041\u0000"`)
			raw[9+i] = byte(c)
			for _, check := range []struct {
				name string
				want php.Value
			}{{"json_decode", php.Null()}, {"json_validate", php.Bool(false)}} {
				v, err := vm.Call(ctx, check.name, php.String(string(raw)))
				if err != nil || v != check.want {
					t.Fatalf("%s digit %d byte %#x: %v %v", check.name, i, c, v, err)
				}
				code, err := vm.Call(ctx, "json_last_error")
				if err != nil || code != php.Int(4) {
					t.Fatalf("%s digit %d byte %#x: error %v, %v", check.name, i, c, code, err)
				}
			}
		}
	}
}

func TestJSONEscapeRuns(t *testing.T) {
	vm := php.New()
	call := func(name string, s string) php.Value {
		t.Helper()
		v, err := vm.Call(ctx, name, php.String(s))
		must(t, err)
		return v
	}
	for _, n := range []int{31, 32, 33, 63, 64, 65, 127, 128, 129, 255, 256, 257, 4096} {
		encoded := strings.Repeat(`\ud83d\ude00`, n) + strings.Repeat(`\u4e2d`, n) +
			strings.Repeat(`\n\\\"\/`, n) + `\u0000`
		raw := strings.Repeat("😀", n) + strings.Repeat("中", n) + strings.Repeat("\n\\\"/", n) + "\x00"
		full := `"` + encoded + `"`
		if call("json_encode", raw) != php.String(full) || call("json_decode", full) != php.String(raw) || call("json_validate", full) != php.Bool(true) {
			t.Fatalf("escape run %d failed", n)
		}
		// Reach escapedRun and unicodeRun at different block boundaries.
		for suffix, code := range map[string]int64{`\u`: 4, `\uzzzz`: 4, `\ud800`: 10, `\ud83d\u00`: 10, `\udc00`: 10, `\`: 4} {
			s := `"` + encoded + suffix
			for _, fn := range []string{"json_decode", "json_validate"} {
				x := call(fn, s)
				got, err := vm.Call(ctx, "json_last_error")
				if err != nil || got != php.Int(code) || fn == "json_validate" && x != php.Bool(false) || fn == "json_decode" && !x.IsNull() {
					t.Fatalf("%s run %d suffix %q: value %v error %v (%v), want code %d", fn, n, suffix, x, got, err, code)
				}
			}
		}
	}
}

// Spans of ordinary ASCII between escapes can start and end in the same
// decoder block. A literal backslash must not introduce a second escape.
func TestJSONMixedEscapes(t *testing.T) {
	vm := php.New()
	const seq = `\u4e2D\u6587A\ud83D\udce6\\u4e2d\"`
	const text = `中文A📦\u4e2d"`
	for _, n := range []int{1, 31, 63, 64, 65, 1023, 1024, 1025, 4096} {
		plain := strings.Repeat("x", n)
		prefix := `"\u0000\u007f` + plain + strings.Repeat(seq, n)
		want := "\x00\x7f" + plain + strings.Repeat(text, n)
		arg := php.String(prefix + `"`)
		if v, err := vm.Call(ctx, "json_decode", arg); err != nil || v != php.String(want) {
			t.Fatalf("mixed run %d: %.48q %v", n, v.String(), err)
		}
		for tail, code := range map[string]int64{`\u4e2d\u6587x\ud83d\u12`: 10, `\u0000\u00ffX\uzzzz"`: 4, "\\u0000\\u007fY\n": 3} {
			for _, fn := range []string{"json_validate", "json_decode"} {
				if _, err := vm.Call(ctx, fn, php.String(prefix+tail)); err != nil {
					t.Fatal(err)
				}
				v, err := vm.Call(ctx, "json_last_error")
				if err != nil || v != php.Int(code) {
					t.Fatalf("%s suffix %q got %v %v, want %d", fn, tail, v, err, code)
				}
			}
		}
	}
}

func TestJSONStateAndLimits(t *testing.T) {
	vm := php.New()
	for _, reset := range []func() error{vm.Reset, vm.ResetForReuse} {
		_, e := vm.Eval(ctx, `json_decode("{"); json_encode("ok",JSON_THROW_ON_ERROR);`)
		must(t, e)
		v, e := vm.Eval(ctx, "return json_last_error();")
		want(t, v, e, php.Int(4))
		v, e = php.New().Eval(ctx, "return json_last_error();")
		want(t, v, e, php.Int(0))
		_, e = vm.Eval(ctx, `json_encode(INF,JSON_THROW_ON_ERROR);`)
		var j *php.Error
		if !errors.As(e, &j) || j.Code != 7 || j.Kind != "JsonException" || !j.Catchable() {
			t.Fatal(e)
		}
		must(t, reset())
		v, e = vm.Eval(ctx, "return json_last_error_msg();")
		want(t, v, e, php.String("No error"))
	}
	for _, tt := range []struct {
		limits php.Limits
		body   string
	}{
		{php.Limits{MaxArray: 2}, `json_decode('[1,2,3]');`},
		{php.Limits{MaxArray: 2}, `json_decode('{"a":1,"b":2,"c":3}');`},
		{php.Limits{MaxMemory: 1024}, `json_encode($large);`},
		{php.Limits{MaxMemory: 1024}, `json_decode($quoted);`},
		{php.Limits{MaxSteps: 20}, `json_validate($quoted);`},
		{php.Limits{MaxSteps: 20}, `json_decode($quoted);`},
		{php.Limits{MaxSteps: 20}, `json_encode($large);`},
		{php.Limits{}, `json_decode($nested,true,999999);`},
		{php.Limits{}, `json_validate($nested,999999);`},
	} {
		v := php.New(php.WithLimits(tt.limits))
		large := strings.Repeat("中", 8192)
		must(t, v.Set("large", large))
		must(t, v.Set("quoted", "\""+large+"\""))
		must(t, v.Set("nested", strings.Repeat("[", 1025)+strings.Repeat("]", 1025)))
		_, e := v.Eval(ctx, "try{"+tt.body+"}catch(Throwable $e){return 1;}")
		if !errors.Is(e, php.ErrLimit) {
			t.Fatalf("%s: %v", tt.body, e)
		}
	}
}

func TestJSONPrepaidStorage(t *testing.T) {
	vm := php.New()
	for _, tt := range []struct {
		fn, input string
		minimum   int64
	}{
		// Invalid input may fail well before the last byte, but any
		// storage reserved for it still belongs to this execution.
		{"json_encode", "\xff" + strings.Repeat("x", 16383), 16386},
		{"json_decode", "[1," + strings.Repeat("0,", 1022) + "]", 1024*128 + 64},
		{"json_decode", "{" + strings.Repeat(`"k":0,`, 4) + "}", 192 + 5*128},
	} {
		_, err := vm.Call(ctx, tt.fn, php.String(tt.input))
		must(t, err)
		st, err := vm.LastStats()
		must(t, err)
		if st.MemoryCharged < tt.minimum {
			t.Errorf("%s: charged %d, want at least %d", tt.fn, st.MemoryCharged, tt.minimum)
		}
	}
	for _, tt := range []struct {
		fn, input string
		budget    int64
	}{
		{"json_encode", strings.Repeat("a", 1024), 1026},
		{"json_decode", `"` + strings.Repeat(`\u0041`, 2048) + `"`, 2048 + 16},
		{"json_decode", "[0,1,2,3,4,5,6,7]", 8*128 + 64},
	} {
		for _, delta := range []int64{0, -1} {
			v := php.New(php.WithLimits(php.Limits{MaxMemory: tt.budget + delta}))
			_, err := v.Call(ctx, tt.fn, php.String(tt.input))
			if delta == 0 && err != nil || delta < 0 && !errors.Is(err, php.ErrLimit) {
				t.Errorf("%s budget %d: %v", tt.fn, tt.budget+delta, err)
			}
		}
	}
}

func FuzzPHPJSON(f *testing.F) {
	for _, s := range []string{"", `{"k":"a\n\uD83D\uDE00"}`, `[0,-1,1.25,1e+08,-0.0]`, `[true,false,null,[],{}]`, `{"a":1,"b":2,"a":3}`, `{"\u0000x":5}`, `{"\u0000x":1e+}`, "\"\xff\"", "[1,}", "1e999", `{"é":"中😀"}`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 16384 {
			return
		}
		v := php.New()
		c := context.Background()
		// Every valid UTF-8 input must round-trip through a JSON string.
		// Invalid input must either fail or follow the requested policy.
		isUTF8 := utf8.ValidString(s)
		flags := []int64{0, 15, 256, 2304, 256 | 64, 1048576, 2097152}
		for _, flag := range []int64{0, flags[len(s)%len(flags)]} {
			text, e := v.Call(c, "json_encode", php.String(s), php.Int(flag))
			if e != nil {
				t.Fatal(e)
			}
			if !isUTF8 && flag&(1048576|2097152) == 0 {
				code, e := v.Call(c, "json_last_error")
				if text != php.Bool(false) || e != nil || code.Int() != 5 {
					t.Fatalf("invalid UTF-8: %v %v %v", text, code, e)
				}
				continue
			}
			if text.Kind() != php.KindString || !utf8.ValidString(text.String()) {
				t.Fatal("invalid encoded string")
			}
			var decoded string
			if e := json.Unmarshal([]byte(text.String()), &decoded); e != nil || isUTF8 && decoded != s {
				t.Fatalf("round trip flags %d: %.60x %v", flag, s, e)
			}
			got, e := v.Call(c, "json_decode", text)
			if e != nil || got != php.String(decoded) {
				t.Fatalf("decode mismatch flags %d: %.60x %v", flag, s, e)
			}
		}
		valid, e := v.Call(c, "json_validate", php.String(s))
		if e != nil {
			t.Fatal(e)
		}
		value, e := v.Call(c, "json_decode", php.String(s), php.Bool(true))
		if e != nil {
			t.Fatal(e)
		}
		code, e := v.Call(c, "json_last_error")
		if e != nil || valid.Bool() != (code.Int() == 0) {
			t.Fatalf("decode/validate disagree: %v %v %v", valid, code, e)
		}
		if !valid.Bool() {
			return
		}
		if !utf8.ValidString(s) || !json.Valid([]byte(s)) {
			t.Fatalf("unexpected JSON %q", s)
		}
		text, e := v.Call(c, "json_encode", value)
		if e != nil {
			if errors.Is(e, php.ErrorKind("TypeError")) && strings.Contains(e.Error(), "host value too deep") {
				return
			}
			t.Fatal(e)
		}
		if text.Kind() == php.KindBool {
			code, e = v.Call(c, "json_last_error")
			if e != nil || code.Int() != 7 {
				t.Fatalf("encode failed: %v %v", code, e)
			}
		} else if text.Kind() != php.KindString || !json.Valid([]byte(text.String())) {
			t.Fatalf("invalid encoding: %q", text.String())
		}
	})
}

// A four-escape batch may end at a quote or slash whose handling
// changes with the flags. Exercise both sides of the scratch boundaries.
func TestJSONEscapeModes(t *testing.T) {
	vm := php.New()
	for _, flags := range []int64{0, 8, 64, 72} {
		quote, slash := `\"`, `\/`
		if flags&8 != 0 {
			quote = `\u0022`
		}
		if flags&64 != 0 {
			slash = "/"
		}
		for _, n := range []int{1, 2, 3, 4, 5, 7, 8, 15, 31, 126, 127, 128, 129, 255, 256, 257, 513} {
			raw := strings.Repeat("\n", n) + "\"/\b\f\r\t\\\x00"
			want := `"` + strings.Repeat(`\n`, n) + quote + slash + `\b\f\r\t\\\u0000"`
			v, err := vm.Call(ctx, "json_encode", php.String(raw), php.Int(flags))
			must(t, err)
			if v != php.String(want) {
				t.Fatal(flags, n, v)
			}
			for _, op := range []string{"json_decode", "json_validate"} {
				target := php.String(raw)
				if op == "json_validate" {
					target = php.Bool(true)
				}
				res, e := vm.Call(ctx, op, v)
				must(t, e)
				if res != target {
					t.Fatal(op, flags, n, res)
				}
				for _, suffix := range []string{`\z`, `\`, `\u12`, `\ud800`} {
					broken := `"` + strings.Repeat(`\t`, n) + suffix + `"`
					got, e := vm.Call(ctx, op, php.String(broken))
					must(t, e)
					if op == "json_decode" && !got.IsNull() || op == "json_validate" && got != php.Bool(false) {
						t.Fatal(n, suffix, got)
					}
				}
			}
		}
	}
}

func TestJSONWideRecords(t *testing.T) {
	// Replacing a duplicate must leave its slot where it first appeared,
	// including across the inline object table, long keys and cached widths.
	long := strings.Repeat("message", 12)
	var middle strings.Builder
	for i := 0; i < 512; i++ {
		middle.WriteString(`,"f` + strconv.Itoa(i) + `":` + strconv.Itoa(i))
	}
	first := `{"0":1,"01":2,"x":3,"y":4,"z":5,"a":6,"b":7,"c":8,"d":9}`
	head := `[` + first + `,{"` + long + `":`
	tail := `},{"k":3},{"` + strings.Repeat("y", 8192) + `":4}]`
	input := head + "0" + middle.String() + `,"` + long + `":42` + tail
	expected := php.String(head + "42" + middle.String() + tail)
	pad := strings.Repeat(" \r\n\t", 8192)
	for _, opt := range []bool{true, false} {
		for _, assoc := range []bool{false, true} {
			vm := php.New(php.WithOptimizations(opt))
			v, err := vm.Call(ctx, "json_decode", php.String(pad+input+pad), php.Bool(assoc))
			must(t, err)
			encoded, err := vm.Call(ctx, "json_encode", v)
			if err != nil || encoded != expected {
				t.Fatalf("optimized=%t assoc=%t: %.130q, %v", opt, assoc, encoded.String(), err)
			}
		}
	}
}

func TestJSONLimitRecovery(t *testing.T) {
	// A user catch must not suppress resource limits. Once reset, the
	// same VM can decode again without a stale error or nesting counter.
	for _, tc := range []struct {
		limits php.Limits
		body   string
	}{
		{php.Limits{MaxArray: 8}, `json_decode('{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8,"i":9}');`},
		{php.Limits{MaxMemory: 1000}, `json_decode('[{"a":1,"b":2,"c":3,"d":4},{"a":1}]',true);`},
		{php.Limits{}, `$a=[];for($i=0;$i<1024;$i++){$a=[$a];}json_encode($a,0,99999);`},
	} {
		vm := php.New(php.WithLimits(tc.limits))
		_, err := vm.Eval(ctx, `try {`+tc.body+`}catch(Throwable $e){return false;}`)
		if !errors.Is(err, php.ErrLimit) {
			t.Fatalf("%s: %v", tc.body, err)
		}
		must(t, vm.ResetForReuse())
		v, err := vm.Call(ctx, "json_decode", php.String("42"))
		want(t, v, err, php.Int(42))
		v, err = vm.Call(ctx, "json_last_error")
		want(t, v, err, php.Int(0))
	}
}
