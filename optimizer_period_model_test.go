//go:build soak

package php

import (
	"context"
	"errors"
	"math"
	"testing"
)

type enumPollContext struct {
	context.Context
	calls, cancelAt int
}

func (c *enumPollContext) Err() error {
	c.calls++
	if c.calls >= c.cancelAt {
		return context.Canceled
	}
	return nil
}

type enumStop struct {
	completed int64
	poll      int
}

// Simulate each individual opcode and native charge. Do not use the
// optimizer's formulas for the locations or the number of polls.
func enumStops(stops []enumStop, steps, n, base, mod, target int64, negate bool) ([]enumStop, int64) {
	var hits int64
	for i := range n {
		cost := base
		if ((i+7)%mod == target) != negate {
			hits++
			cost++
		}
		polls := 0
		record := func() {
			polls++
			stops = append(stops, enumStop{i, polls})
		}
		native := func(amount int64) {
			prev := steps
			steps -= amount
			if steps>>8 != prev>>8 {
				record()
			}
		}
		opcode := func() {
			steps--
			if steps&255 == 0 {
				record()
			}
		}
		native(1) // resume
		opcode()  // increment
		opcode()  // back edge
		opcode()  // loop condition
		native(3)
		for range cost - 7 {
			opcode()
		}
	}
	return stops, hits
}

func TestEnumScheduleModel(t *testing.T) {
	vm := New()
	ctx := &enumPollContext{Context: context.Background()}
	var checks, paths int
	stops := make([]enumStop, 0, 256)
	for _, base := range []int64{17, 20, 21, 24, 31} {
		for _, n := range []int64{4, 9, 72, 133, 514} {
			for _, tc := range []struct{ mod, target int64 }{
				{1, 0}, {2, 1}, {2, 0}, {3, 0}, {5, 1}, {12, 11}, {13, 1},
				{19, 0}, {31, 15}, {97, 73}, {67, 66}, {97, 97},
				{math.MaxInt64, 33}, {math.MaxInt64, math.MaxInt64 - 1},
			} {
				for _, negate := range []bool{false, true} {
					p := (transform{scale: 1, mod: tc.mod}).enumPeriod(7, n, tc.target, negate)
					for steps := int64(65536); steps < 65536+256; steps++ {
						var hits int64
						stops, hits = enumStops(stops[:0], steps, n, base, tc.mod, tc.target, negate)
						if p.hits(n) != hits {
							t.Fatal(p, n, hits)
						}
						paths++
						checkEnumStops(t, vm, ctx, stops, p, steps, n, base, hits)
						checks += len(stops) + 1
					}
				}
			}
		}
	}
	t.Logf("%d schedules, %d checks", paths, checks)
}

func checkEnumStops(t *testing.T, vm *VM, ctx *enumPollContext, stops []enumStop, p enumPeriod, steps, n, base, hits int64) {
	// A final sentinel exercises the no-interruption path.
	stops = append(stops, enumStop{n, 0})
	for idx, want := range stops {
		r := run{vm: vm, ctx: ctx, steps: steps}
		ctx.calls, ctx.cancelAt = 0, idx+1
		done := p.checkedLaps(&r, n, base, hits)
		got := enumStop{completed: done}
		if r.replay != nil {
			got.poll = r.replay.left
			if !errors.Is(r.replay.err, context.Canceled) {
				t.Fatal(r.replay.err)
			}
		}
		if got != want || ctx.calls != min(idx+1, len(stops)-1) {
			t.Fatalf("base=%d n=%d period=%+v steps=%d stop=%d calls=%d got=%v want=%v",
				base, n, p, steps, idx+1, ctx.calls, got, want)
		}
	}
}
