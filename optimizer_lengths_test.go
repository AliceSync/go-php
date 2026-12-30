package php_test

import (
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestBuiltinLengthLoops(t *testing.T) {
	for i, tc := range []struct {
		expr string
		want bool
	}{
		{`strlen(trim(string:$x))`, true},
		{`strlen(rtrim($x))`, true},
		{`strlen(ltrim($x))`, true},
		{`strlen(implode(":",explode("/",trim($x))))`, true},
		{`strlen(implode("...",explode("--",$x)))`, true},
		{`strlen(implode("",explode("x",rtrim($x))))`, true},
		{`strlen(implode("",explode("",trim($x))))`, false},
		{`strlen(implode(":",explode("/",$x,1)))`, false},
		{`strlen(trim($x," xy"))`, false},
		{`strlen(trim($z))`, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := `function lengths($v,$s){foreach($v as $x)$s+=` + tc.expr + `;return [$s,$x];}
 return lengths($a,$start);`
			p := checkedPlan(t, src, "foreach.text-length", tc.want)
			rows := []php.Value{php.String(" a/ /b   "), php.String(" x--z "), php.String("\t/item/"), php.String(""), php.String("ab  "), php.String(" x---/ ")}
			in := map[string]php.Value{"a": php.List(rows...), "start": php.Int(1)}
			checkPlanBudget(t, p, in, tc.want)
			for _, bad := range []php.Value{php.String(strings.Repeat("a/", 64)), php.String(strings.Repeat("a--", 342)), php.Bool(false), php.Float(2.5), php.List(php.Int(1)), php.Null()} {
				in["a"] = php.List(append(rows, bad, rows[0], rows[1], rows[2])...)
				for _, start := range []php.Value{php.Int(-1), php.Int(1<<63 - 4), php.Float(1)} {
					in["start"] = start
					for _, size := range []int{10, 20, 512} {
						sameExecution(t, p, php.Limits{MaxArray: size}, in)
					}
				}
			}
		})
	}
}
func TestBuiltinLengthInterrupts(t *testing.T) {
	for i, expr := range []string{`strlen(trim($x))`, `strlen(implode("::",explode("-",ltrim($x))))`} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := `function lengths($v,&$s,&$x){foreach($v as $x)$s+=` + expr + `;}
 $s=0;$v=[' a-- '];for($i=0;$i<6;$i++)$v=array_merge($v,$v);
 try{lengths($v,$s,$x);}catch(LogicException $e){$s+=100000;}return [$s,$x];`
			p := checkedPlan(t, src, "foreach.text-length", true)
			for _, when := range []int32{2, 3, 4, 5} {
				checkPolls(t, p, when, 4096, 5)
			}
		})
	}
}
