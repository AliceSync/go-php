package php_test

import (
	"bytes"
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

const isolatedSource = `
enum Flag:int {case OFF=0;case ON=1;}
function tags($n){for($i=0;$i<$n;++$i)yield $i%2===0?Flag::ON:Flag::OFF;}
function nextID($n){
 static $ticket=0;
 $a=[];for($i=0;$i<$n;++$i)$a[]=($i*11+3)%31;sort($a);
 $s=0;foreach(tags($n) as $flag)$s+=$flag->value;
 return [tenant(),++$ticket,$s,$a[0],Flag::ON];
}`

func TestSharedSealedProgram(t *testing.T) {
	key, e := php.GenerateKey()
	must(t, e)
	defer clear(key)
	p, e := php.Compile(isolatedSource)
	must(t, e)
	label := []byte("worker-fixture/v1")
	box, e := p.Seal(key, label)
	must(t, e)
	p, e = php.OpenProgram(key, box, label)
	must(t, e)
	original, e := p.MarshalBinary()
	must(t, e)
	var wg sync.WaitGroup
	const workers = 48
	start := make(chan struct{})
	results := make(chan php.Value, workers)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			<-start
			vm := php.New()
			if err := vm.Bind("tenant", func() int64 { return id }); err != nil {
				t.Error(err)
				return
			}
			if _, e := vm.Run(ctx, p); e != nil {
				t.Error(e)
				return
			}
			var identity php.Value
			for turn := int64(1); turn <= 128; turn++ {
				n := int64(129) + id + turn
				v, e := vm.Call(ctx, "nextID", php.Int(n))
				if e != nil {
					t.Error(e)
					return
				}
				for i, want := range []int64{id, turn, (n + 1) / 2, 0} {
					got, ok := v.Lookup(php.Int(int64(i)))
					if !ok || got != php.Int(want) {
						t.Errorf("VM %d turn %d field %d got %v", id, turn, i, got)
						return
					}
				}
				enum, _ := v.Lookup(php.Int(4))
				if turn == 1 {
					identity = enum
				} else if identity != enum {
					t.Error("lost per-VM identity")
					return
				}
			}
			results <- identity
			copy, e := p.MarshalBinary()
			if e != nil || !bytes.Equal(copy, original) {
				t.Error("program mutated", e)
			}
		}(int64(worker))
	}
	close(start)
	wg.Wait()
	close(results)
	unique := make(map[php.Value]bool)
	for obj := range results {
		if unique[obj] {
			t.Fatal("shared enum across sessions")
		}
		unique[obj] = true
	}
	if len(unique) != workers {
		t.Fatal("missing worker")
	}
}

//go:noinline
func detachedProgram(t *testing.T, ch chan<- string) *php.Program {
	key, e := php.GenerateKey()
	must(t, e)
	defer clear(key)
	p, e := php.Compile(isolatedSource)
	must(t, e)
	aad := gcSignal(ch, "associated data")
	box, e := p.Seal(key, aad.payload[:])
	must(t, e)
	c := context.WithValue(ctx, gcKey{}, gcSignal(ch, "load context"))
	loaded, e := php.OpenProgramContext(c, key, box, aad.payload[:])
	must(t, e)
	clear(box)
	return loaded
}
func TestLoadContextGC(t *testing.T) {
	ch := make(chan string, 2)
	loaded := detachedProgram(t, ch)
	pending := map[string]bool{"associated data": true, "load context": true}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for len(pending) > 0 {
		runtime.GC()
		select {
		case name := <-ch:
			delete(pending, name)
		case <-timer.C:
			t.Fatal("load retained", pending)
		case <-time.After(10 * time.Millisecond):
		}
	}
	_, e := php.New().Run(ctx, loaded)
	must(t, e)
	runtime.KeepAlive(loaded)
}

func TestOpcodeCancellationDuringRead(t *testing.T) {
	var s bytes.Buffer
	for i := 0; i < 11000; i++ {
		s.WriteString("$v=12;\n")
	}
	p, e := php.Compile(s.String())
	must(t, e)
	raw, e := p.MarshalBinary()
	must(t, e)
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	cc := &checkedContext{Context: c, cancel: cancel}
	if p, e = php.LoadProgramContext(cc, raw); e == nil || p != nil || c.Err() == nil {
		t.Fatalf("missing cancellation, %v", e)
	}
}

func TestSharedStatefulPlans(t *testing.T) {
	p, err := php.Compile(`class Meter {
        public $state=0;
        function add(int $x):int { $this->state+=$x; return $this->state; }
    }
    $meter=new Meter;
    function measureMore($items,$rows) {
        global $meter;
        $total=0;
        foreach($items as $x) $total+=$meter->add($x);
        usort($rows,fn($l,$r)=>($l[0]<=>$r[0])?:($r[1]<=>$l[1]));
        return [$total,$meter->state,$rows[0][1],$rows[31][1]];
    }`)
	must(t, err)
	key, err := php.GenerateKey()
	must(t, err)
	defer clear(key)
	box, err := p.Seal(key, nil)
	must(t, err)
	p, err = php.OpenProgram(key, box, nil)
	must(t, err)
	fields := make([]php.Value, 32)
	for i := range fields {
		fields[i] = php.List(php.String([]string{"beta", "alpha"}[i%2]), php.Int(int64(i)))
	}
	rows := php.List(fields...)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for id := int64(1); id <= 32; id++ {
		wg.Add(1)
		go func(step int64) {
			defer wg.Done()
			vm := php.New()
			if _, err := vm.Run(ctx, p); err != nil {
				t.Error(err)
				return
			}
			ns := make([]php.Value, 65)
			for i := range ns {
				ns[i] = php.Int(step)
			}
			items := php.List(ns...)
			<-start
			for turn := int64(0); turn < 64; turn++ {
				got, err := vm.Call(ctx, "measureMore", items, rows)
				if err != nil {
					t.Error(err)
					return
				}
				for j, want := range []int64{step * (65*65*turn + 65*33), step * 65 * (turn + 1), 31, 0} {
					if x, ok := got.Lookup(php.Int(int64(j))); !ok || x != php.Int(want) {
						t.Errorf("step %d turn %d field %d got %v want %d", step, turn, j, x, want)
						return
					}
				}
			}
		}(id)
	}
	close(start)
	wg.Wait()
	if row, _ := rows.Lookup(php.Int(0)); row != fields[0] {
		t.Fatal("host input modified")
	}
}
