package php_test

import (
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

// Each request autoloads all 64 children of a shared parent. Read and
// modify all three kinds of per-session field state before the pool resets.
func BenchmarkClassState64(b *testing.B) {
	files := map[string]string{"base.php": `abstract class BaseRule { const RATE = 2; }`}
	var body strings.Builder
	body.WriteString("$sum=0;")
	for i := 1; i <= 64; i++ {
		files[fmt.Sprintf("rule%d.php", i)] = fmt.Sprintf(`
            final class Rule%d extends BaseRule {
                const ADD=%d;
                public static int $used=0;
                public int $base=parent::RATE;
                function run():int {return $this->base+self::ADD+(++self::$used);}
            }`, i, i)
		fmt.Fprintf(&body, "$sum+=(new Rule%d)->run();", i)
	}
	files["main.php"] = body.String() + "return $sum;"
	m, err := php.CompileModules(files)
	if err != nil {
		b.Fatal(err)
	}
	image, err := m.MarshalBinary()
	if err != nil {
		b.Fatal(err)
	}
	m, err = php.LoadModules(image)
	if err != nil {
		b.Fatal(err)
	}
	project, err := m.Prepare(ctx)
	if err != nil {
		b.Fatal(err)
	}
	workers, err := pool.New(pool.Config{Entry: "main.php", Project: project, Size: 1})
	if err != nil {
		b.Fatal(err)
	}
	check := func(v php.Value) error {
		if v != php.Int(2272) {
			return fmt.Errorf("wrong sum %v", v)
		}
		return nil
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, err := workers.Run(ctx, php.Null(), check)
		if err != nil || r.Stats.ModulesLoaded != 66 {
			b.Fatal(err, r)
		}
	}
}

func BenchmarkObjectLayout(b *testing.B) {
	for _, q := range []struct{ name, modifier string }{
		{"Mutable", ""}, {"Readonly", "readonly "},
	} {
		b.Run(q.name, func(b *testing.B) {
			p, err := php.Compile(fmt.Sprintf(`
                class Row{function __construct(public %[1]sint $n,public %[1]sint $m){}}
                $sum=0;
                for($i=0;$i<128;$i++) {
                    $item=new Row($i,2);
                    $sum+=$item->n+$item->m;
                }
                return $sum;`, q.modifier))
			if err != nil {
				b.Fatal(err)
			}
			vm := php.New()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				got, err := vm.Run(ctx, p)
				if err != nil || got != php.Int(8384) {
					b.Fatal(got, err)
				}
				if err = vm.ResetForReuse(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
