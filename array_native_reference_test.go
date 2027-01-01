//go:build phpref

package php_test

import (
	"strings"
	"testing"

	"github.com/AliceSync/go-php/internal/phpref"
)

// Run only the literal programs reviewed in array_reference_test.go.
// Each has its own local scope and must satisfy the same strict assertions
// used by the offline suite.
func TestNativeBuiltinArrayReferences(t *testing.T) {
	cases := referenceCases()
	var src strings.Builder
	src.WriteString(`<?php
set_error_handler(static function($level, $message) use (&$warnings) {
    if ($level !== E_WARNING || !str_contains($message, 'by unpacking a Traversable')) {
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
		if err := d.Decode(&got); err != nil || !got.OK || got.Warnings != warnings {
			t.Fatalf("PHP reference %s: got %+v, %v\n%s", tc.name, got, err, tc.source)
		}
	}
	t.Logf("%d array reference cases", len(cases))
}
