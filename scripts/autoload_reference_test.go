//go:build phpref

package scripts_test

import (
	"context"
	"testing"
	"testing/fstest"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/internal/phpref"
)

// Compare observable order, late declarations, once identity, type probes
// and exception chains. Only these fixed project-owned sources reach PHP.
func TestNativeAutoload(t *testing.T) {
	files := map[string]string{
		"main.php": `<?php
 $log='';
 $check=function($c) use (&$log) {
   $log.='['.$c.']';
   if(class_exists($c)) throw new Exception('recursive');
 };
 $load=function($c) use (&$log) {
   $log.=$c;
   if($c==='BaseType') require_once 'base.php';
   if($c==='Contract') require_once 'contract.php';
   if($c==='Price') require_once 'price.php';
   if($c==='Problem') throw new RuntimeException('missing',7);
 };
 spl_autoload_register($load);
 spl_autoload_register($load);
 spl_autoload_register($check,prepend:true);
 $log.=count(spl_autoload_functions());
 $log.=intval(class_exists('BaseType',false));
 class Derived extends BaseType {}
 $log.=(new Derived)->id();
 $log.=intval(interface_exists('Contract'));
 $log.=intval(include_once './contract.php');
 $log.=Price::get();
 spl_autoload_unregister($check);
 try {
   try {new Problem;} finally { throw new Exception('wrap',99); }
 } catch(Throwable $e){$log.=$e->getCode().$e->getPrevious()->getCode();}
 try{include 'syntax.php';}catch(ParseError $e){$log.='parse';}
 $log.=count(spl_autoload_functions());
 return $log;`,
		"base.php":     `<?php class BaseType implements Contract {function id(){return 34;}}`,
		"contract.php": `<?php interface Contract {function id();}`,
		"price.php":    `<?php class Price {static function get(){return 21;}}`,
		"syntax.php":   `<?php return +;`,
	}
	sources := map[string][]byte{}
	for name, s := range files {
		sources[name] = []byte(s)
	}
	var want string
	if err := phpref.RunFiles(t, `echo json_encode(require 'main.php',JSON_THROW_ON_ERROR);`, sources, nil).Decode(&want); err != nil {
		t.Fatal(err)
	}
	virtual := fstest.MapFS{}
	for n, b := range sources {
		virtual[n] = &fstest.MapFile{Data: b}
	}
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(fast), php.WithFS(virtual))
		got, err := vm.RunFile(context.Background(), "main.php")
		if err != nil || got != php.String(want) {
			t.Fatalf("fast=%t got %v %v, PHP 8.5 returned %q", fast, got, err, want)
		}
	}
	t.Logf("PHP 8.5 and both interpreter modes returned %q", want)
}
