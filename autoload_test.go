package php_test

import (
	"context"
	"errors"
	"fmt"
	php "github.com/AliceSync/go-php"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPLQueue(t *testing.T) {
	for _, fast := range []bool{true, false} {
		m, err := php.CompileModules(map[string]string{
			"Item.php": `class Item {static function value(){return 17;}}`,
			"main.php": `
 $seen=[];
 $loader=function($type) use (&$seen) {
   $seen[]=$type;
   if ($type==='Item') { require_once $type.'.php'; }
 };
 $first=function($type) use (&$seen) {
   $seen[]='first';
   if (class_exists($type)) {throw new Exception('recursive lookup');}
 };
 spl_autoload_register($loader);
 spl_autoload_register($loader);
 spl_autoload_register(callback:$first,prepend:true);
 if (class_exists('Item',autoload:false) || spl_autoload_functions()!==[$first,$loader]) return 0;
 $name=Item::class;
 if ($seen!==[] || $name!=='Item') return 1;
 $a=Item::value();
 if ($seen!==['first','Item'] || !class_exists('\\ITEM',false)) return 2;
 if (!spl_autoload_unregister($first) || spl_autoload_unregister($first)) return 3;
 spl_autoload_call('Other');
 if ($seen!==['first','Item','Other']) return 4;
 try {spl_autoload_register('no_such_fn');} catch(TypeError $e) {return $a;}
 return 5;`,
		})
		must(t, err)
		vm := php.New(php.WithModules(m), php.WithOptimizations(fast))
		for i := 0; i < 3; i++ {
			v, e := vm.RunFile(ctx, "main.php")
			want(t, v, e, php.Int(17))
			must(t, vm.ResetForReuse())
			v, e = vm.Eval(ctx, `return spl_autoload_functions()===[] && !class_exists('Item');`)
			want(t, v, e, php.Bool(true))
		}
	}
}

func TestSPLCallableFormsAndExceptions(t *testing.T) {
	vm := php.New(php.WithFS(fstest.MapFS{
		"widget.php": {Data: []byte(`class Widget {}`)},
		"More.php":   {Data: []byte(`class More {}`)},
	}))
	v, e := vm.Eval(ctx, `
 class Registry {
   function __invoke($type) {if ($type==='Broken') throw new RuntimeException($type);}
   public static function find($type){if($type==='More') require_once './More.php';}
   function watch($type){global $events; $events[]=$type;}
 }
 $obj=new Registry;
 $events=[];
 spl_autoload_register($obj);
 spl_autoload_register([$obj,'watch']);
 spl_autoload_register([Registry::class,'find']);
 spl_autoload_register('Registry::FIND');
 if(count(spl_autoload_functions())!==3)return 1;
 try {new Broken;}catch(RuntimeException $e){$msg=$e->getMessage();}finally{$events[]='finally';}
 spl_autoload_register();
 $a=new Widget; $b=new More;
 return [$msg,$events,spl_autoload_unregister('Registry::find'),spl_autoload_unregister([$obj,'watch']),spl_autoload_unregister($obj)]
 ===['Broken',['finally','Widget','More'],true,true,true];`)
	want(t, v, e, php.Bool(true))
}

func TestSPLNativeAutoload(t *testing.T) {
	var saved *php.Call
	vm := php.New(php.WithFS(fstest.MapFS{
		"Code/HTTP.php": {Data: []byte(`namespace Code; class HTTP {public static function ok(){return 99;}}`)},
	}))
	must(t, vm.Register("load_type", func(c *php.Call, args []php.Value) (php.Value, error) {
		saved = c
		if len(args) != 1 || args[0].String() != `Code\HTTP` {
			return php.Null(), fmt.Errorf("unexpected name %v", args)
		}
		return c.RequireOnce("Code/HTTP.php")
	}))
	for _, which := range []string{"native", "variable", "callable"} {
		must(t, vm.Reset())
		_, e := vm.Eval(ctx, `spl_autoload_register('load_type');`)
		must(t, e)
		var v php.Value
		switch which {
		case "native":
			v, e = vm.Call(ctx, `\Code\HTTP::ok`)
		case "variable":
			v, e = vm.Eval(ctx, `$f='Code\\HTTP::ok';return $f();`)
		case "callable":
			v, e = vm.Eval(ctx, `return is_callable(['Code\\HTTP','ok'])? Code\HTTP::ok():0;`)
		}
		want(t, v, e, php.Int(99))
		if _, e := saved.RequireOnce("Code/HTTP.php"); e == nil {
			t.Fatal("expired call")
		}
	}
}

func TestSPLFallbacks(t *testing.T) {
	dirs := map[string]string{`Acme\Graph\`: "custom", `Acme\`: "src", "": "."}
	opt, err := php.PSR4(dirs)
	must(t, err)
	clear(dirs)
	vm := php.New(opt, php.WithFS(fstest.MapFS{
		"custom/Edge.php":    {Data: []byte(`namespace Acme\Graph; class Edge extends Node { use Tag; }`)},
		"src/Graph/Node.php": {Data: []byte(`namespace Acme\Graph; class Node implements \Shape {}`)},
		"Shape.php":          {Data: []byte(`interface Shape{}`)},
		"Acme/Graph/Tag.php": {Data: []byte(`namespace Acme\Graph;trait Tag {function id(){return 42;}}`)},
		"Flag.php":           {Data: []byte(`enum Flag {case On;}`)},
	}))
	v, e := vm.Eval(ctx, `
 function edges() {yield new Acme\Graph\Edge;}
 foreach(edges() as $edge) {$ok=$edge instanceof Shape && $edge->id()===42;}
 if(true) {class Leaf extends Acme\Graph\Node{}}
 return $ok && interface_exists('Shape') && !class_exists('Shape')
 && trait_exists('Acme\\Graph\\Tag') && !trait_exists('Flag',false) && enum_exists('Flag') && class_exists('Flag')
 && class_exists('Leaf',false) && !class_exists('../bad');`)
	want(t, v, e, php.Bool(true))
	for _, dirs := range []map[string]string{{"X": "."}, {`X\`: "../x"}, {"": "file://x"}, {"": "." + "/bad"}} {
		if _, e := php.PSR4(dirs); e == nil {
			t.Fatal(dirs)
		}
	}
}

func TestSPLLimits(t *testing.T) {
	for _, l := range []php.Limits{{MaxDepth: 8}, {MaxSteps: 48}, {MaxMemory: 1600}} {
		vm := php.New(php.WithLimits(l))
		_, e := vm.Eval(ctx, `spl_autoload_register(function($s){class_exists($s.'X');});
 try{new A;}catch(Throwable $e){return 3;}`)
		if !errors.Is(e, php.ErrLimit) {
			t.Fatalf("%+v %v", l, e)
		}
	}
}

func TestSPLMutationAndRetry(t *testing.T) {
	vm := php.New()
	v, e := vm.Eval(ctx, `
 function lateLoad($s){global $seen;$seen[]='late';}
 function firstLoad($s){global $seen;$seen[]='first';spl_autoload_unregister('firstLoad');spl_autoload_register('lateLoad');}
 $seen=[];spl_autoload_register('firstLoad');
 class_exists('Nope'); class_exists('Nope');
 return $seen===['first','late'];`)
	want(t, v, e, php.Bool(true))
}

func TestSPLCallbackFailureRetry(t *testing.T) {
	vm := php.New()
	v, e := vm.Eval(ctx, `$n=0;
 spl_autoload_register(function($s) use (&$n){
 if (++$n===1)throw new Exception('retry');
 if($s==='Again'){class Again{}}
 });
 try{new Again;}catch(Exception $e){}
 return class_exists('Again') && $n===2;`)
	want(t, v, e, php.Bool(true))
}

func TestSPLRejectsInvalidPathsBeforeFS(t *testing.T) {
	vm := php.New()
	var names []string
	must(t, vm.Bind("record_name", func(name string) { names = append(names, name) }))
	_, e := vm.Eval(context.Background(), `spl_autoload_register('record_name');
 class_exists('bad/path'); class_exists('a..b');class_exists('https://foo');class_exists('A\\B');`)
	must(t, e)
	if strings.Join(names, "|") != `A\B` {
		t.Fatal(names)
	}
}

func TestSPLDefaultExtensions(t *testing.T) {
	vm := php.New(php.WithFS(fstest.MapFS{"shop/line.class": {Data: []byte(`namespace Shop; class Line {}`)}}))
	v, e := vm.Eval(ctx, `try{spl_autoload('Shop\\Line','.class,/bad');}catch(ValueError){$caught=!class_exists('Shop\\Line',false);}
 spl_autoload('Shop\\Line',file_extensions:'.inc,.class');return $caught && class_exists('Shop\\Line',false);`)
	want(t, v, e, php.Bool(true))
}
