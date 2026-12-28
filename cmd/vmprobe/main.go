// Command vmprobe measures a fixed number of checked operations, including
// runtime allocation, GC and latency statistics. It uses only the public
// embedding API and can also be run against the previous implementation.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"

	php "github.com/AliceSync/go-php"
)

var ctx = context.Background()

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func verify(v php.Value, err error, n int64) {
	check(err)
	if v != php.Int(n) {
		panic(fmt.Sprintf("unexpected PHP result %v, want %d", v, n))
	}
}
func workload(name string) func() func() {
	var src string
	switch name {
	case "rules", "bound":
		src = `$a=[];foreach ($xs as $x) { $a[]=score($x); } sort($a);return $a[0]+$a[63];`
	case "fresh":
		src = `class Record {function __construct(public int $n){}function value():int{return $this->n*7;}}
 $a=new Record(6);return $a->value();`
	case "cycles":
		src = `class Node{public $link;public $cb;public $data;}
 function run_cycle(){
   $x=new Node();$x->link=$x;$x->cb=fn()=>$x;
   $x->data=[1,2,3,4,5,6,7,8];$x->data[]=&$x->data;
   return count($x->data);
 }`
	default:
		panic("unknown workload")
	}
	p, e := php.Compile(src)
	check(e)
	data := make([]php.Value, 64)
	for i := range data {
		data[i] = php.Int(int64((i*47 + 7) % 64))
	}
	input := php.List(data...)
	return func() func() {
		vm := php.New()
		switch name {
		case "rules", "bound":
			check(vm.Set("xs", input))
			if name == "bound" {
				check(vm.Bind("score", func(x int64) int64 { return x*21 + 1 }))
			} else {
				check(vm.Register("score", func(_ *php.Call, a []php.Value) (php.Value, error) { return php.Int(a[0].Int()*21 + 1), nil }))
			}
			return func() { v, err := vm.Run(ctx, p); verify(v, err, 1325) }
		case "cycles":
			_, err := vm.Run(ctx, p)
			check(err)
			return func() { v, err := vm.Call(ctx, "run_cycle"); verify(v, err, 9) }
		default:
			return func() { v, err := php.New().Run(ctx, p); verify(v, err, 42) }
		}
	}
}
func main() {
	name := flag.String("workload", "rules", "rules | bound | fresh | cycles")
	workers := flag.Int("workers", runtime.GOMAXPROCS(0), "independent workers")
	n := flag.Int("n", 100000, "total checked operations per round")
	rounds := flag.Int("rounds", 3, "rounds with the same workers")
	flag.Parse()
	if *workers <= 0 || *workers > 1024 || *n < *workers || *n > 10000000 || *rounds <= 0 {
		panic("invalid size")
	}
	makeWorker := workload(*name)
	latency := make([]int64, *n)
	var ready, done, exit sync.WaitGroup
	ready.Add(*workers)
	exit.Add(*workers)
	starts := make([]chan struct{}, *workers)
	for w := 0; w < *workers; w++ {
		starts[w] = make(chan struct{})
		go func(start chan struct{}, samples []int64) {
			defer exit.Done()
			run := makeWorker()
			for i := 0; i < 256; i++ {
				run()
			}
			ready.Done()
			for range start {
				for j := range samples {
					begin := time.Now()
					run()
					samples[j] = time.Since(begin).Nanoseconds()
				}
				done.Done()
			}
			runtime.KeepAlive(run)
		}(starts[w], latency[w*(*n)/(*workers):(w+1)*(*n)/(*workers)])
	}
	ready.Wait()
	gogc := os.Getenv("GOGC")
	if gogc == "" {
		gogc = "100"
	}
	fmt.Println("workload,procs,workers,gogc,round,n,ops_s,p50_ns,p95_ns,p99_ns,bytes_op,allocs_op,auto_gc,pause_us,live_bytes,live_delta,live_objects,object_delta,goroutines")
	var initial runtime.MemStats
	for round := 1; round <= *rounds; round++ {
		var before, after, live runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		if round == 1 {
			initial = before
		}
		done.Add(*workers)
		begin := time.Now()
		for i := 0; i < *workers; i++ {
			starts[i] <- struct{}{}
		}
		done.Wait()
		elapsed := time.Since(begin)
		runtime.ReadMemStats(&after)
		runtime.GC()
		runtime.ReadMemStats(&live)
		slices.Sort(latency)
		pct := func(p int) int64 { return latency[(*n*p+99)/100-1] }
		fmt.Printf("%s,%d,%d,%s,%d,%d,%.0f,%d,%d,%d,%.1f,%.3f,%d,%.1f,%d,%d,%d,%d,%d\n",
			*name, runtime.GOMAXPROCS(0), *workers, gogc, round, *n, float64(*n)/elapsed.Seconds(), pct(50), pct(95), pct(99),
			float64(after.TotalAlloc-before.TotalAlloc)/float64(*n), float64(after.Mallocs-before.Mallocs)/float64(*n),
			after.NumGC-before.NumGC, float64(after.PauseTotalNs-before.PauseTotalNs)/1000,
			live.HeapAlloc, int64(live.HeapAlloc)-int64(initial.HeapAlloc), live.HeapObjects, int64(live.HeapObjects)-int64(initial.HeapObjects), runtime.NumGoroutine())
	}
	for _, start := range starts {
		close(start)
	}
	exit.Wait()
	runtime.KeepAlive(latency)
}
