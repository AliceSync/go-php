//go:build phpref

package scripts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

// One deterministic corpus for all paths. A column contains only integers
// or only strings. Include equal spellings, embedded NUL, long values and
// integers outside the exact float64 range.
func sortInputs(t *testing.T) ([][]map[string]any, []php.Value, int) {
	t.Helper()
	rng := rand.New(rand.NewPCG(320257, 2711))
	modes := [][]any{
		{int64(math.MinInt64), int64(math.MaxInt64), -100, -10, 0, 1, 4, 4, 1},
		{"-00006", "-6", "0002", "2.00", "2", "2e0", "11", " +2", "2 ", "1.5", "-1E-2", "0", "-0", "+9"},
		{"a", "bb", "Aa", "A", "Z", "é", "e", "团", "𠮷", "X\x00Y", "02X", "2X"},
		{0, 1, 2, 1, 0, 0, 0, -4},
		{"02", "-9", "+222", "2", "37", "0", " +002", "2E+0", "0e0", "1.0e0"},
		{"9223372036854775807", "-9223372036854775808", "-9223372036854775807", "9223372036854775806", "9007199254740993", "9007199254740992", "-01", "0", "3"},
		{strings.Repeat("A", 1023), "B", "z", "e", strings.Repeat("A", 1024), "aaa", "é", "A"},
	}
	var sets [][]map[string]any
	var inputs []php.Value
	var elems int
	for k := 0; k < 512; k++ {
		n := []int{0, 1, 2, 3, 4, 6, 11, 15, 16, 17, 20, 31, 32, 33, 64, 65, 100, 127, 256, 257}[rng.IntN(20)]
		x, y := modes[k%len(modes)], modes[(k/len(modes))%len(modes)]
		rows := make([]map[string]any, n)
		for i := range rows {
			rows[i] = map[string]any{"id": i, "x": x[rng.IntN(len(x))], "y": y[rng.IntN(len(y))]}
		}
		v, e := php.FromGo(rows)
		if e != nil {
			t.Fatal(e)
		}
		inputs = append(inputs, v)
		sets = append(sets, rows)
		elems += n
	}
	return sets, inputs, elems
}

// Only literals defined below appear in the program. All records are sent
// as JSON on stdin. The CLI never receives downloaded files or user code.
func nativeOrder(t *testing.T, body string, data []byte) *json.Decoder {
	t.Helper()
	exe := os.Getenv("PHP_CLI")
	info, err := os.Stat(exe)
	if err != nil || !filepath.IsAbs(exe) || !info.Mode().IsRegular() {
		t.Fatal("set PHP_CLI to a reviewed PHP 8.5 CLI using an absolute path")
	}
	env := []string{"LC_ALL=C"}
	if lib := os.Getenv("PHP_LIBRARY_DIR"); lib != "" {
		fi, e := os.Stat(lib)
		if !filepath.IsAbs(lib) || strings.Contains(lib, ":") || e != nil || !fi.IsDir() {
			t.Fatal("expected one absolute library directory")
		}
		env = append(env, "LD_LIBRARY_PATH="+lib)
	}
	dir := t.TempDir()
	if !filepath.IsAbs(dir) || strings.Contains(dir, ":") {
		t.Fatal("expected one absolute temporary directory")
	}
	code := `
if (PHP_VERSION_ID < 80500 || PHP_VERSION_ID >= 80600 || PHP_INT_SIZE !== 8 || PHP_SAPI !== 'cli') exit(1);
$groups = json_decode(stream_get_contents(STDIN), true, 512, JSON_THROW_ON_ERROR);
foreach ($groups as $rows) {
    ` + body + `
    echo json_encode([array_keys($rows), array_column($rows, 'id')], JSON_THROW_ON_ERROR), "\n";
}
`
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-n", "-d", "allow_url_fopen=0", "-d", "allow_url_include=0",
		"-d", "memory_limit=128M", "-d", "max_execution_time=10", "-d", "open_basedir="+dir, "-r", code)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, env, bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	result, err := cmd.Output()
	if err != nil || stderr.Len() != 0 {
		t.Fatalf("PHP 8.5 CLI: %v %s", err, stderr.String())
	}
	return json.NewDecoder(bytes.NewReader(result))
}

func verifyOrder(t *testing.T, result php.Value, original []map[string]any, want [2][]int, set, path int) {
	t.Helper()
	if result.Kind() != php.KindArray || result.Len() != len(original) ||
		result.Len() != len(want[0]) || result.Len() != len(want[1]) {
		t.Fatalf("set %d path %d: unexpected array size or type", set, path)
	}
	for j, pair := range result.Pairs() {
		id, ok := pair.Value.Lookup(php.String("id"))
		k, row := want[0][j], want[1][j]
		if row < 0 || row >= len(original) || !ok || pair.Key != php.Int(int64(k)) || id != php.Int(int64(row)) {
			t.Fatalf("set %d path %d element %d: %v %v, want %d %d", set, path, j, pair.Key, id, k, row)
		}
		for _, name := range []string{"x", "y"} {
			got, ok := pair.Value.Lookup(php.String(name))
			value, err := php.FromGo(original[row][name])
			if err != nil || !ok || got != value {
				t.Fatalf("set %d path %d row %d: changed %s", set, path, j, name)
			}
		}
	}
}

func TestNativeSort(t *testing.T) {
	sets, inputs, elems := sortInputs(t)
	raw, err := json.Marshal(sets)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := php.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(secret)
	run := func(t *testing.T, body string) {
		check := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		answer := nativeOrder(t, body, raw)
		source, err := php.Compile(body + "return $rows;")
		check(err)
		var plans strings.Builder
		check(source.Disassemble(&plans))
		if !strings.Contains(plans.String(), "fields.comparator") {
			t.Fatalf("missing two-field plan for %s", body)
		}
		op, err := source.MarshalBinary()
		check(err)
		plain, err := php.LoadProgram(op)
		check(err)
		box, err := source.Seal(secret, nil)
		check(err)
		unboxed, err := php.OpenProgram(secret, box, nil)
		check(err)
		for k, rows := range inputs {
			var wanted [2][]int
			check(answer.Decode(&wanted))
			for i, p := range []*php.Program{source, source, plain, unboxed} {
				vm := php.New(php.WithOptimizations(i > 0))
				check(vm.Set("rows", rows))
				result, err := vm.Run(context.Background(), p)
				check(err)
				verifyOrder(t, result, sets[k], wanted, k, i)
			}
		}
		if err := answer.Decode(new(any)); err != io.EOF {
			t.Fatal("extra PHP output", err)
		}
	}
	for _, method := range []string{"usort", "uasort"} {
		for _, x := range []string{"$a['x']<=>$b['x']", "$b['x']<=>$a['x']"} {
			for _, y := range []string{"$b['y']<=>$a['y']", "$a['y']<=>$b['y']"} {
				body := method + "($rows, static fn ($a,$b) => (" + x + ") ?: (" + y + "));"
				t.Run(method+"/"+x+"/"+y, func(t *testing.T) { run(t, body) })
			}
		}
	}
	t.Logf("%d datasets, %d rows, 2 sort functions x 4 directions x 4 execution paths", len(sets), elems)
}
