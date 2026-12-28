//go:build phpref

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"testing"

	"github.com/AliceSync/go-php/internal/phpref"
)

func TestNativePricing(t *testing.T) {
	// Review any changes before allowing the CLI to execute this file.
	const pinned = "a54a392aaf0585136521b3b58043d96e6c6d58a17c8976ad602ce0e6b4c9e757"
	if fmt.Sprintf("%x", sha256.Sum256([]byte(ruleSource))) != pinned {
		t.Fatal("review pricing.php and its digest before running the PHP CLI")
	}
	const harness = `
function go_unit_price(string $sku): int {
    return ['K75'=>39900, 'M20'=>12900, 'H80'=>29900][$sku];
}
$orders = json_decode(stream_get_contents(STDIN), true, 512, JSON_THROW_ON_ERROR);
foreach ($orders as $i => $input) {
    if ($i === 0) {
        $q = require 'program.php';
    } else {
        $q = quote($input);
    }
    echo json_encode($q, JSON_THROW_ON_ERROR), "\n";
}
`
	var orders []order
	var records []map[string]any
	forEachOrder(func(o order) {
		items := make(map[string]int64)
		for i, qty := range o.qty {
			if qty > 0 {
				items[catalog[i].SKU] = qty
			}
		}
		if len(items) != 0 {
			orders = append(orders, o)
			records = append(records, map[string]any{"tier": o.tier, "delivery": o.delivery, "items": items})
		}
	})
	data, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	results := phpref.Run(t, harness, []byte(ruleSource), data)
	p, err := newPricing(4, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i, o := range orders {
		var want json.RawMessage
		if err := results.Decode(&want); err != nil {
			t.Fatal(err)
		}
		got, _, err := calculate(context.Background(), p, o)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(got)
		if err != nil || string(b) != string(want) {
			t.Fatalf("order %d %+v: PHP %s, pool %s, err %v", i, o, want, b, err)
		}
	}
	if len(orders) != 1074 || results.Decode(new(json.RawMessage)) != io.EOF {
		t.Fatal("unexpected order count")
	}
	t.Logf("PHP 8.5 and the VM pool agreed on %d orders", len(orders))
}
