package pool_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

// Compile once, reload the image and share it. Per-request state includes
// globals, static locals, a generator, autoload, JSON errors and references.
const builtinRequest = `
function visits() {static $n=0;return ++$n;}
class Batch implements IteratorAggregate,Countable {
    function __construct(private int $id) {}
    function count(): int {return 2;}
    function getIterator(): Traversable {yield 'x'=>$this->id;yield 'y'=>2;}
}
if (visits()!==1 || isset($prior) || json_last_error()!==JSON_ERROR_NONE || spl_autoload_functions()!==[]) {
    throw new LogicException('session state');
}
$id=$input;
$prior=$id;
spl_autoload_register(static function($name)use($id){return $id;});
if ($id<0) {
    try {return number_format(1,10000000);}
    catch (Throwable $ignore) {return -1;}
}
$b=new Batch($id);
if (!is_iterable($b) || count($b)!==2) throw new LogicException('protocol');
$values=iterator_to_array($b);
$x=$id;
$ref=[&$x];
array_map(static function(&$v){return ++$v;},$ref);
if ($x!==$id+1 || array_keys($values)!==['x','y']) throw new LogicException('reference');
$fees=array_map(static fn($v)=>3*$v+1,$values);
if ($id%11===0) {
    json_decode('{');
    try { intdiv(1,0); } catch (DivisionByZeroError $e) {}
}
return array_sum($fees);
`

func builtinProgram(tb testing.TB) *php.Program {
	tb.Helper()
	p, e := php.Compile(builtinRequest)
	if e != nil {
		tb.Fatal(e)
	}
	b, e := p.MarshalBinary()
	if e != nil {
		tb.Fatal(e)
	}
	p, e = php.LoadProgram(b)
	if e != nil {
		tb.Fatal(e)
	}
	return p
}

func builtinPool(tb testing.TB, slots, waiting int) *pool.Pool {
	tb.Helper()
	return newBuiltinPool(tb, builtinProgram(tb), slots, waiting)
}

func newBuiltinPool(tb testing.TB, p *php.Program, slots, waiting int) *pool.Pool {
	tb.Helper()
	workers, e := pool.New(pool.Config{Size: slots, MaxWaiting: waiting, Program: p, Limits: php.Limits{MaxSteps: 4096, MaxDepth: 16, MaxMemory: 128 << 10}})
	if e != nil {
		tb.Fatal(e)
	}
	return workers
}

func builtinRun(workers *pool.Pool, id int64) error {
	var result php.Value
	report, err := workers.Run(context.Background(), php.Int(id), func(v php.Value) error { result = v; return nil })
	if id < 0 {
		if !errors.Is(err, php.ErrLimit) || !errors.Is(report.LastError, php.ErrLimit) {
			return fmt.Errorf("hard stop: %v, %v", err, report.LastError)
		}
		return nil
	}
	if err != nil || result != php.Int(id*3+8) || (report.LastError != nil) != (id%11 == 0) || report.LastError != nil && report.LastError.Kind != "DivisionByZeroError" {
		return fmt.Errorf("request %d: result=%v err=%v report=%+v", id, result, err, report)
	}
	return nil
}

func exerciseBuiltinPool(t *testing.T, workers *pool.Pool, base, clients, cycles int) {
	t.Helper()
	var wg sync.WaitGroup
	for client := 0; client < clients; client++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < cycles; i++ {
				id := base + client*cycles + i
				if id%127 == 0 {
					id = -1
				}
				if err := builtinRun(workers, int64(id)); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	// A failed slot is rebuilt only on next use. Once all workers have
	// returned, cycle the FIFO with a clean probe for every slot before
	// comparing exact counts. Include those probes in Completed.
	size := workers.Stats().Size
	for i := 0; i < size; i++ {
		if err := builtinRun(workers, int64(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	n := base + clients*cycles
	probes := n / (clients * cycles) * size
	failed := uint64((n + 126) / 127)
	if st := workers.Stats(); st.Failed != failed || st.Rebuilt != failed || st.Idle != st.Size || st.Waiting != 0 || st.Completed != uint64(n+probes)-failed || st.Canceled+st.Rejected != 0 {
		t.Fatalf("requests=%d stats=%+v", n, st)
	}
}

func TestBuiltinPoolIsolation(t *testing.T) {
	const clients, cycles = 8, 96
	for _, slots := range []int{1, 4} {
		workers := builtinPool(t, slots, clients)
		for batch := 0; batch < 3; batch++ {
			exerciseBuiltinPool(t, workers, batch*clients*cycles, clients, cycles)
			runtime.GC()
		}
	}
}

func BenchmarkBuiltinPool(b *testing.B) {
	slots := min(runtime.GOMAXPROCS(0), 64)
	workers := builtinPool(b, slots, runtime.GOMAXPROCS(0))
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		var id int64
		for pb.Next() {
			id++
			if err := builtinRun(workers, id); err != nil {
				b.Error(err)
				return
			}
		}
	})
	b.StopTimer()
	st := workers.Stats()
	if st.Idle != slots || st.Completed != uint64(b.N) || st.Failed+st.Canceled+st.Rejected+st.Rebuilt != 0 {
		b.Fatal(st)
	}
}

// Control for queue contention and VM migration. Every worker gets its
// own one-slot pool but all pools use exactly the same immutable Program.
// This is a throughput ceiling, not a substitute for shared admission.
func BenchmarkBuiltinPoolLocal(b *testing.B) {
	n := runtime.GOMAXPROCS(0)
	p := builtinProgram(b)
	group := make([]*pool.Pool, n)
	for i := range group {
		group[i] = newBuiltinPool(b, p, 1, 0)
	}
	var index atomic.Int64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		own := group[index.Add(1)-1]
		var id int64
		for pb.Next() {
			id++
			if err := builtinRun(own, id); err != nil {
				b.Error(err)
				return
			}
		}
	})
	b.StopTimer()
	var completed uint64
	for _, own := range group {
		st := own.Stats()
		if st.Idle != 1 || st.Failed+st.Canceled+st.Rejected+st.Rebuilt != 0 {
			b.Fatal(st)
		}
		completed += st.Completed
	}
	if completed != uint64(b.N) {
		b.Fatal(completed, b.N)
	}
}
