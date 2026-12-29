package php_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestProfileFunctions(t *testing.T) {
	files, err := php.CompileModules(map[string]string{
		"main.php": `require 'tax.php'; $s = 0; for ($i=0; $i<10; $i++) $s += Tax::add($i); return $s;`,
		"tax.php":  `function inc($x){return $x+1;} class Tax {static function add($n){return inc($n);}}`,
	})
	must(t, err)
	p := new(php.Profiler)
	vm := php.New(php.WithModules(files), php.WithProfiler(p), php.WithOptimizations(true))
	x, err := vm.RunFile(ctx, "main.php")
	want(t, x, err, php.Int(55))
	s := p.Snapshot()
	if len(s.Files) != 2 || len(s.Classes) != 1 || len(s.Functions) != 4 || s.Overflow != (php.ProfileStats{}) {
		t.Fatal(s)
	}
	cls := s.Classes[0]
	if cls.Class != "Tax" || cls.File != "tax.php" || cls.Calls != 10 || cls.Resumes != 0 ||
		cls.Total < cls.Self || cls.MemoryCharged <= cls.SelfMemoryCharged {
		t.Fatal(s)
	}
	if s.Files[0].File != "main.php" || s.Files[0].Calls != 1 || s.Files[1].Calls != 21 ||
		s.Files[0].MemoryCharged != s.Files[0].SelfMemoryCharged+s.Files[1].SelfMemoryCharged ||
		s.Files[0].Total != s.Files[0].Self+s.Files[1].Self {
		t.Fatal(s)
	}
	s.Functions[0].Calls = 50
	must(t, vm.ResetForReuse())
	if p.Snapshot().Functions[0].Calls != 1 {
		t.Fatal("snapshot or reset altered history")
	}
	p.Reset()
	if len(p.Snapshot().Files) != 0 {
		t.Fatal("reset failed")
	}
}

func TestProfileLimitsAndReentry(t *testing.T) {
	p := php.NewProfiler(2)
	vm := php.New(php.WithProfiler(p))
	must(t, vm.Register("bridge", func(c *php.Call, _ []php.Value) (php.Value, error) { return c.Call("inner") }))
	v, e := vm.Eval(ctx, `function inner(){return 3;} function outer(){return bridge();} return outer();`)
	want(t, v, e, php.Int(3))
	s := p.Snapshot()
	if s.Overflow.Calls != 1 || len(s.Functions) != 2 || s.Functions[0].Function != "inner" ||
		s.Functions[1].Function != "outer" || s.Functions[1].MemoryCharged <= s.Functions[1].SelfMemoryCharged {
		t.Fatal(s)
	}
	p.Reset()
	_, e = vm.Eval(ctx, `function recursive($n){if ($n===0) throw new Exception; return recursive($n-1);} recursive(7);`)
	if !errors.Is(e, php.ErrorKind("Exception")) {
		t.Fatal(e)
	}
	s = p.Snapshot()
	if len(s.Functions) != 2 || s.Files[0].Calls != 9 || s.Files[0].SelfMemoryCharged != s.Functions[1].MemoryCharged {
		// Lexical ordering places "recursive" before "{main}".
		t.Fatal(s)
	}
	p.Reset()
	_, err := vm.MapInts(ctx, "inner", []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	must(t, err)
	if n := p.Snapshot().Functions[0].Calls; n != 10 {
		t.Fatal(n)
	}
}

func TestProfileDebuggerConcurrent(t *testing.T) {
	prog, err := php.CompileFile("run.php", `function inc($x){return $x+1;} return inc(9);`)
	must(t, err)
	prof := new(php.Profiler)
	var calls atomic.Int64
	debug := php.WithDebugger(php.Debugger{Entry: true, OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
		if e.Depth != 1 || e.Stack[0].File != "run.php" {
			t.Error(e)
		}
		calls.Add(1)
		return php.DebugContinue
	}})
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			vm := php.New(debug, php.WithProfiler(prof))
			for j := 0; j < 30; j++ {
				got, err := vm.Run(ctx, prog)
				if err != nil || got != php.Int(10) {
					t.Error(got, err)
					return
				}
				if err = vm.ResetForReuse(); err != nil {
					t.Error(err)
					return
				}
				_ = prof.Snapshot()
			}
		}()
	}
	wg.Wait()
	s := prof.Snapshot()
	if len(s.Files) != 1 || s.Files[0].Calls != 720 || calls.Load() != 360 {
		t.Fatal(s, calls.Load())
	}
}

const priceSource = `class Price {
 function get($n) {
  $net=$n+1;
  return $net*2;
 }
}
$calc=new Price();
$price=$calc->get(4);
return $price+1;`

func TestDebuggerStepAndOut(t *testing.T) {
	p, err := php.CompileFile("order.php", priceSource)
	must(t, err)
	data, err := p.MarshalBinary()
	must(t, err)
	p, err = php.LoadProgram(data)
	must(t, err)
	var events []php.DebugEvent
	var vm *php.VM
	d := php.Debugger{
		Breakpoints: []php.Breakpoint{{File: "order.php", Line: 4}, {File: "other.php", Line: 7}},
		Watch:       []string{"$net", "n", "price"},
		OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
			if _, err := vm.LastStats(); !errors.Is(err, php.ErrBusy) {
				t.Error("unexpected reentry", err)
			}
			events = append(events, e)
			switch len(events) {
			case 1:
				return php.DebugStep
			case 2:
				return php.DebugOut
			}
			return php.DebugContinue
		},
	}
	opt := php.WithDebugger(d)
	d.Watch[0] = "hidden"
	d.Breakpoints[0].Line = 7
	vm = php.New(opt, php.WithOptimizations(true))
	v, err := vm.Run(ctx, p)
	want(t, v, err, php.Int(11))
	if len(events) != 3 {
		t.Fatal(events)
	}
	a, b, c := events[0], events[1], events[2]
	if !a.Breakpoint || a.Depth != 2 || a.Opcode == "" || a.Stack[0].Class != "Price" || a.Stack[0].Function != "get" ||
		a.Stack[0].Line != 4 || a.Stack[1].Line != 8 || a.Variables[0].Text != "5" || a.Variables[1].Text != "4" ||
		a.Variables[2].Defined || b.PC != a.PC+1 || b.Breakpoint || c.Depth != 1 || c.Stack[0].Function != "{main}" {
		t.Fatal(events)
	}
}

func TestDebuggerNextAndLoop(t *testing.T) {
	var lines []int
	vm := php.New(php.WithDebugger(php.Debugger{Breakpoints: []php.Breakpoint{{Line: 8}},
		OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
			lines = append(lines, e.Stack[0].Line)
			return php.DebugNext
		}}))
	v, err := vm.Eval(ctx, priceSource)
	want(t, v, err, php.Int(11))
	if fmt.Sprint(lines) != "[8 9]" {
		t.Fatal(lines)
	}
	var nums []string
	vm = php.New(php.WithDebugger(php.Debugger{Breakpoints: []php.Breakpoint{{Line: 3}}, Watch: []string{"i"},
		OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
			nums = append(nums, e.Variables[0].Text)
			return php.DebugContinue
		}}), php.WithOptimizations(true))
	v, err = vm.Eval(ctx, `$s=0;
for ($i=0;$i<4;$i++){
 $s+=$i;
}
return $s;`)
	want(t, v, err, php.Int(6))
	if fmt.Sprint(nums) != "[0 1 2 3]" {
		t.Fatal(nums)
	}
}

func TestDebuggerWatchPrivacy(t *testing.T) {
	var event php.DebugEvent
	vm := php.New(php.WithDebugger(php.Debugger{Breakpoints: []php.Breakpoint{{Line: 3}},
		Watch: []string{"obj", "arr", "secret", "missing", "flag", "a", "nil", "f"},
		OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
			event = e
			return php.DebugContinue
		}}))
	must(t, vm.Set("secret", strings.Repeat("PRIVATE", 100)))
	v, err := vm.Eval(ctx, `class Unsafe {function __toString(){throw new Exception;}}
$obj=new Unsafe(); $arr=[1,2,3]; $flag=true; $a=&$flag; $nil=null; $f=1.5;
return 1;`)
	want(t, v, err, php.Int(1))
	must(t, vm.Reset())
	all := event.Variables
	if len(all) != 8 || all[0].Class != "Unsafe" || all[1].Length != 3 || !all[2].Truncated ||
		len(all[2].Text) != 256 || all[2].Length != 700 || all[3].Defined || all[4].Text != "true" ||
		all[5].Text != "true" || !all[6].Defined || all[6].Type != "null" || all[7].Text != "1.5" {
		t.Fatal(all)
	}
	data, err := json.Marshal(event)
	must(t, err)
	if strings.Contains(string(data), "PRIVATE") || strings.Contains(string(data), "secret") {
		t.Fatal(string(data))
	}
}

func TestDebuggerStopAndPanic(t *testing.T) {
	private := errors.New("private failure")
	for _, action := range []php.DebugAction{php.DebugStop, 99, 100} {
		vm := php.New(php.WithDebugger(php.Debugger{Breakpoints: []php.Breakpoint{{Line: 3}},
			OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
				if action == 99 {
					panic(private)
				}
				return action
			}}))
		_, err := vm.Eval(ctx, `$done=0;
try {
 $done=1;
} catch (Throwable $e){$done=2;} finally {$done=3;}`)
		done, _ := vm.Get("done")
		if !errors.Is(err, php.ErrAborted) || done != php.Int(0) || strings.Contains(err.Error(), "private failure") ||
			(action == 99 && !errors.Is(err, private)) || (action == php.DebugStop && !errors.Is(err, php.ErrDebugStop)) {
			t.Fatal(done, err)
		}
		v, err := vm.Eval(ctx, `return 3;`)
		want(t, v, err, php.Int(3))
	}
}

func TestDebuggerBudgetAndContext(t *testing.T) {
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	vm := php.New(php.WithDebugger(php.Debugger{Entry: true, OnPause: func(received context.Context, e php.DebugEvent) php.DebugAction {
		cancel()
		if received.Err() == nil {
			t.Error("missing context")
		}
		return php.DebugContinue
	}}))
	_, err := vm.Eval(c, `return 1;`)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	vm = php.New(php.WithLimits(php.Limits{MaxMemory: 2048}), php.WithDebugger(php.Debugger{Entry: true,
		OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction { return php.DebugStep }}))
	_, err = vm.Eval(ctx, `for($i=0;$i<1000;$i++){}`)
	if !errors.Is(err, php.ErrLimit) {
		t.Fatal(err)
	}
}

func TestDebuggerGenerator(t *testing.T) {
	var events []php.DebugEvent
	p := new(php.Profiler)
	vm := php.New(php.WithProfiler(p), php.WithDebugger(php.Debugger{Breakpoints: []php.Breakpoint{{Line: 3}, {Line: 5}},
		OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
			events = append(events, e)
			return php.DebugContinue
		}}))
	g, err := vm.Eval(ctx, `function child(){
 try {
  yield 7;
 } catch (HostError $e) {
  yield 8;
 }
}
function parentGen(){yield from child();}
return parentGen();`)
	must(t, err)
	_, v, ok, err := vm.Next(ctx, g)
	want(t, v, err, php.Int(7))
	if !ok {
		t.Fatal("ended early")
	}
	_, v, ok, err = vm.ThrowInto(ctx, g, errors.New("resume"))
	want(t, v, err, php.Int(8))
	if !ok {
		t.Fatal("ended early")
	}
	must(t, vm.CloseGenerator(ctx, g))
	if len(events) != 2 || events[0].Depth != 2 || events[1].Depth != 2 || events[1].Stack[1].Function != "parentGen" {
		t.Fatal(events)
	}
	s := p.Snapshot()
	if len(s.Files) != 1 || s.Files[0].Calls != 3 || s.Files[0].Resumes != 6 {
		t.Fatal(s)
	}
}

func TestDebuggerScopeAndBoundaries(t *testing.T) {
	files, err := php.CompileModules(map[string]string{
		"run.php":   `$token="hidden";function work(){$param=128; return require "child.php";} return work();`,
		"child.php": `return 12;`,
	})
	must(t, err)
	var hit int
	contact := php.Debugger{Breakpoints: []php.Breakpoint{{File: "child.php", Line: 1}}, Watch: []string{"param", "token"}, OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
		hit++
		if e.Variables[0].Text != "128" || e.Variables[1].Defined || e.Depth != 3 {
			t.Error(e)
		}
		return php.DebugContinue
	}}
	vm := php.New(php.WithModules(files), php.WithDebugger(contact))
	x, e := vm.RunFile(ctx, "run.php")
	want(t, x, e, php.Int(12))
	if hit != 1 {
		t.Fatal(hit)
	}
	var deepest php.DebugEvent
	vm = php.New(php.WithDebugger(php.Debugger{
		Breakpoints: []php.Breakpoint{{Line: 2}}, Watch: make([]string, 70),
		OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
			if deepest.Depth < e.Depth {
				deepest = e
			}
			return php.DebugContinue
		}}))
	x, e = vm.Eval(ctx, `function down($n){
if ($n>0) return down($n-1);
return 1;
}
return down(40);`)
	want(t, x, e, php.Int(1))
	if len(deepest.Stack) != 32 || deepest.Depth != 42 || len(deepest.Variables) != 64 {
		t.Fatal(deepest.Depth)
	}
}

func TestDebuggerDuringCallback(t *testing.T) {
	var active *php.Call
	var vm *php.VM
	hit := false
	vm = php.New(php.WithDebugger(php.Debugger{Breakpoints: []php.Breakpoint{{Line: 2}}, OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
		hit = true
		if active.Context() != nil {
			t.Fatal("reentered outer callback while paused")
		}
		must(t, vm.InjectError(errors.New("offline")))
		return php.DebugContinue
	}}))
	must(t, vm.Register("bridge", func(c *php.Call, _ []php.Value) (php.Value, error) {
		active = c
		v, err := c.Call("nested")
		if c.Context() == nil {
			t.Fatal("outer callback not restored")
		}
		return v, err
	}))
	v, e := vm.Eval(ctx, `function nested(){ try{
 return 1;
} catch (HostError $e) {return 2;}}
return bridge();`)
	want(t, v, e, php.Int(2))
	if !hit {
		t.Fatal("missing breakpoint")
	}
}

func ExampleWithDebugger() {
	p, err := php.CompileFile("price.php", `function price($units){
    $total = $units * 25;
    return $total;
}
return price(4);`)
	if err != nil {
		panic(err)
	}
	prof := php.NewProfiler(256)
	vm := php.New(php.WithProfiler(prof), php.WithDebugger(php.Debugger{
		Breakpoints: []php.Breakpoint{{File: "price.php", Line: 3}},
		Watch:       []string{"total"},
		OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
			top := e.Stack[0]
			fmt.Println(top.File, top.Line, top.Function, e.Variables[0].Text)
			return php.DebugContinue
		},
	}))
	v, err := vm.Run(context.Background(), p)
	if err != nil {
		panic(err)
	}
	fmt.Println(v.Int(), prof.Snapshot().Files[0].Calls)
	// Output:
	// price.php 3 price 100
	// 100 2
}
