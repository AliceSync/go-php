package php

import "math"

// Every array is billed before make, including repeated references to the
// same Go slice or map. A small DAG can expand to an enormous PHP tree.
type conversion struct {
	r           *run
	array       int
	limit, left int64
}

func converter(l Limits) conversion {
	return conversion{array: l.MaxArray, limit: l.MaxMemory, left: l.MaxMemory}
}

func (b *conversion) reserve(n int) error {
	if b.r != nil {
		b.r.entries(n)
		b.r.step(int64(n))
		return nil
	}
	if n < 0 || n > b.array {
		return denied("host array too large", LimitArray, int64(b.array), 0, int64(n), false)
	}
	if n > (math.MaxInt-64)/128 {
		return denied("host value allocation budget exceeded", LimitMemory, b.limit, b.limit-b.left, math.MaxInt64, false)
	}
	return b.bytes(128*n + 64)
}

func (b *conversion) bytes(n int) error {
	if b.r != nil {
		b.r.alloc(n)
		b.r.step(int64(n) / 64)
		return nil
	}
	if int64(n) > b.left {
		return denied("host value allocation budget exceeded", LimitMemory, b.limit, b.limit-b.left, int64(n), false)
	}
	b.left -= int64(n)
	return nil
}

func (b *conversion) poll(i int) {
	if i&1023 == 1023 && b.r != nil {
		b.r.poll()
	}
}

// FromGo converts under this VM's MaxArray and MaxMemory, then checks
// ownership. Each conversion has its own budget outside of execution.
func (vm *VM) FromGo(x any) (Value, error) {
	if err := vm.ready(); err != nil {
		return Null(), err
	}
	if !vm.acquire() {
		return Null(), ErrBusy
	}
	defer vm.release()
	return vm.convert(x)
}

func (vm *VM) convert(x any) (Value, error) {
	b := converter(vm.limits)
	v, err := b.value(x, 0)
	if err == nil {
		err = vm.accept(v)
	}
	if err != nil {
		return Null(), err
	}
	return v, nil
}

// FromGo converts using the active execution's remaining budget. As with
// other nested operations, ignoring a hard failure cannot resume PHP.
func (c *Call) FromGo(x any) (Value, error) {
	var conversionErr error
	v, err := c.capture(func(r *run) Value {
		b := conversion{r: r}
		v, e := b.value(x, 0)
		if e != nil {
			conversionErr = e
			return Null()
		}
		r.validate(v)
		return v
	})
	if err != nil {
		return Null(), err
	}
	return v, conversionErr
}

// Charge accounts for host work and checks cancellation and pending
// injections. The step charge is applied before the allocation charge.
// Passing zero for both is a cooperative checkpoint.
func (c *Call) Charge(steps, bytes int64) error {
	if !c.valid() {
		return ErrCallExpired
	}
	if steps < 0 || bytes < 0 {
		return ErrInvalidLimits
	}
	_, err := c.capture(func(r *run) Value {
		if steps != 0 {
			r.step(steps)
		}
		if bytes > r.memory {
			panic(r.budgetError(LimitMemory, r.memory, bytes))
		}
		r.memory -= bytes
		return Null()
	})
	return err
}
