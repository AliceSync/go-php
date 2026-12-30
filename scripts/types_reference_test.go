//go:build phpref

package scripts_test

import (
	"context"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/internal/phpref"
)

func TestNativeTypes(t *testing.T) {
	const code = `<?php
namespace Domain {
    interface Feed {}
    interface Writable {}
    interface Event {}
    class Item implements Feed,Writable {}
    class Snapshot implements Feed {}
    class Record implements Event {}
    trait Identity {
        const SOURCE=__TRAIT__, CONSUMER=__CLASS__, METHOD=__METHOD__;
        public self $other;
        function trace($v=__METHOD__){
            $f=static
                function() {
                    $g=fn()=>__FUNCTION__;
                    return __CLASS__.'|'.__TRAIT__.'|'.__METHOD__.'|'.$g();
                };
            return $v.'|'.__CLASS__.'|'.__FUNCTION__.'|'.$f();
        }
    }
    class Left extends Item {use Identity;}
    class Right extends Item {use Identity;}
}
namespace App {
    use Domain\{Feed as F, Writable as W, Event, Left, Right, Record, Snapshot};
    function callIt(F&W &$arg):W&F{return $arg;}
    function countIt((F&W)|Event|null ...$values):int{return count($values);}
    function decimals((F&W)|int|float $x){return $x;}
    class Queue {
        public static F&W $last;
        public const int|(F&W) SIZE=7;
        function __construct(public readonly Event|(W&F) $top) {}
        function read():(F&W)|Event {return $this->top;}
        function invalid():F&W {return new Snapshot;}
    }
    $l=new Left; $r=new Right;
    $l->other=$l; Queue::$last=$r;
    $q=new Queue($l);
    $v=$l->trace().'|'.Right::SOURCE.'|'.Right::CONSUMER.'|'.Right::METHOD.'|';
    $v.=(int)(callIt($l)===$q->read()).countIt($l,null,new Record,key:$r).Queue::SIZE;
    $v.='|'.(int)(decimals("7.5")===7.5).(int)(decimals("7")===7);
    try{$l->other=$r;}catch(\TypeError $e){$v.=(int)($l->other===$l);}
    try{Queue::$last=new Snapshot;}catch(\TypeError $e){$v.=(int)(Queue::$last===$r);}
    try{new Queue(new Snapshot);}catch(\TypeError $e){$v.='x';}
    try{$q->invalid();}catch(\TypeError $e){$v.='y';}
    try{countIt($l,new Snapshot);}catch(\TypeError $e){$v.='z';}
    return $v;
}`
	var expected string
	if err := phpref.Run(t, `echo json_encode(require 'program.php', JSON_THROW_ON_ERROR);`, []byte(code), nil).Decode(&expected); err != nil {
		t.Fatal(err)
	}
	mods, err := php.CompileModules(map[string]string{"program.php": code})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := mods.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := php.LoadModules(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []*php.Modules{mods, loaded} {
		proj, err := m.Prepare(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, fast := range []bool{true, false} {
			vm := php.New(php.WithProject(proj), php.WithOptimizations(fast))
			for i := 0; i < 2; i++ {
				got, err := vm.RunFile(context.Background(), "program.php")
				if err != nil || got != php.String(expected) {
					t.Fatalf("opcode=%v fast=%v pass=%d: %v, %v, want %q", m == loaded, fast, i, got, err, expected)
				}
				if err = vm.ResetForReuse(); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	t.Logf("intersections, DNF and lexical constants matched %q", expected)
}
