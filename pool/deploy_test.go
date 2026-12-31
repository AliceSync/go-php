package pool_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func probeInt(value int64) pool.Probe {
	return pool.Probe{Input: php.Int(7), Check: func(v php.Value) error {
		if v != php.Int(value) {
			return fmt.Errorf("expected %d, got %v", value, v)
		}
		return nil
	}}
}

func TestDeploymentsPreflight(t *testing.T) {
	_, p := pricingProject(t)
	cfg := pool.Config{Size: 3, Project: p, Entry: "app/main.php"}
	var d pool.Deployments
	if _, _, err := d.Run(nil, php.Null(), nil); !errors.Is(err, pool.ErrUnpublished) {
		t.Fatal(err)
	}
	if err := d.Rollback(nil, 2, 1); !errors.Is(err, pool.ErrUnpublished) {
		t.Fatal(err)
	}
	if err := d.Publish(nil, 0, cfg, probeInt(14)); !errors.Is(err, pool.ErrVersion) {
		t.Fatal(err)
	}
	if err := d.Publish(nil, 1, cfg, pool.Probe{}); err == nil {
		t.Fatal("nil check")
	}
	if err := d.Publish(nil, 1, cfg, probeInt(14)); err != nil {
		t.Fatal(err)
	}
	if v, s := d.Stats(); v.Number != 1 || s.Idle != 3 || s.Completed != 0 {
		t.Fatal(v, s)
	}
	if err := d.Publish(nil, 1, cfg, probeInt(14)); !errors.Is(err, pool.ErrVersion) {
		t.Fatal(err)
	}
	// A misconfigured later slot must also be checked.
	n := 0
	failing := pool.Config{Size: 3, Program: program(t, "return slot_id();"), Bind: func(vm *php.VM) error {
		n++
		id := n
		return vm.Bind("slot_id", func() int64 { return int64(id) })
	}}
	var calls int
	late := errors.New("last slot")
	if err := d.Publish(nil, 2, failing, pool.Probe{Check: func(v php.Value) error {
		calls++
		if v == php.Int(3) {
			return late
		}
		return nil
	}}); !errors.Is(err, late) || calls != 3 {
		t.Fatal(err, calls)
	}
	caught := pool.Config{Size: 2, Program: program(t, "try {throw new Exception;} catch(Throwable $e){return 2;}")}
	probe := probeInt(2)
	if err := d.Publish(nil, 2, caught, probe); !errors.Is(err, php.ErrorKind("Exception")) {
		t.Fatal(err)
	}
	if v, _, err := d.Run(nil, php.Int(7), probeInt(14).Check); err != nil || v.Number != 1 {
		t.Fatal(v, err)
	}
	probe.AllowCaught = true
	if err := d.Publish(nil, 2, caught, probe); err != nil {
		t.Fatal(err)
	}
	if now, prev := d.Versions(); now.Number != 2 || prev.Number != 1 {
		t.Fatal(now, prev)
	}
	if err := d.Rollback(nil, 2, 1); !errors.Is(err, pool.ErrVersion) {
		t.Fatal(err)
	}
	if err := d.Rollback(nil, 3, 2); !errors.Is(err, pool.ErrVersion) {
		t.Fatal(err)
	}
	if err := d.Rollback(nil, 3, 1); err != nil {
		t.Fatal(err)
	}
	if v, _, err := d.Run(nil, php.Int(7), probeInt(14).Check); err != nil || v != (pool.Version{Number: 3, Source: 1}) {
		t.Fatal(v, err)
	}
	if _, s := d.Stats(); s.Completed != 2 {
		t.Fatal(s)
	}
	if err := d.Rollback(nil, 4, 2); !errors.Is(err, pool.ErrVersion) {
		t.Fatal(err)
	}
}

func TestDeploymentsCancel(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var d pool.Deployments
	var bound int
	cfg := pool.Config{Size: 4, Program: program(t, "return 1;"), Bind: func(vm *php.VM) error {
		bound++
		stop()
		return nil
	}}
	if err := d.Publish(ctx, 1, cfg, probeInt(1)); !errors.Is(err, context.Canceled) || bound != 1 {
		t.Fatal(err, bound)
	}
	if err := d.Rollback(ctx, 3, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	cfg.Bind = nil
	ctx, stop = context.WithCancel(context.Background())
	defer stop()
	if err := d.Publish(ctx, 1, cfg, pool.Probe{Check: func(v php.Value) error { stop(); return nil }}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if v, _ := d.Versions(); v.Number != 0 {
		t.Fatal(v)
	}
	if err := d.Publish(nil, 1, cfg, probeInt(1)); err != nil {
		t.Fatal(err)
	}
}

func TestDeploymentsSuperseded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var d pool.Deployments
	cfg := pool.Config{Size: 1, Program: program(t, "return $input;")}
	for i := uint64(1); i <= 2; i++ {
		if err := d.Publish(ctx, i, cfg, probeInt(7)); err != nil {
			t.Fatal(err)
		}
	}
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- d.Publish(ctx, 10, cfg, pool.Probe{Check: func(php.Value) error {
			close(entered)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}})
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := d.Publish(ctx, 11, cfg, probeInt(7)); !errors.Is(err, pool.ErrPublishing) {
		t.Fatal(err)
	}
	if err := d.Rollback(ctx, 3, 1); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, pool.ErrVersion) {
		t.Fatal(err)
	}
	if v, _ := d.Versions(); v.Source != 1 || v.Number != 3 {
		t.Fatal(v)
	}
}

func TestDeploymentsInFlight(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var d pool.Deployments
	cfg := pool.Config{Size: 1, Program: program(t, "return 1;")}
	if err := d.Publish(ctx, 1, cfg, probeInt(1)); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		v, _, err := d.Run(ctx, php.Null(), func(v php.Value) error {
			if v != php.Int(1) {
				return errors.New("old request saw new result")
			}
			close(entered)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if err == nil && v.Number != 1 {
			err = errors.New("changed version during execution")
		}
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cfg.Program = program(t, "return 2;")
	if err := d.Publish(ctx, 2, cfg, probeInt(2)); err != nil {
		t.Fatal(err)
	}
	if v, _, err := d.Run(ctx, php.Null(), probeInt(2).Check); err != nil || v.Number != 2 {
		t.Fatal(v, err)
	}
	if err := d.Publish(ctx, 3, cfg, probeInt(2)); !errors.Is(err, pool.ErrDraining) {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestDeploymentsConcurrent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var d pool.Deployments
	publish := func(i uint64) {
		cfg := pool.Config{Size: 2, MaxWaiting: 12, Program: program(t, fmt.Sprintf("return %d;", i))}
		for {
			err := d.Publish(ctx, i, cfg, probeInt(int64(i)))
			if !errors.Is(err, pool.ErrDraining) {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			runtime.Gosched()
		}
	}
	publish(1)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				var value int64
				v, _, err := d.Run(ctx, php.Null(), func(x php.Value) error { value = x.Int(); return nil })
				if err != nil || v.Source != uint64(value) {
					t.Errorf("mixed version %v %d: %v", v, value, err)
					return
				}
			}
		}()
	}
	for i := uint64(2); i <= 40; i += 2 {
		publish(i)
		if err := d.Rollback(ctx, i+1, i-1); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
}

func ExampleDeployments() {
	ctx := context.Background()
	m, err := php.CompileModules(map[string]string{"main.php": `return (new Price)->amount($input);`, "price.php": `class Price {function amount($n){return 2*$n;}}`})
	if err != nil {
		panic(err)
	}
	r, err := m.Analyze(ctx)
	if err != nil {
		panic(err)
	}
	fmt.Println(r.Dependencies[0].Target)
	project, err := m.Prepare(ctx)
	if err != nil {
		panic(err)
	}
	cfg := pool.Config{Project: project, Entry: "main.php", Size: 2}
	probe := pool.Probe{Input: php.Int(7), Check: func(v php.Value) error {
		if v != php.Int(14) {
			return errors.New("unexpected amount")
		}
		return nil
	}}
	var d pool.Deployments
	if err := d.Publish(ctx, 1, cfg, probe); err != nil {
		panic(err)
	}
	v, _, err := d.Run(ctx, php.Int(9), func(v php.Value) error {
		fmt.Println(v.Int())
		return nil
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(v.Number, v.Source)
	// Output:
	// price.php
	// 18
	// 1 1
}

func TestDeploymentsRollbackDraining(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var d pool.Deployments
	cfg := pool.Config{Size: 1, Program: program(t, "return 1;")}
	for _, v := range []uint64{1, 2} {
		if err := d.Publish(ctx, v, cfg, probeInt(1)); err != nil {
			t.Fatal(err)
		}
	}
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		version, _, err := d.Run(ctx, php.Null(), func(php.Value) error {
			close(entered)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if err == nil && version.Number != 2 {
			err = errors.New("withdrawn request switched versions")
		}
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := d.Rollback(ctx, 3, 1); err != nil {
		t.Fatal(err)
	}
	if v, _, err := d.Run(ctx, php.Null(), probeInt(1).Check); err != nil || v.Source != 1 || v.Number != 3 {
		t.Fatal(v, err)
	}
	if err := d.Publish(ctx, 4, cfg, probeInt(1)); !errors.Is(err, pool.ErrDraining) {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := d.Publish(ctx, 4, cfg, probeInt(1)); err != nil {
		t.Fatal(err)
	}
	// A failed read must release both the physical slot and the version pin.
	if _, _, err := d.Run(ctx, php.Null(), func(php.Value) error { panic("read panic") }); !errors.Is(err, php.ErrHostPanic) || !errors.Is(err, php.ErrAborted) {
		t.Fatal("read panic did not abort", err)
	}
	for _, v := range []uint64{5, 6} {
		if err := d.Publish(ctx, v, cfg, probeInt(1)); err != nil {
			t.Fatal(err)
		}
	}
}
