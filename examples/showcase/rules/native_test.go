//go:build phpref

package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/internal/phpref"
)

func TestNativeShowcase(t *testing.T) {
	const harness = `
function go_zone_fee(string $zone): int {
    return ['local' => 800, 'remote' => 1500][$zone] ?? 0;
}
$records = json_decode(stream_get_contents(STDIN), true, 64, JSON_THROW_ON_ERROR);
foreach ($records as $i => $input) {
    if ($i === 0) {
        $out = require 'dispatch.php';
    } else {
        $out = match ($input[0]) {
            'ranking' => ranking($input[1]),
            'stream'  => stream($input[1]),
            'review'  => review($input[1]),
            'freight' => freight($input[1]),
            'build'   => build($input[1]),
            'stock'   => stock($input[1]),
        };
    }
    echo json_encode($out, JSON_UNESCAPED_SLASHES | JSON_THROW_ON_ERROR), "\n";
}
`
	sources := nativeSources(t)
	s := suite(t, 3, 0)
	rng := rand.New(rand.NewSource(20261228))
	for _, sc := range catalog() {
		var inputs []list
		for _, v := range sc.samples {
			inputs = append(inputs, list{sc.name, v.input})
		}
		for i := 0; i < 96; i++ {
			inputs = append(inputs, list{sc.name, varied(sc.name, rng)})
		}
		b, err := json.Marshal(inputs)
		if err != nil {
			t.Fatal(err)
		}
		results := phpref.RunFiles(t, harness, sources, b)
		for i, input := range inputs {
			var want json.RawMessage
			if err := results.Decode(&want); err != nil {
				t.Fatal(sc.name, i, err)
			}
			v, err := php.FromGo(input)
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.workers.Run(context.Background(), v, func(x php.Value) error {
				got, e := encode(x)
				if e == nil && string(got) != string(want) {
					return fmt.Errorf("PHP %s, pool %s", want, got)
				}
				return e
			})
			if err != nil {
				t.Fatal(sc.name, i, input, err)
			}
		}
		if results.Decode(new(json.RawMessage)) != io.EOF {
			t.Fatal("extra output", sc.name)
		}
		t.Logf("%s matched PHP 8.5 on %d inputs", sc.name, len(inputs))
	}
}

func varied(name string, r *rand.Rand) object {
	pick := func(a ...string) string { return a[r.Intn(len(a))] }
	n := r.Intn(22)
	rows := make(list, 0, n)
	switch name {
	case "ranking":
		for i := 0; i < n; i++ {
			rows = append(rows, list{pick("7", "07", "0", "-2", "B", "A", "R", "D", "E", "F"), r.Intn(4), r.Intn(5)})
		}
		return object{"win_points": 1 + r.Intn(4), "rounds": rows}
	case "stream":
		for i := 0; i < n; i++ {
			batch := list{}
			for j := r.Intn(5); j > 0; j-- {
				batch = append(batch, list{fmt.Sprintf("job%d-%d", i, j), 1 + r.Intn(30)})
			}
			rows = append(rows, batch)
		}
		return object{"capacity": r.Intn(150), "batches": rows}
	case "review":
		for i := 0; i < n; i++ {
			rows = append(rows, pick("submit", "approve", "reject", "recall", "bad"))
		}
		return object{"start": pick("pending", "draft", "published", "missing"), "events": rows}
	case "freight":
		for i := 0; i < n; i++ {
			rows = append(rows, 1+r.Intn(30000))
		}
		return object{"zone": pick("local", "remote", "other"), "grams": rows}
	case "build":
		deps := object{"root": []string{"n0"}}
		for i := 0; i < n; i++ {
			children := []string{}
			for j := r.Intn(4); j > 0; j-- {
				children = append(children, fmt.Sprintf("n%d", r.Intn(n+1)))
			}
			deps[fmt.Sprintf("n%d", i)] = children
		}
		return object{"target": "root", "deps": deps}
	case "stock":
		for i := 0; i < n; i++ {
			rows = append(rows, list{fmt.Sprintf("P%d", i), list{
				list{pick("A", "B"), 1 + r.Intn(3)}, list{pick("A", "B", "X"), r.Intn(5)},
			}})
		}
		return object{"initial": object{"A": r.Intn(25), "B": r.Intn(25)}, "orders": rows}
	}
	panic(name)
}
