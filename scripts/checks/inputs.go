//go:build ignore

// Run from the project root with go run scripts/checks/inputs.go.
// This optional check never starts PHP or overwrites expected results.
package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"

	php "github.com/AliceSync/go-php"
)

func must(e error) {
	if e != nil {
		log.Fatal(e)
	}
}

func read(name string) string {
	b, e := os.ReadFile(name)
	must(e)
	return string(b)
}

func main() {
	files := map[string]string{"variations.php": read("scripts/checks/variations.php")}
	for _, name := range []string{"workloads", "extended", "general", "representative", "validation", "mixed"} {
		files[name+".php"] = read("testdata/" + name + ".php")
	}
	want, e := csv.NewReader(strings.NewReader(read("scripts/checks/variations.csv"))).ReadAll()
	must(e)
	if len(want) != 64 {
		log.Fatal("expected 64 rows")
	}
	modules, e := php.CompileModules(files)
	must(e)
	key, e := php.GenerateKey()
	must(e)
	defer clear(key)
	scope := []byte("test/varied-data/1")
	encrypted, e := modules.Seal(key, scope)
	must(e)
	ctx := context.Background()
	loaded, e := php.OpenModulesContext(ctx, key, encrypted, scope)
	must(e)
	clear(encrypted)
	raw, e := modules.MarshalBinary()
	must(e)
	reloaded, e := php.LoadModules(raw)
	must(e)
	clear(raw)
	var ref [64]php.Stats
	for mode, m := range []*php.Modules{modules, modules, reloaded, loaded} {
		vm := php.New(php.WithModules(m), php.WithOptimizations(mode != 0))
		_, e = vm.RunFile(ctx, "variations.php")
		must(e)
		for seed, record := range want {
			if len(record) != 38 || record[0] != strconv.Itoa(seed) {
				log.Fatal("invalid input matrix")
			}
			value, e := vm.Call(ctx, "variedData", php.Int(int64(seed)))
			must(e)
			if value.Kind() != php.KindArray || value.Len() != 37 {
				log.Fatal("unexpected result shape")
			}
			for i, pair := range value.Pairs() {
				n, e := strconv.ParseInt(record[i+1], 10, 64)
				must(e)
				if pair.Key != php.Int(int64(i)) || pair.Value != php.Int(n) {
					log.Fatalf("mode %d, row %d, function %d: got %v (%v), want %d", mode, seed, i, pair.Value, pair.Value.Kind(), n)
				}
			}
			got, e := vm.LastStats()
			must(e)
			if mode == 0 {
				ref[seed] = got
			} else if got != ref[seed] {
				log.Fatalf("mode %d row %d: %+v, expected %+v", mode, seed, got, ref[seed])
			}
		}
		fmt.Printf("%s: 64 x 37 = 2368 integers, ordered keys and counters PASS\n", []string{"baseline", "optimized", "opcode", "encrypted"}[mode])
	}
}
