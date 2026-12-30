package php_test

import (
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

const linesBody = `function lines($v){$a=[];foreach($v as $k=>$x){$a[]=sprintf("%03d\0%s!",$k+1,implode(".",explode("/",trim($x))));}return implode("\n",$a);}`

func TestPrintedListPlans(t *testing.T) {
	for i, tc := range []struct {
		expr, tail, plan string
	}{
		{`sprintf("[%s]",$x)`, `implode($a)`, "foreach.sprintf-join"},
		{`sprintf("%% %06d:%5s",$k-3,ltrim($x))`, `implode("|",$a)`, "foreach.sprintf-join"},
		{`sprintf("%u = %s",$k*3,rtrim($x))`, `implode("\0:",$a)`, "foreach.sprintf-join"},
		{`sprintf("%d %s",$k,implode("",explode("/",$x)))`, `implode($a)`, "foreach.sprintf-join"},
		{`sprintf("%d/%s",$k+1,implode("--",explode("/",trim($x))))`, `implode("\n",$a)`, "foreach.sprintf-join"},
		{`sprintf("%05d/%s",$k*$k,$x)`, `implode($a)`, ""},
		{`sprintf("%05d/%s",$k+1,$x)`, `array_key_last($a)`, "foreach.sprintf"},
		{`sprintf("%% %s",trim($x))`, `array_key_first($a)+array_key_last($a)`, "foreach.sprintf"},
		{`sprintf("%d/%s",$k,$x)`, `$a`, ""},
		{`sprintf("%s",strtoupper($x))`, `implode($a)`, ""},
		{`sprintf("%d %s",$k,implode(":",explode("",$x)))`, `implode($a)`, ""},
		{`sprintf("%40s",$x)`, `implode(" x ",$a)`, "foreach.sprintf-join"},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := `function f($v){$a=[];foreach($v as $k=>$x)$a[]=` + tc.expr + `;return ` + tc.tail + `;}return f($v);`
			tag := tc.plan
			if tag == "" {
				tag = "foreach.sprintf-join"
			}
			p := checkedPlan(t, src, tag, tc.plan != "")
			vals := []php.Value{php.String("\tA /B "), php.String(" "), php.String("中"), php.String("///"), php.String("/c/"), php.String(""), php.String(" 1\x00"), php.String("0")}
			in := map[string]php.Value{"v": php.List(vals...)}
			checkPlanBudget(t, p, in, true)
			for _, bad := range []php.Value{php.Null(), php.Int(17), php.Bool(false), php.List(), php.String(strings.Repeat("/", 64)), php.String(strings.Repeat("x", 1024))} {
				vals[5] = bad
				in["v"] = php.List(vals...)
				sameExecution(t, p, php.Limits{}, in)
			}
		})
	}
}

func TestPrintedListOutput(t *testing.T) {
	p := checkedPlan(t, linesBody+`return lines($rows);`, "foreach.sprintf-join", true)
	for _, n := range []int{0, 1, 3, 4, 5, 16, 32, 33, 99, 127, 128, 255, 256, 257, 513} {
		words := make([]string, n)
		rows := make([]php.Value, n)
		for i := range rows {
			rows[i] = php.String(" \t甲/a//\x00x\n")
			words[i] = fmt.Sprintf("%03d\x00甲.a..\x00x!", i+1)
		}
		input := php.List(rows...)
		in := map[string]php.Value{"rows": input}
		ref := sameExecution(t, p, php.Limits{}, in)
		if ref.diagnostic != "" {
			t.Fatal(n, ref.diagnostic)
		}
		vm := php.New()
		must(t, vm.Set("rows", input))
		got, e := vm.Run(ctx, p)
		if e != nil || got != php.String(strings.Join(words, "\n")) {
			t.Fatal(n, "wrong bytes", e)
		}
		for _, budget := range []int64{ref.stats.MemoryCharged / 2, ref.stats.MemoryCharged - 1, ref.stats.MemoryCharged} {
			sameExecution(t, p, php.Limits{MaxMemory: budget}, in)
		}
	}
}

func TestPrintedListFallback(t *testing.T) {
	for _, src := range []string{
		`$a=[1=>"a",3=>"c",4=>"d",7=>"x",9223372036854775807=>"z",0=>"last"];return lines($a);`,
		`$a=["a","b","c","d","bad"=>"x","tail"];return lines($a);`,
		`$x="alias";$a=["a","b","c","d",&$x,"tail"];return lines($a);`,
		`$a=["a","b","c","d","a/b/c/d/e/f/g/h/i/j","tail"];return lines($a);`,
		`class X{function __toString(){echo "read";return " value ";}} return lines(["a","b","c","d",new X(),"e"]);`,
		`class X{function __toString(){throw new LogicException("stop");}}try{return lines(["a","b","c","d",new X(),"e"]);}catch(LogicException $e){return $e->getMessage();}`,
		`$out=[];foreach([[" a/b/ ","","q","r"],["/","a","b","c","d"]] as $v)$out[]=lines($v);return $out;`,
	} {
		p := checkedPlan(t, linesBody+src, "foreach.sprintf-join", true)
		ref := checkPlanBudget(t, p, nil, false)
		for _, n := range []int{4, 6, 7, 10} {
			sameExecution(t, p, php.Limits{MaxArray: n}, nil)
		}
		for k := int64(1); k < ref.stats.MemoryCharged; k += 67 {
			sameExecution(t, p, php.Limits{MaxMemory: k}, nil)
		}
	}
}

func TestPrintedListWindow(t *testing.T) {
	p := checkedPlan(t, `function lines($rows){$a=[];foreach($rows as $x)$a[]=sprintf("%s",$x);return implode($a);}return lines($input);`, "foreach.sprintf-join", true)
	// An empty item at the exact builder limit must keep the preceding bytes.
	for _, tail := range []string{"", "x", strings.Repeat("y", 1024)} {
		data := make([]string, 66)
		for i := range data[:64] {
			data[i] = strings.Repeat("Z", 512)
		}
		data[65] = tail
		rows, e := php.FromGo(data)
		must(t, e)
		in := map[string]php.Value{"input": rows}
		ref := sameExecution(t, p, php.Limits{}, in)
		if ref.diagnostic != "" {
			t.Fatal(ref.diagnostic)
		}
		for _, k := range []int64{ref.stats.MemoryCharged - 1, ref.stats.MemoryCharged - 32769, ref.stats.MemoryCharged - 65536} {
			sameExecution(t, p, php.Limits{MaxMemory: k}, in)
		}
	}
}

func TestPrintedListCheckpoints(t *testing.T) {
	p := checkedPlan(t, linesBody+`$s=[];for($i=0;$i<44;++$i)$s[]=" a/b/c ";try{return lines($s);}catch(LogicException $e){return "caught";}`, "foreach.sprintf-join", true)
	for _, when := range []int32{2, 3, 4, 5, 6, 7} {
		checkPolls(t, p, when, 8192, 1)
	}
}
