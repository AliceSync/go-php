package php_test

import (
	"context"
	php "github.com/AliceSync/go-php"
	"testing"
)

func BenchmarkHostControls(b *testing.B) {
	p, e := php.CompileFile("calc.php", `$n=3; return $n+4;`)
	if e != nil {
		b.Fatal(e)
	}
	for _, name := range []string{"Plain", "Request", "RequestHandle", "Diagnostics", "Profile", "Breakpoint"} {
		b.Run(name, func(b *testing.B) {
			c := context.Background()
			var opts []php.Option
			switch name {
			case "Request", "RequestHandle":
				req, err := php.NewRequest(c, php.RequestLimits{})
				if err != nil {
					b.Fatal(err)
				}
				defer req.Close()
				c = req.Context()
			case "Diagnostics":
				opts = append(opts, php.WithDiagnostics(php.DiagnosticConfig{}))
			case "Profile":
				opts = append(opts, php.WithProfiler(php.NewProfiler(64)))
			case "Breakpoint":
				opts = append(opts, php.WithDebugger(php.Debugger{
					Entry: true, Watch: []string{"n"},
					OnPause: func(context.Context, php.DebugEvent) php.DebugAction { return php.DebugContinue },
				}))
			}
			vm := php.New(opts...)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				current := c
				if name == "RequestHandle" {
					current, _ = php.WithExecution(c)
				}
				v, err := vm.Run(current, p)
				if err != nil || v != php.Int(7) {
					b.Fatal(v, err)
				}
			}
		})
	}
}
