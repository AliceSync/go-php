//go:build phpref

package scripts_test

import (
	"context"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/internal/phpref"
)

// No text or filename supplied by the caller is interpolated into PHP.
func TestNativeImports(t *testing.T) {
	const code = `<?php
namespace Model {
    class Record { public static function read(){return 7;} }
    function countRows(){return 11;}
    function adjust($x){return $x+2;}
    const LIMIT=17, SMALL=3;
}
namespace Model\Sub {
    class Price { public static function get(){return 21;} }
    function quote($x){return 4*$x;}
}
namespace Client {
    use \Model\{Record as Shared, function countRows as shared, const LIMIT as Shared,
        Sub as Rates, Sub\Price as PriceTag, function Sub\quote,};
    use function \Model\{adjust as bump, countRows,};
    use const Model\{LIMIT as MaxSize, SMALL as maxsize,};
    $a=SHARED::read()+sHared()+Shared+Rates\Price::get()+PriceTag::get();
    $b=quote(bump(countRows()))+MaxSize+maxsize;
    $v=$a.':'.$b.':'.Shared::class.':'.Rates\Price::class;
}
namespace NextPart {
    use Model\{Sub\Price as Shared};
    return $v.':'.Shared::class;
}`
	var expected string
	if err := phpref.Run(t, `echo json_encode(require 'program.php', JSON_THROW_ON_ERROR);`, []byte(code), nil).Decode(&expected); err != nil {
		t.Fatal(err)
	}
	p, err := php.CompileFile("program.php", code)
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
	for _, program := range []*php.Program{p, loaded} {
		for _, fast := range []bool{true, false} {
			v, err := php.New(php.WithOptimizations(fast)).Run(context.Background(), program)
			if err != nil || v != php.String(expected) {
				t.Fatalf("fast=%v %v %v expected %q", fast, v, err, expected)
			}
		}
	}
	t.Logf("mixed, typed and aliased group imports: %q", expected)
}
