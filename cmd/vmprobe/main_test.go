package main

import "testing"

func TestWorkloads(t *testing.T) {
	for _, name := range []string{"rules", "bound", "fresh", "cycles"} {
		t.Run(name, func(t *testing.T) {
			makeWorker := workload(name)
			a, b := makeWorker(), makeWorker()
			for i := 0; i < 32; i++ {
				a()
				b()
			}
		})
	}
}
