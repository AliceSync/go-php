//go:build phpref

package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/AliceSync/go-php/internal/phpref"
)

// Run only the fixed snippets from catalog.go. Use distinct files to give
// each snippet local variable scope, including its own autoload callbacks.
func TestNativeBuiltinManual(t *testing.T) {
	testManual(t, false)
}
func TestNativeBuiltinManualMB(t *testing.T) {
	testManual(t, true)
}

func testManual(t *testing.T, mb bool) {
	files := map[string][]byte{}
	var cases []example
	var names []string
	for _, g := range catalog {
		for _, e := range g.rows {
			if strings.Contains(strings.ToLower(e.source()), "mb_") != mb {
				continue
			}
			i := len(cases)
			files[fmt.Sprintf("demo%c%c.php", 'a'+i/26, 'a'+i%26)] = []byte("<?php " + e.source())
			cases = append(cases, e)
			names = append(names, e.name())
		}
	}
	data, err := json.Marshal(names)
	if err != nil {
		t.Fatal(err)
	}
	const harness = `
    set_include_path('.');
    $names=json_decode(stream_get_contents(STDIN),true,512,JSON_THROW_ON_ERROR);
    $run=static function($file){return require $file;};
    foreach(glob("demo*.php") as $i=>$file){
        $params=[];
        foreach((new ReflectionFunction($names[$i]))->getParameters() as $p){
            $params[]=($p->isVariadic()?"...":"").($p->isPassedByReference()?"&":"")."$".$p->getName();
        }
        try{$status=$run($file)===true?"ok":"wrong value";}
        catch(Throwable $e){$status=get_class($e);}
        echo json_encode([$status,$params]),"\n";
        foreach(spl_autoload_functions() as $f)spl_autoload_unregister($f);
    }`
	run := phpref.RunFiles
	if mb {
		run = phpref.RunFilesMB
	}
	decoder := run(t, harness, files, data)
	fields := regexp.MustCompile(`(?:\.\.\.)?&?\$[a-z0-9_]+`)
	for _, e := range cases {
		var status string
		var params []string
		result := [2]any{&status, &params}
		if err := decoder.Decode(&result); err != nil {
			t.Fatalf("%s: %v", e.name(), err)
		}
		got := fields.FindAllString(e.signature, -1)
		if status != "ok" || !slices.Equal(got, params) {
			t.Errorf("%s: %s, parameters %v, PHP %v", e.name(), status, got, params)
		}
	}
	t.Logf("%d PHP 8.5 manual examples and signatures", len(cases))
}
