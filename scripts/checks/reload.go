//go:build ignore

// Run from the repository root: go run scripts/checks/reload.go
// An in-memory publication drill using only the public embedding API.
// All generated keys are ephemeral. The service never receives PHP text.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	php "github.com/AliceSync/go-php"
)

type release struct {
	version uint64
	modules *php.Modules
}
type service struct{ current atomic.Pointer[release] }

var (
	errStale = errors.New("release is not newer")
	errProbe = errors.New("release failed the smoke test")
)

func label(v uint64) []byte {
	return []byte("pricing/demo/production/" + strconv.FormatUint(v, 10))
}

// Only this fixed sample runs on the simulated build side. The changing
// number is generated here, never supplied as PHP by an external client.
func build(key []byte, version, price uint64) ([]byte, error) {
	code, err := php.CompileModules(map[string]string{
		"entry.php": `require_once 'rates.php'; require_once './rates.php';
            return quote(request_id());`,
		"rates.php": fmt.Sprintf(`function quote(int $n):int{
            static $visits=0;
            if(++$visits!==1) throw new Exception('VM state escaped');
            return $n*100000+%d;
        }`, price),
	})
	if err != nil {
		return nil, err
	}
	return code.Seal(key, label(version))
}

// Capture one snapshot per request. New VMs get limits and a narrow
// context-aware callback, never access to the key or to the publisher.
func (s *service) serve(ctx context.Context, id func(context.Context) (int64, error)) (int64, error) {
	r := s.current.Load()
	if r == nil {
		return 0, errors.New("no active release")
	}
	return r.serve(ctx, id)
}
func (r *release) serve(ctx context.Context, id func(context.Context) (int64, error)) (int64, error) {
	vm := php.New(php.WithModules(r.modules), php.WithLimits(php.Limits{
		MaxSteps: 5000, MaxDepth: 16, MaxMemory: 1 << 20, MaxArray: 128, MaxOutput: 1024, Timeout: 5 * time.Second,
	}))
	if err := vm.Bind("request_id", id); err != nil {
		return 0, err
	}
	v, err := vm.RunFile(ctx, "entry.php")
	if err != nil {
		return 0, err
	}
	if v.Kind() != php.KindInt {
		return 0, errors.New("bad result type")
	}
	return v.Int(), nil
}

// Version and expected behavior come from trusted deployment policy.
// This process-local comparison must be backed by a durable minimum
// version across restarts in a real deployment.
func (s *service) install(ctx context.Context, version uint64, key, box []byte) error {
	if old := s.current.Load(); old != nil && version <= old.version {
		return errStale
	}
	modules, err := php.OpenModulesContext(ctx, key, box, label(version))
	if err != nil {
		return err
	}
	next := &release{version, modules}
	value, err := next.serve(ctx, func(context.Context) (int64, error) { return 0, nil })
	if err != nil {
		return err
	}
	if value != int64(version) {
		return errProbe
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		old := s.current.Load()
		if old != nil && version <= old.version {
			return errStale
		}
		if s.current.CompareAndSwap(old, next) {
			return nil
		}
	}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func expect(got, want error) {
	if !errors.Is(got, want) {
		panic(fmt.Errorf("expected %v, got %v", want, got))
	}
}

func publish(ctx context.Context, s *service, version uint64) {
	key, err := php.GenerateKey()
	must(err)
	defer clear(key)
	before := s.current.Load()
	box, err := build(key, version, version)
	must(err)
	defer clear(box)
	// Wrong AAD, corrupted envelope, cancelled preparation and a valid
	// bundle with incorrect behavior must all preserve the current pointer.
	expect(s.install(ctx, version+1, key, box), php.ErrAuthentication)
	box[len(box)-1] ^= 1
	expect(s.install(ctx, version, key, box), php.ErrAuthentication)
	box[len(box)-1] ^= 1
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	expect(s.install(cancelled, version, key, box), context.Canceled)
	bad, err := build(key, version, version+1)
	must(err)
	expect(s.install(ctx, version, key, bad), errProbe)
	clear(bad)
	if before != s.current.Load() {
		panic("publish changed after failed check")
	}
	must(s.install(ctx, version, key, box))
	expect(s.install(ctx, version, key, box), errStale)
	if version > 1 {
		expect(s.install(ctx, version-1, key, box), errStale)
	}
}

func switchVersion(ctx context.Context, s *service, v uint64, workers int) {
	// Hold requests inside their old PHP call while replacing the modules.
	entered := make(chan struct{}, workers)
	resume := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 1; i <= workers; i++ {
		go func(id int64) {
			defer wg.Done()
			old, err := s.serve(ctx, func(c context.Context) (int64, error) {
				entered <- struct{}{}
				select {
				case <-resume:
					return id, nil
				case <-c.Done():
					return 0, c.Err()
				}
			})
			must(err)
			next, err := s.serve(ctx, func(context.Context) (int64, error) { return id, nil })
			must(err)
			if next != id*100000+int64(v) || old != next-1 {
				panic("mixed release")
			}
		}(int64(i))
	}
	for i := 0; i < workers; i++ {
		select {
		case <-entered:
		case <-ctx.Done():
			panic(ctx.Err())
		}
	}
	publish(ctx, s, v)
	close(resume)
	wg.Wait()
}

func live() (uint64, uint64) {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc, m.HeapObjects
}

func main() {
	n := flag.Int("rounds", 512, "updates after warm-up (1 to 10000)")
	w := flag.Int("workers", 16, "parallel requests (1 to 128)")
	flag.Parse()
	if *n < 1 || *n > 10000 || *w < 1 || *w > 128 {
		panic("invalid test size")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var s service
	publish(ctx, &s, 1)
	for i := 2; i <= 17; i++ {
		switchVersion(ctx, &s, uint64(i), *w)
	}
	bytes, objs := live()
	fmt.Println("updates,checked_requests,live_delta_bytes,object_delta,goroutines")
	for i := 1; i <= *n; i++ {
		switchVersion(ctx, &s, uint64(17+i), *w)
		if i%128 == 0 || i == *n {
			b, o := live()
			fmt.Printf("%d,%d,%d,%d,%d\n", i, i*(*w)*2, int64(b)-int64(bytes), int64(o)-int64(objs), runtime.NumGoroutine())
		}
	}
	if s.current.Load().version != uint64(*n+17) {
		panic("unexpected final version")
	}
	fmt.Println("PASS")
}
