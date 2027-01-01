//go:build phpref

package php_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/AliceSync/go-php/internal/phpref"
)

// Pass a temporary from the factory, so a retained Go handle never
// adds a PHP owner. Match both the held and the dropped parent cases.
func TestNativeBuiltinArrayReferenceCachedOwners(t *testing.T) {
	count := 0
	for _, depth := range []int{1, 2, 8, 32} {
		var src strings.Builder
		src.WriteString("<?php " + cachedOwnerFunctions(depth) + "\n")
		cachedOwnerCases(func(key, drop, op, _ int) {
			fmt.Fprintf(&src, "echo empty_tail(empty_outer(%d),%d,%d),\"\\n\";\n", key, drop, op)
		})
		d := phpref.Run(t, `require 'program.php';`, []byte(src.String()), nil)
		cachedOwnerCases(func(key, drop, op, expected int) {
			var got int
			if err := d.Decode(&got); err != nil || got != expected {
				t.Fatalf("depth=%d key=%d drop=%d op=%d: PHP %d %v want %d", depth, key, drop, op, got, err, expected)
			}
			count++
		})
	}
	t.Logf("%d nested owner cases", count)
}

// Execute each entry from a fresh global scope. No generated user input
// is used in these nested include files or in the harness.
func TestNativeBuiltinArrayReferenceModules(t *testing.T) {
	files := map[string][]byte{}
	for name, body := range referenceModules() {
		files[name] = []byte("<?php " + body)
	}
	cases := referenceModuleCases()
	for _, tc := range cases {
		files["main.php"] = []byte("<?php " + tc.source)
		d := phpref.RunFiles(t, `echo json_encode(require 'main.php');`, files, nil)
		var ok bool
		if err := d.Decode(&ok); err != nil || !ok {
			t.Fatalf("PHP module %s: got %t, %v\n%s", tc.name, ok, err, tc.source)
		}
	}
	t.Logf("%d nested include cases", len(cases))
}

// Run only the literal programs reviewed in array_reference_test.go.
// Each has its own local scope and must satisfy the same strict assertions
// used by the offline suite.
func TestNativeBuiltinArrayReferences(t *testing.T) {
	cases := referenceCases()
	var src strings.Builder
	src.WriteString(`<?php
set_error_handler(static function($level, $message) use (&$warnings) {
    if ($level !== E_WARNING || (!str_contains($message, 'by unpacking a Traversable')
        && !str_contains($message, 'must be passed by reference, value given'))) {
        throw new ErrorException($message);
    }
    ++$warnings;
    return true;
});
`)
	for _, tc := range cases {
		src.WriteString("$warnings=0; $ok=(static function(){")
		src.WriteString(tc.source)
		src.WriteString("})(); echo json_encode(['ok'=>$ok,'warnings'=>$warnings],JSON_THROW_ON_ERROR),\"\\n\";\n")
	}
	d := phpref.Run(t, `require 'program.php';`, []byte(src.String()), nil)
	for _, tc := range cases {
		var got struct {
			OK       bool
			Warnings int
		}
		warnings := 0
		if tc.name == "unpack-iterator-temp" || tc.name == "unpack-iterator-builtin" {
			warnings = 1
		}
		if strings.HasPrefix(tc.name, "writer/") && strings.HasSuffix(tc.name, "/detached") {
			warnings = 3
		}
		if err := d.Decode(&got); err != nil || !got.OK || got.Warnings != warnings {
			t.Fatalf("PHP reference %s: got %+v, %v\n%s", tc.name, got, err, tc.source)
		}
	}
	t.Logf("%d array reference cases", len(cases))
}
