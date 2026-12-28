package main

import (
	"encoding/json"
	"testing"
	"unicode/utf8"
)

func FuzzOrder(f *testing.F) {
	for _, input := range []string{
		sampleJSON, "{}", "null", string([]byte{0xff}),
		`{"items":{"M20":1},"tier":"gold","delivery":"express"}`,
		`{"delivery":"standard","tier":"regular","items":{"K75":1,"\u004b75":1}}`,
		`{"tier":"gold","delivery":"express","items":{"K75":21}}`,
		`{"tier":"gold","delivery":"express","items":{"K75":2.0}}`,
		`{"tier":"silver","delivery":"standard","items":{"H80":20},"code":"echo 1;"}`,
	} {
		f.Add([]byte(input))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		o, err := decodeOrder(data)
		if err != nil {
			return
		}
		if !json.Valid(data) || !utf8.Valid(data) || len(data) > maxBody {
			t.Fatal("malformed or oversized input accepted")
		}
		// Independently reconstruct the decoded object. All accepted string
		// keys are ASCII and every quantity is an integer from 1 to 20.
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(data, &raw); err != nil || len(raw) != 3 {
			t.Fatal("unexpected fields", err)
		}
		var tier, delivery string
		var items map[string]int64
		if json.Unmarshal(raw["tier"], &tier) != nil || tier != o.tier || tier == "" ||
			json.Unmarshal(raw["delivery"], &delivery) != nil || delivery != o.delivery || delivery == "" ||
			json.Unmarshal(raw["items"], &items) != nil || len(items) < 1 || len(items) > len(catalog) {
			t.Fatal("unexpected order", o)
		}
		var total int64
		for i, product := range catalog {
			n, present := items[product.SKU]
			if n != o.qty[i] || present && (n < 1 || n > maxQuantity) {
				t.Fatal("incorrect quantity", o)
			}
			delete(items, product.SKU)
			total += n * product.Price
		}
		if len(items) != 0 {
			t.Fatal("unknown product")
		}
		valid := (tier == "gold" || tier == "regular" || tier == "silver") && (delivery == "express" || delivery == "standard")
		_, subtotal, e := o.input()
		if valid != (e == nil) || valid && subtotal != total {
			t.Fatal("unexpected input validation", o, e)
		}
	})
}
