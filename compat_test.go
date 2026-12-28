package php_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Preserve byte strings, float bits, ordered keys and int/string distinctions
// that would be lost by simply comparing JSON-encoded PHP values.
func encode(v php.Value, b *strings.Builder) {
	switch v.Kind() {
	case php.KindNull:
		b.WriteString("n;")
	case php.KindBool:
		fmt.Fprintf(b, "b%d;", v.Int())
	case php.KindInt:
		fmt.Fprintf(b, "i%d;", v.Int())
	case php.KindFloat:
		if math.IsNaN(v.Float()) {
			b.WriteString("fNAN;")
		} else {
			fmt.Fprintf(b, "f%016x;", math.Float64bits(v.Float()))
		}
	case php.KindString:
		fmt.Fprintf(b, "s%x;", v.String())
	case php.KindArray:
		b.WriteByte('[')
		for _, p := range v.Pairs() {
			encode(p.Key, b)
			encode(p.Value, b)
		}
		b.WriteByte(']')
	default:
		fmt.Fprintf(b, "o%s;", v.ClassName())
	}
}
func TestPHP85(t *testing.T)         { runReference(t, "direct") }
func TestOpcodePHP85(t *testing.T)   { runReference(t, "opcode") }
func TestBaselinePHP85(t *testing.T) { runReference(t, "baseline") }
func TestSealedPHP85(t *testing.T)   { runReference(t, "sealed") }
func runReference(t *testing.T, mode string) {
	var key []byte
	if mode == "sealed" {
		k, err := php.GenerateKey()
		must(t, err)
		key = k
		defer clear(key)
	}
	data, e := os.ReadFile("testdata/php85.json")
	must(t, e)
	var vectors []struct {
		Name, Source, Want, Output string
		Modules                    map[string]string
	}
	must(t, json.Unmarshal(data, &vectors))
	if len(vectors) == 0 {
		t.Fatal("empty vectors")
	}
	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			var output bytes.Buffer
			var m *php.Modules
			if v.Modules != nil {
				var err error
				m, err = php.CompileModules(v.Modules)
				must(t, err)
			}
			aad := []byte("reference/" + v.Name)
			if mode == "sealed" && m != nil {
				box, err := m.Seal(key, aad)
				must(t, err)
				m, err = php.OpenModules(key, box, aad)
				must(t, err)
			}
			if mode == "opcode" && m != nil {
				b, err := m.MarshalBinary()
				must(t, err)
				m, err = php.LoadModules(b)
				must(t, err)
				again, err := m.MarshalBinary()
				must(t, err)
				if !bytes.Equal(again, b) {
					t.Fatal("noncanonical module round trip")
				}
			}
			vm := php.New(php.WithOutput(&output), php.WithModules(m), php.WithOptimizations(mode != "baseline"))
			var result php.Value
			var err error
			if mode == "sealed" {
				var p *php.Program
				p, err = php.Compile(v.Source)
				if err == nil {
					box, e := p.Seal(key, aad)
					must(t, e)
					p, e = php.OpenProgram(key, box, aad)
					must(t, e)
					result, err = vm.Run(ctx, p)
				}
			} else if mode == "opcode" {
				var p *php.Program
				p, err = php.Compile(v.Source)
				if err == nil {
					b, e := p.MarshalBinary()
					must(t, e)
					p, e = php.LoadProgram(b)
					if e != nil {
						t.Fatalf("%s %v", v.Source, e)
					}
					again, e := p.MarshalBinary()
					must(t, e)
					if !bytes.Equal(again, b) {
						t.Fatal("noncanonical image round trip")
					}
					result, err = vm.Run(ctx, p)
				}
			} else {
				result, err = vm.Eval(ctx, v.Source)
			}
			var got strings.Builder
			if err != nil {
				var e *php.Error
				if !errors.As(err, &e) {
					t.Fatal(err)
				}
				got.WriteString("!" + e.Kind)
			} else {
				encode(result, &got)
			}
			if got.String() != v.Want || hex.EncodeToString(output.Bytes()) != v.Output {
				x := got.String()
				i := 0
				for i < min(len(x), len(v.Want)) && x[i] == v.Want[i] {
					i++
				}
				t.Errorf("offset %d: Go %.200s (error %v, output %x) vs PHP %.200s (output %s)\n%.400s", i, x[i:], err, output.Bytes(), v.Want[i:], v.Output, v.Source)
			}
		})
	}
}
