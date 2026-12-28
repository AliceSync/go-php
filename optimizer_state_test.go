package php_test

import (
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func checkedPlan(t *testing.T, src, label string, eligible bool) *php.Program {
	t.Helper()
	p, err := php.Compile(src)
	must(t, err)
	data, err := p.MarshalBinary()
	must(t, err)
	p, err = php.LoadProgram(data)
	must(t, err)
	var text strings.Builder
	must(t, p.Disassemble(&text))
	if strings.Contains(text.String(), "["+label+"]") != eligible {
		t.Fatalf("unexpected plan for %s\n%s", src, text.String())
	}
	return p
}

func TestFieldSortShortCircuit(t *testing.T) {
	const rows = `$a=[];$labels=["02","2","20","1e1","+8","β","2abc","9223372036854775808"];
    for($i=0;$i<38;++$i) {
      $name=$labels[$i%8];$level=$i%3;
      $a["k".$i]=$i%2?["name"=>$name,1=>$level,"id"=>$i]:[1=>$level,"id"=>$i,"name"=>$name];
    }`
	for i, tc := range []struct {
		callback string
		valid    bool
	}{
		{`fn($x,$y)=>($x["name"]<=>$y["name"])?:($y[1]<=>$x[1])`, true},
		{`static fn(array $x,array $y):int=>($y[1]<=>$x["1"])?:($x["name"]<=>$y["name"])`, true},
		{`fn($x,$y)=>($y["name"]<=>$x["name"])?:($y[1]<=>$x[1])`, true},
		{`fn($x,$y)=>$x["name"]<=>$y["name"]`, false},
		{`fn($x,$y)=>($x["name"]<=>$y["name"])?:($x[1]<=>$y["id"])`, false},
		{`fn($x,$y)=>($x["name"]<=>$y["name"])?:($x[1]<=>$x[1])`, false},
		{`fn($x,$y)=>($x["name"]<=>$y["name"])?:($x[1]>$y[1])`, false},
		{`function($x,$y){echo "!"; return ($x["name"]<=>$y["name"])?:($y[1]<=>$x[1]);}`, false},
	} {
		for j, change := range []string{"", `$a['k4'][1]="3";`, `unset($a['k11'][1]);`, `$x="Z";$a["k9"]["name"]=&$x;`, `$a["k12"]["name"]=null;`, `$a["k4"]["name"]="` + strings.Repeat("1", 1024) + `";`, `$a["k17"]=false;`, `$a["k5"]["name"]=[];`, `$a=array_values($a);`} {
			t.Run(fmt.Sprintf("%d/%d", i, j), func(t *testing.T) {
				sort := []string{"usort", "uasort"}[j%2]
				p := checkedPlan(t, rows+change+sort+"($a,"+tc.callback+");return $a;", "fields.comparator", tc.valid)
				ref := sameExecution(t, p, php.Limits{}, nil)
				if j == 0 && ref.diagnostic != "" {
					t.Fatal(ref.diagnostic)
				}
				for _, steps := range []int64{ref.stats.Steps - 1, ref.stats.Steps * 3 / 4, ref.stats.Steps / 2, ref.stats.Steps} {
					sameExecution(t, p, php.Limits{MaxSteps: steps}, nil)
				}
				sameExecution(t, p, php.Limits{MaxDepth: 1}, nil)
				sameExecution(t, p, php.Limits{MaxMemory: ref.stats.MemoryCharged - 1}, nil)
			})
		}
	}
}

func TestMutationBudgets(t *testing.T) {
	const prefix = `class Counter {
        public int $value=5;
        public function advance(int $delta):int{
            $this->value += $delta;
            if ($this->value < 1) $this->value=3;
            if ($this->value >= 12) $this->value=8;
            return $this->value;
        }
    }
    $obj=new Counter;`
	in := make([]php.Value, 71)
	for i := range in {
		in[i] = php.Int(int64((i*17)%21 - 9))
	}
	items := php.List(in...)
	for j, src := range []string{
		`$s=0;foreach($items as $key=>$x) $s+=$obj->advance($x);return [$s,$obj->value,$x,$key];`,
		`$s=[1,2,3,4,5,6,7];foreach($items as $x) $s[]=$obj->ADVANCE($x);return [$s,$obj->value,$x];`,
		`$s=0;foreach($items as $x){ $s+=$obj->advance($x);$s-=$x; }return [$s,$obj->value];`,
	} {
		t.Run(fmt.Sprint(j), func(t *testing.T) {
			p := checkedPlan(t, prefix+src, "int.mutation", true)
			input := map[string]php.Value{"items": items}
			ref := sameExecution(t, p, php.Limits{}, input)
			if ref.diagnostic != "" {
				t.Fatal(ref)
			}
			// Include the public property after failure, before any further PHP
			// function calls. The last successful mutation may precede a
			// failing conditional write or a failing caller instruction.
			check := func(l php.Limits) {
				t.Helper()
				var snapshots [2]string
				for i := range snapshots {
					vm := php.New(php.WithLimits(l), php.WithOptimizations(i == 1))
					must(t, vm.Set("items", items))
					v, err := vm.Run(ctx, p)
					stats, e := vm.LastStats()
					must(t, e)
					var s strings.Builder
					fmt.Fprintf(&s, "%v|%+v|", err, stats)
					encode(v, &s)
					for _, name := range []string{"s", "x", "key"} {
						x, _ := vm.Get(name)
						encode(x, &s)
					}
					if o, ok := vm.Get("obj"); ok && o.Kind() == php.KindObject {
						x, e := vm.GetProperty(ctx, o, "value")
						must(t, e)
						encode(x, &s)
					}
					snapshots[i] = s.String()
				}
				if snapshots[0] != snapshots[1] {
					t.Fatalf("limits %+v baseline %s, fast %s", l, snapshots[0], snapshots[1])
				}
			}
			for step := int64(1); step <= ref.stats.Steps+1; step++ {
				check(php.Limits{MaxSteps: step})
			}
			for m := int64(1); m <= ref.stats.MemoryCharged+1; m += 31 {
				check(php.Limits{MaxMemory: m})
			}
			for _, depth := range []int{1, 2, 3} {
				check(php.Limits{MaxDepth: depth})
			}
			if j == 1 {
				for _, n := range []int{71, 72, 73, 74, 75, 76, 77, 78} {
					check(php.Limits{MaxArray: n})
				}
			}
		})
	}
}

func TestMutationGuards(t *testing.T) {
	const head = `class BaseCount {`
	const sum = `$s=0;foreach($items as $key=>$x) $s+=$obj->advance($x);return [$s,$obj->value,$x,$key];`
	const basic = `function advance($n){$this->value+=$n;return $this->value;}`
	const field = `public $value=10;`
	const end = `}$obj=new BaseCount;`
	for i, tc := range []struct {
		src      string
		eligible bool
	}{
		{head + field + basic + end + sum, true},
		{head + field + basic + end + `$s=&$obj->value;` + strings.TrimPrefix(sum, "$s=0;"), true},
		{head + field + basic + end + `$obj->value=&$x;` + sum, true},
		{head + field + basic + end + `unset($obj->value);` + sum, true},
		{head + field + basic + end + `$s=1;foreach($items as $x) $s+=$obj->advance(n:$x);return [$s,$obj->value];`, true},
		{head + field + basic + end + `$s=1;foreach($items as $x) $s+=$obj->advance($x,0);return [$s,$obj->value];`, true},
		{head + field + basic + end + `$s=1;foreach($items as $x) $s+=$obj->advance(bad:$x);return [$s,$obj->value];`, true},
		{head + field + `function advance($n){$this->value-=$n;if($this->value!==9)$this->value=4;return $this->value;}` + end + sum, true},
		{head + field + `function advance($n){$this->value*=$n;return $this->value;}` + end + sum, true},
		{head + `public int $value;` + basic + end + sum, true},
		{head + `public int $value=2;` + basic + end + sum, true},
		{head + `public readonly int $value;function __construct(){$this->value=5;}` + basic + end + sum, true},
		{head + `public static int $value=5;` + basic + end + sum, true},
		{head + `public $v=7;function __get($k){echo "g";return $this->v;}function __set($k,$x){echo "s";$this->v=$x;}` + basic + end + sum, true},
		{head + `private $value=1;` + basic + `}class DerivedCount extends BaseCount{public $value=9;}$obj=new DerivedCount;` + sum, true},
		{head + field + `}class DerivedCount extends BaseCount{` + basic + `}$obj=new DerivedCount;` + sum, true},
		{head + `private $value=1;}class DerivedCount extends BaseCount{` + basic + `}$obj=new DerivedCount;` + sum, true},
		{head + field + `private ` + basic + `function __call($k,$a){echo "X";return 1;}` + end + sum, true},
		{head + field + `function advance(&$n){$this->value+=$n;return $this->value;}` + end + sum, false},
		{head + field + `function advance($n){$this->value+=$n;echo "!";return $this->value;}` + end + sum, false},
		{head + field + `function advance($n){$this->value+=$n;if ($this->value>5) $this->other=7;return $this->value;}` + end + sum, false},
		{head + field + `function advance($n){$this->value+=$n;return $this->other;}` + end + sum, false},
		{head + field + `function advance($n){$this->value+=$n;if($this->value<5)$this->value=$n;return $this->value;}` + end + sum, false},
		{head + field + `function advance($n){$this->value+=$n;if($this->value%2)$this->value=1;return $this->value;}` + end + sum, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := checkedPlan(t, tc.src, "int.mutation", tc.eligible)
			for _, special := range []php.Value{php.Int(7), php.Float(0.25), php.String("11"), php.Int(1<<63 - 1), php.Int(-1 << 63), php.Null(), php.List(php.Int(1))} {
				in := make([]php.Value, 74)
				for j := range in {
					in[j] = php.Int(int64(j%3 + 1))
				}
				in[39] = special
				input := map[string]php.Value{"items": php.List(in...)}
				ref := sameExecution(t, p, php.Limits{}, input)
				sameExecution(t, p, php.Limits{MaxSteps: ref.stats.Steps - 1}, input)
				sameExecution(t, p, php.Limits{MaxMemory: ref.stats.MemoryCharged - 1}, input)
			}
		})
	}
}

// Vary values near batch boundaries, duplicate keys, numeric strings,
// missing columns, conditional rewrites and interruptions inside calls.
func FuzzStatefulPlans(f *testing.F) {
	sources := []string{
		`class A{public int $z=6;function add(int $n):int{
            $this->z+=$n;if($this->z<0)$this->z=1;if($this->z>99)$this->z=50;return $this->z;}}
        $o=new A();$s=0;foreach($items as $key=>$x)$s+=$o->add($x);return [$s,$o->z];`,
		`class A{private $z=11;function dec($n){
            $this->z-=$n;if($this->z==0)$this->z=10;return $this->z;}}
        $o=new A();$a=[];foreach($items as $x)$a[]=$o->dec($x);return $a;`,
		`$a=$items;usort($a,static fn(array $a,array $b):int=>($a[0]<=>$b[0])?:($b[1]<=>$a[1]));return $a;`,
		`$a=$items;uasort($a,fn($a,$b)=>($b[1]<=>$a[1])?:($a[0]<=>$b[0]));return $a;`,
		`function clampList($a){$last=0;$s=0;foreach($a as &$x){if($x>15||$x< -6)$x=$last;$s+=$x;$last=$x;}unset($x);return [$a[4],$s,$a[12]];}return clampList($items);`,
		`$n=7;$cb=static fn(int $x):int=>$x<=$n ? ($x-$n)*3 : 1;$s=0;foreach($items as $key=>$v)$s+=$cb($v);return [$s,$v,$key];`,
		`$s=0;foreach($items as $x){$v=match($x[0]){"0","-2"=>5,"02"=>7,default=>2};$s+=$x[1]*$v;}return [$s,$v,$x];`,
		`$s=0;foreach($items as $x){$v=match($x[0]){"1.5"=>1,"12","10"=>3,"x","2"=>7,"00","02"=>6,default=>8};$s+=$v;}return [$s,$v];`,
	}
	var progs []*php.Program
	for i, src := range sources {
		p, err := php.Compile(src)
		if err != nil {
			f.Fatal(err)
		}
		progs = append(progs, p)
		f.Add(uint8(i), uint16(0), []byte{0, 8, 7, 2, 3, 1, 12, 252})
		f.Add(uint8(i), uint16(537), []byte{9, 9, 3, 2, 1, 255, 255, 30})
	}
	f.Fuzz(func(t *testing.T, mode uint8, budget uint16, b []byte) {
		if len(b) == 0 || len(b) > 96 {
			return
		}
		labels := []string{"-2", "0", "1e1", "02", "2", "12", "x", "近", "\x00", "12b", "10", "-0", "1.5"}
		n := 16 + int(b[0]%60)
		items := make([]php.Value, n)
		for i := range items {
			j := int(b[i%len(b)])
			x := php.Int(int64(int8(j)))
			if i > 0 && i%7 == 0 {
				switch j {
				case 255:
					x = php.Int(1<<63 - 1)
				case 254:
					x = php.String("7")
				case 253:
					x = php.Float(2.5)
				case 252:
					x = php.Int(-1 << 63)
				}
			}
			if mode&2 != 0 {
				label := php.String(labels[j%len(labels)])
				if j == 251 {
					x = php.List(label)
				} else {
					x = php.List(label, x, php.Int(int64(i)))
				}
			}
			items[i] = x
		}
		input := map[string]php.Value{"items": php.List(items...)}
		p := progs[mode%4]
		ref := sameExecution(t, p, php.Limits{}, input)
		if budget != 0 && ref.stats.Steps > 1 {
			sameExecution(t, p, php.Limits{MaxSteps: int64(budget)%ref.stats.Steps + 1}, input)
		}
	})
}
