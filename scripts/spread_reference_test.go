//go:build phpref

package scripts_test

import (
	"context"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/internal/phpref"
)

func TestNativeUnpack(t *testing.T) {
	const script = `<?php
    function emitKeys($keys){
        foreach($keys as $i=>$key) yield $key=>$i+1;
    }
    function collectArgs(...$values){return $values;}
    function record($data){
        $s='';
        foreach($data as $k=>$v) $s.=(is_int($k)?'i':'s').$k.'='.$v.';';
        return $s;
    }
    $sets=[
        [], [1,2], [99,-5], ['key',3], ['foo','foo','bar'], ['07','7'],
        ['0','1','-1'], ['a','b','a'], ['','x'], ['x','2'], [false],
        [true], [null], [1.25], [[]], [new stdClass], ['-0','-2'], ['+2'],
        ['9223372036854775807','9223372036854775808'], ['-9223372036854775808'],
    ];
    $result='';
    foreach($sets as $keys) {
        foreach([0,1] as $method){
            $stream=emitKeys($keys);
            try {
                $a=$method===0?[10,...$stream,20]:collectArgs(...$stream);
                $result.=record($a);
            }catch(Throwable $e){$result.=get_class($e).':'.$stream->current();}
            $result.='|';
        }
    }
    return $result;`
	var want string
	if err := phpref.Run(t, `echo json_encode(require 'program.php',JSON_THROW_ON_ERROR);`, []byte(script), nil).Decode(&want); err != nil {
		t.Fatal(err)
	}
	p, err := php.Compile(script)
	if err != nil {
		t.Fatal(err)
	}
	image, err := p.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := php.LoadProgram(image)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []*php.Program{p, loaded} {
		for _, fast := range []bool{true, false} {
			got, err := php.New(php.WithOptimizations(fast)).Run(context.Background(), code)
			if err != nil || got != php.String(want) {
				t.Fatalf("fast=%t err=%v\nGo:  %v\nPHP: %v", fast, err, got, want)
			}
		}
	}
	t.Log("20 key sets x array/argument unpack match PHP 8.5, including exception class and suspension point")
}
