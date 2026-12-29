package scripts_test

import (
	"context"
	"math/rand/v2"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Both interpreters execute this exact, reviewed source. The generator
// changes only data, never source code, callable names or file paths.
const runtimeProgram = `
interface HasFactor {}
class Scale implements HasFactor {
    public int $factor = 3;
    private int $offset = 11;
    private function adjust($x) { return $x + 5; }
    public function inner($x) { return $this->offset + $this->adjust($x); }
    public function apply($x) { return $this->factor * $x; }
}
class Discount extends Scale {
    private int $offset = 7;
    private function adjust($x) { return $x - 2; }
    public function apply($x) { return $this->factor * $x + $this->adjust($x) + $this->offset; }
}
class Flat {
    public int $factor = 8;
    public function apply($x) { return $x - $this->factor; }
    public function inner($x) { return $x; }
}
class Forward implements HasFactor {
    public int $factor = 9;
    public function __call($name, $args) {
        return $name === 'ApPlY' ? $this->factor + $args[0] : -999;
    }
    public function inner($x) { return -$x; }
}
function factorOf($obj) { return $obj->factor; }
function scoreOf($obj, $n) { return $obj->ApPlY($n); }
function acceptsFactor(HasFactor $obj) { return true; }

function childStream($seed) {
    try {
        $n = yield 'start' => $seed;
        yield 5 => $seed + $n;
    } catch (LogicException $e) {
        yield 'caught' => $seed - $e->getCode();
    }
    return $seed * 3;
}
function outerStream($seed) {
    $result = yield from childStream($seed);
    yield 'end' => $result;
    return $result + 1;
}

function runtimeSeries(array $rows) {
    $objects = [new Scale(), new Discount(), new Flat(), new Forward()];
    $out = [];
    foreach ($rows as $row) {
        [$id, $op, $n, $factor] = $row;
        $o = $objects[$id];
        $before = factorOf($o);
        $detail = null;
        $visible = true;
        if ($op === 1) {
            $o->factor = $factor;
        } elseif ($op === 2 || $op === 3) {
            unset($o->factor);
            $visible = isset($o->factor);
            try {
                $detail = $op === 2 ? factorOf($o) : scoreOf($o, $n);
            } catch (Error $e) {
                $detail = get_class($e);
            }
            $o->factor = $factor;
        } elseif ($op === 4 && $o instanceof Scale) {
            try { $detail = $o->offset; }
            catch (Error $e) { $detail = get_class($e); }
        } elseif ($op === 5) {
            $o = clone $o;
            $o->factor = $factor;
        }
        try { $typed = acceptsFactor($o); }
        catch (TypeError $e) { $typed = get_class($e); }
        $out[] = [get_class($o), $before, $visible, $detail, factorOf($o),
            scoreOf($o, $n), $o->inner($n), $o instanceof HasFactor,
            $o instanceof Scale, $o instanceof Discount, $typed, $objects[$id]->factor];
    }

    $g = outerStream($n);
    $out[] = [$g->current(), $g->key()];
    $sent = $factor % 2 === 0 ? $g->send($factor) : $g->throw(new LogicException('skip', $factor));
    $out[] = [$sent, $g->key()];
    $g->next();
    $out[] = [$g->current(), $g->key()];
    $g->next();
    $out[] = [$g->valid(), $g->getReturn()];
    try {
        try {
            $origin = new InvalidArgumentException('input', $factor);
            throw new RuntimeException('middle', $factor + 1, $origin);
        } finally {
            throw new Exception('final', $factor + 2);
        }
    } catch (Throwable $e) {
        $prev = $e->getPrevious();
        $out[] = [get_class($e), $e->getCode(), get_class($prev), $prev->getCode(),
            $prev->getPrevious() === $origin, $origin->getCode()];
    }
    return $out;
}
`

// Warm a site with one receiver, replace it, alternate and then mix all
// four implementations. Every input is independent of previous PRNG calls.
const runtimeSets = 128

func runtimeRows(set int) [][]int {
	rng := rand.New(rand.NewPCG(4189, uint64(set)))
	rows := make([][]int, 64)
	for j := range rows {
		id, op := rng.IntN(4), rng.IntN(6)
		switch {
		case j < 12:
			id, op = set%4, 0
		case j < 24:
			id, op = (set+1)%4, j%6
		case j < 36:
			id = (set + j) % 2
		}
		rows[j] = []int{id, op, rng.IntN(4001) - 2000, 1 + rng.IntN(64)}
	}
	// Exercise both send and throw exactly 64 times.
	rows[len(rows)-1][3] = 2*rng.IntN(32) + set%2 + 2
	return rows
}

// The model uses only Go arithmetic and explicit state, including clones.
// Compare every output field, type and list index rather than just a checksum.
func runtimeExpected(rows [][]int) [][]any {
	names := []string{"Scale", "Discount", "Flat", "Forward"}
	values := []int{3, 3, 8, 9}
	out := make([][]any, 0, len(rows)+5)
	for _, row := range rows {
		id, op, x, k := row[0], row[1], row[2], row[3]
		before := values[id]
		scale := id < 2
		visible := op != 2 && op != 3
		var detail any
		if !visible || op == 4 && scale {
			detail = "Error"
		}
		if op >= 1 && op <= 3 {
			values[id] = k
		}
		after := values[id]
		if op == 5 {
			after = k
		}
		score := []int{after * x, after*x + x + 5, x - after, after + x}[id]
		inner := []int{x + 16, x + 16, x, -x}[id]
		var typed any = true
		if id == 2 {
			typed = "TypeError"
		}
		out = append(out, []any{names[id], before, visible, detail, after, score, inner, id != 2, scale, id == 1, typed, values[id]})
	}
	last := rows[len(rows)-1]
	seed, factor := last[2], last[3]
	middle := []any{seed + factor, 5}
	if factor%2 == 1 {
		middle = []any{seed - factor, "caught"}
	}
	return append(out, []any{seed, "start"}, middle, []any{seed * 3, "end"}, []any{false, seed*3 + 1},
		[]any{"Exception", factor + 2, "RuntimeException", factor + 1, true, factor})
}

func checkRuntimeResult(t *testing.T, set int, path string, got php.Value, want [][]any) {
	t.Helper()
	if got.Kind() != php.KindArray || got.Len() != len(want) {
		t.Fatalf("set=%d path=%s result %s size=%d", set, path, got.Kind(), got.Len())
	}
	for i, row := range want {
		item, ok := got.PairAt(i)
		if !ok || item.Key != php.Int(int64(i)) || item.Value.Kind() != php.KindArray || item.Value.Len() != len(row) {
			t.Fatalf("set=%d path=%s row=%d invalid shape", set, path, i)
		}
		for j, cell := range row {
			v := php.Null()
			switch x := cell.(type) {
			case int:
				v = php.Int(int64(x))
			case string:
				v = php.String(x)
			case bool:
				v = php.Bool(x)
			case nil:
			default:
				t.Fatalf("invalid expected field %T", x)
			}
			pair, ok := item.Value.PairAt(j)
			if !ok || pair.Key != php.Int(int64(j)) || pair.Value != v {
				t.Fatalf("set=%d path=%s row=%d column=%d got=%s(%v) want=%T(%v)", set, path, i, j, pair.Value.Kind(), pair.Value, cell, cell)
			}
		}
	}
}

func TestRuntimeCorpus(t *testing.T) { checkRuntimeCorpus(t) }

func checkRuntimeCorpus(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	source, e := php.CompileFile("runtime.php", runtimeProgram)
	check(e)
	image, e := source.MarshalBinary()
	check(e)
	plain, e := php.LoadProgram(image)
	check(e)
	key, e := php.GenerateKey()
	check(e)
	sealed, e := source.Seal(key, nil)
	check(e)
	opened, e := php.OpenProgram(key, sealed, nil)
	check(e)
	paths := []struct {
		name string
		p    *php.Program
		vm   *php.VM
	}{
		{"baseline", source, php.New(php.WithOptimizations(false))},
		{"static", source, php.New(php.WithAdaptive(false))},
		{"adaptive", source, php.New(php.WithAdaptive(true))},
		{"opcode", plain, php.New()},
		{"sealed", opened, php.New()},
	}
	ctx := context.Background()
	for set := 0; set < runtimeSets; set++ {
		rows := runtimeRows(set)
		want := runtimeExpected(rows)
		input, e := php.FromGo(rows)
		check(e)
		var ref php.Stats
		for i, path := range paths {
			if set%32 == 0 {
				if set != 0 {
					check(path.vm.ResetForReuse())
				}
				_, e := path.vm.Run(ctx, path.p)
				check(e)
			}
			result, e := path.vm.Call(ctx, "runtimeSeries", input)
			if e != nil {
				t.Fatalf("set=%d path=%s: %v", set, path.name, e)
			}
			checkRuntimeResult(t, set, path.name, result, want)
			stats, e := path.vm.LastStats()
			check(e)
			if i == 0 {
				ref = stats
			} else if ref != stats {
				t.Fatalf("set=%d path=%s stats=%+v want=%+v", set, path.name, stats, ref)
			}
		}
	}
	for _, path := range paths {
		stats, e := path.vm.AdaptiveStats()
		check(e)
		t.Logf("path=%s last 32 sets %+v", path.name, stats)
		if path.name == "baseline" || path.name == "static" {
			if stats != (php.AdaptiveStats{}) {
				t.Fatalf("path=%s unexpectedly used adaptive caches", path.name)
			}
		} else if stats.Methods == 0 || stats.Properties == 0 || stats.TypeChecks == 0 {
			t.Fatalf("path=%s missing adaptive coverage", path.name)
		}
	}
	t.Logf("%d sets x 64 operations x %d VM paths", runtimeSets, len(paths))
}
