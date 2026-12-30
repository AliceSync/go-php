package php

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
)

const imageFixture = `<?php
declare(strict_types=1);
namespace Tool;
trait Extra { public function countIt(): int {return 3;} }
interface Cost {public function value():int;}
enum Region:int{case EU=7; case ASIA=13;}
final class Order implements Cost {
 use Extra;
 public static int $calls=0;
 public const BASE=11;
 public function __construct(private readonly int $n){}
 public function value():int{self::$calls++;return $this->n+self::BASE+$this->countIt();}
}
function totals(int $x=3, int ...$rest): \Generator {
 yield from $rest;
 try {yield "item" => (new Order($x))->value();}
 finally {echo "released";}
 return 9;
}
if(true){function inner($a,$b,$c,$d,$e,$f,$g,$h,$i,$j){return $j+$a;}}
$x=1;$y=2;$z=4;
$cb=fn($v)=>$x+$z+$y+$v;
$f=function($v)use(&$x,$cb){$x++;return $cb($v);};
$a=[7,5,2];
foreach($a as &$i){$i+=1;} unset($i);
sort($a);
$g=totals(4,Region::EU->value,Region::ASIA->value);
$s=0;foreach($g as $k=>$v){$s+=$v;}
try {throw new \Exception("test");} catch(\Throwable $t){$s+=2;}
return [$s,$x,$f(1),$x,$g->getReturn(),Order::$calls,$a,inner(j:10,i:9,h:8,g:7,f:6,e:5,d:4,c:3,b:2,a:1),__FILE__]
 ===[40,1,8,2,9,1,[3,6,8],11,'src/biz.php'];`

func TestOpcodeRoundTrip(t *testing.T) {
	var original []byte
	for i := 0; i < 12; i++ {
		p, e := CompileFile("src/biz.php", imageFixture)
		if e != nil {
			t.Fatal(e)
		}
		b, e := p.MarshalBinary()
		if e != nil {
			t.Fatal(e)
		}
		if i > 0 && !bytes.Equal(original, b) {
			t.Fatal("unstable encoding")
		}
		original = b
	}
	p, e := LoadProgramContext(context.Background(), original)
	if e != nil {
		t.Fatal(e)
	}
	b, e := p.MarshalBinary()
	if e != nil || !bytes.Equal(b, original) {
		t.Fatal("round trip", e)
	}
	clear(original)
	var output bytes.Buffer
	v, e := New(WithOutput(&output)).Run(nil, p)
	if e != nil || v != Bool(true) || output.String() != "released" {
		t.Fatal(v, e, output.String())
	}
	if _, e = LoadModules(b); !errors.Is(e, ErrOpcode) {
		t.Fatal(e)
	}
	for _, name := range []string{"testdata/workloads.php", "testdata/extended.php"} {
		src, e := os.ReadFile(name)
		if e != nil {
			t.Fatal(e)
		}
		before, e := CompileFile(name, string(src))
		if e != nil {
			t.Fatal(e)
		}
		b, e := before.MarshalBinary()
		if e != nil {
			t.Fatal(e)
		}
		after, e := LoadProgram(b)
		if e != nil {
			t.Fatal(e)
		}
		var a1, a2 bytes.Buffer
		if before.Disassemble(&a1) != nil || after.Disassemble(&a2) != nil || !bytes.Equal(a1.Bytes(), a2.Bytes()) {
			t.Fatal("different disassembly for", name)
		}
	}
}
func TestOpcodeModules(t *testing.T) {
	src := map[string]string{"dir/main.php": `$n=1;require './lib.php'; $ok=require_one './lib.php'; return $ok && $n===5 && go_add($n,2)===7;`, "dir/lib.php": `$n+=4;`}
	m, e := CompileModules(src)
	if e != nil {
		t.Fatal(e)
	}
	b, e := m.MarshalBinary()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = LoadProgram(b); !errors.Is(e, ErrOpcode) {
		t.Fatal(e)
	}
	got, e := LoadModules(b)
	if e != nil {
		t.Fatal(e)
	}
	clear(b)
	var out bytes.Buffer
	if e = got.Disassemble(&out); e != nil || strings.Index(out.String(), "dir/lib.php") >= strings.Index(out.String(), "dir/main.php") {
		t.Fatal("module listing", e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 48; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			vm := New(WithModules(got))
			if e := vm.Bind("go_add", func(a, b int64) int64 { return a + b }); e != nil {
				t.Error(e)
				return
			}
			v, e := vm.RunFile(nil, "dir/main.php")
			if e != nil || v != Bool(true) {
				t.Error(v, e)
			}
			if _, e := got.MarshalBinary(); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
}

func TestOpcodeGuards(t *testing.T) {
	if len(operandShape) != len(mnemonics) {
		t.Fatal("schema missing")
	}
	for i, s := range operandShape {
		if len(s) != 3 {
			t.Fatal("schema", i)
		}
	}
	for _, p := range []*Program{nil, {}} {
		if _, e := p.MarshalBinary(); !errors.Is(e, ErrOpcode) {
			t.Fatal(e)
		}
		if p.Disassemble(io.Discard) == nil {
			t.Fatal("nil program")
		}
	}
	p, e := Compile(`$a=2;return $a*3;`)
	if e != nil {
		t.Fatal(e)
	}
	b, e := p.MarshalBinary()
	if e != nil {
		t.Fatal(e)
	}
	reject := func(b []byte) {
		t.Helper()
		if v, e := LoadProgram(b); v != nil || !errors.Is(e, ErrOpcode) {
			t.Fatal("accepted malformed image", v, e)
		}
	}
	for i := range b {
		reject(b[:i])
		copyB := bytes.Clone(b)
		copyB[i] ^= 1
		reject(copyB)
	}
	reject(append(b, 0))
	version := bytes.Clone(b)
	version[5]++
	if _, e = LoadProgram(version); !errors.Is(e, ErrOpcodeVersion) {
		t.Fatal(e)
	}
	c, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = LoadProgramContext(c, b); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = LoadModulesContext(c, b); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	// Correctly checksummed but structurally impossible programs.
	reject(checkedPayload([]byte{0xfe, 0xff, 0xff, 0xff, 0x0f}))
	reject(checkedPayload(append(bytes.Clone(b[imageHeader:len(b)-imageTrailer]), 0)))
	for _, bad := range []instruction{
		{op: opReturn, a: p.main.vars["a"], line: 1},
		{op: opPrepareUnpack, a: p.main.vars["a"], line: 1},
		{op: opPrepareUnpack, a: -1, line: 1},
		{op: opPrepareUnpack, a: p.main.size, line: 1},
		{op: opPrepareUnpack, a: 1, b: 1, line: 1},
		{op: opPrepareUnpack, a: 1, c: 1, line: 1},
		{op: opJump, a: 991, line: 1}, {op: opJump, a: -1, line: 1},
		{op: opLoad, a: 0, b: 2, line: 1}, {op: opReturn, a: 44, line: 1},
		{op: opIncSlot, a: 0, b: 0, line: 1}, {op: opYield, a: 1, b: -1, c: -1, line: 1},
		{op: opTry, line: 1, aux: &tryBlock{body: span{0, 9}}},
		{op: opUnary, a: 1, b: 1, aux: "??", line: 1},
		{op: opCall, line: 1, a: 1, aux: &callSite{op: "none", target: -1, dynamic: -1}},
		{op: opReadPlace, line: 1, a: 1, aux: &place{base: p.main.size + 1}},
	} {
		p.main.code = []instruction{bad}
		image, e := p.MarshalBinary()
		if e != nil {
			t.Fatal(e)
		}
		reject(image)
	}
}
func checkedPayload(src []byte) []byte {
	b := make([]byte, imageHeader, imageHeader+len(src)+imageTrailer)
	copy(b, imageMagic)
	binary.BigEndian.PutUint16(b[4:], OpcodeVersion)
	b[6] = kindProgram
	binary.BigEndian.PutUint32(b[8:], uint32(len(src)))
	b = append(b, src...)
	h := sha256.Sum256(b)
	return append(b, h[:]...)
}

func TestOpcodeRequiredTypes(t *testing.T) {
	for _, src := range []string{
		`class Box{public A&B $x;}`,
		`class Box{public const (A&B)|null X=null;}`,
		`function f(A&B $x){}`,
		`function f():(A&B)|C{}`,
		`$f=fn(A&B $x)=>$x;`,
	} {
		p, err := Compile(src)
		if err != nil {
			t.Fatal(err)
		}
		b, err := p.MarshalBinary()
		if err != nil || b[7] != imageIntersections {
			t.Fatalf("%s missing feature: %v", src, err)
		}
		if _, err = LoadProgram(b); err != nil {
			t.Fatal(err)
		}
		unmarked := checkedPayload(b[imageHeader : len(b)-imageTrailer])
		if _, err = LoadProgram(unmarked); !errors.Is(err, ErrOpcode) {
			t.Fatalf("missing feature accepted: %v", err)
		}
		b[7] = 0x80
		if _, err = LoadProgram(b); !errors.Is(err, ErrOpcodeVersion) {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"", "(A&B)", "(A)|B", "A&B|C", "(A&int)|B", "A&(B&C)", "A&", "&B", "A&&B", "A&\\B", "(A&B)|"} {
		p, err := Compile(`function f():Z{}`)
		if err != nil {
			t.Fatal(err)
		}
		if bad != "" {
			p.funcs[0].ret = bad
		}
		b, err := p.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		if bad == "" {
			b[7] = imageIntersections
			sum := sha256.Sum256(b[:len(b)-imageTrailer])
			copy(b[len(b)-imageTrailer:], sum[:])
		}
		if _, err = LoadProgram(b); !errors.Is(err, ErrOpcode) {
			t.Errorf("bad marker or type %q: %v", bad, err)
		}
	}
}

func FuzzOpcode(f *testing.F) {
	for _, src := range []string{imageFixture, builtinBenchSource, `function lines($xs){$a=[];foreach($xs as $x)$a[]=sprintf("%s",trim($x));return implode($a);}`, `return 1;`, `for($i=0;$i<19;$i++)$a[]=$i;sort($a);`, `function g(){yield 3;}foreach(g() as $v)echo $v;`, `function g(){yield 1;} function f(...$x){return $x;} return f(...g(),...g());`} {
		p, e := Compile(src)
		if e != nil {
			f.Fatal(e)
		}
		b, e := p.MarshalBinary()
		if e != nil {
			f.Fatal(e)
		}
		f.Add(b[imageHeader : len(b)-imageTrailer])
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 65536 {
			return
		}
		// Exercise the structural parser directly, including valid checksums.
		// Only format failures are expected, not Go bounds/type panics.
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(formatFailure); !ok {
					panic(r)
				}
			}
		}()
		d := imageReader{buf: body}
		p := d.program(false)
		if len(d.buf) != 0 {
			return
		}
		data, e := p.MarshalBinary()
		if e != nil {
			t.Fatal(e)
		}
		if _, e = LoadProgram(data); e != nil {
			t.Fatal("roundtrip", e)
		}
	})
}

// Pin a small released v1 byte stream in text and a hash for the larger
// image, so writer and reader drift cannot cancel each other in tests.
func TestOpcodeVersion1Fixture(t *testing.T) {
	const small = "4750484f00010100000000451c61726974686d657469632e7068700c7b6d61696e7d0002000a000000000c000200000002060002040000020e0b02020004000208000002040d0206020831020600000000bb276fa6f0610094b154954244dbe7fd4e1a517b21c56db8d80e5f3f8eafa1e5"
	const fullHash = "f94c9284e7058e57f120b2c57ba96718d23e56e8997db96d7456f54bd693d54e"
	p, e := CompileFile("arithmetic.php", `return (3+7)*2;`)
	if e != nil {
		t.Fatal(e)
	}
	data, e := p.MarshalBinary()
	if e != nil {
		t.Fatal(e)
	}
	if got := hex.EncodeToString(data); got != small {
		t.Errorf("small=%s", got)
	}
	p, e = CompileFile("src/biz.php", imageFixture)
	if e != nil {
		t.Fatal(e)
	}
	data, e = p.MarshalBinary()
	if e != nil {
		t.Fatal(e)
	}
	hash := sha256.Sum256(data)
	if got := hex.EncodeToString(hash[:]); got != fullHash {
		t.Errorf("fullHash=%s", got)
	}
	sample, e := hex.DecodeString(small)
	if e != nil {
		t.Fatal(e)
	}
	saved, e := LoadProgram(sample)
	if e != nil {
		t.Fatal(e)
	}
	got, e := New().Run(nil, saved)
	if e != nil || got != Int(20) {
		t.Fatal(got, e)
	}
}
