package main

import (
	"context"
	"errors"
	"slices"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func TestInvoice(t *testing.T) {
	var live pool.Deployments
	ctx := context.Background()
	if err := publish(ctx, &live); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		items []item
		cause error
		code  int64
	}{
		{[]item{{"PEN", 3}, {"MISSING", 1}}, errUnknown, 1002},
		{[]item{{"BOOK", 0}}, php.ErrorKind("InvalidArgumentException"), 1001},
	} {
		bill, err := quote(ctx, &live, tc.items)
		var e *php.Error
		if !errors.Is(err, tc.cause) || !errors.As(err, &e) || e.Code != tc.code || bill.rows != nil || bill.total != 0 {
			t.Fatal(err, bill)
		}
	}
	want := []charge{{"BOOK", 3675}, {"PEN", 210}}
	for i := 0; i < 4; i++ {
		req, err := php.NewRequest(ctx, php.RequestLimits{MaxExecutions: 1, MaxSteps: 40000})
		if err != nil {
			t.Fatal(err)
		}
		got, err := quote(req.Context(), &live, []item{{"BOOK", 1}, {"PEN", 2}, {"BOOK", 2}})
		req.Close()
		if err != nil || got.total != 3885 || !slices.Equal(got.rows, want) || req.Stats().Executions != 1 {
			t.Fatal(got, err, req.Stats())
		}
	}
	if v, s := live.Stats(); v.Number != 1 || s.Completed != 4 || s.Failed != 2 || s.Rebuilt != 2 || s.Idle != 2 {
		t.Fatal(v, s)
	}
}

func BenchmarkInvoice(b *testing.B) {
	var live pool.Deployments
	ctx := context.Background()
	if err := publish(ctx, &live); err != nil {
		b.Fatal(err)
	}
	order := []item{{"BOOK", 1}, {"PEN", 2}, {"BOOK", 2}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := quote(ctx, &live, order)
		if err != nil || got.total != 3885 || len(got.rows) != 2 {
			b.Fatal(got, err)
		}
	}
}
