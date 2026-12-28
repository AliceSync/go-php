package rules

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"unicode/utf8"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

// Run accepts only an exact ID from the catalog. No PHP values or VM
// handles escape the lease. The result is freshly encoded on every call.
func (s *Suite) Run(ctx context.Context, id string) (json.RawMessage, pool.Report, error) {
	input, ok := s.jobs[id]
	if !ok {
		return nil, pool.Report{}, ErrUnknown
	}
	var result json.RawMessage
	report, err := s.workers.Run(ctx, input, func(v php.Value) error {
		var e error
		result, e = encode(v)
		return e
	})
	if err != nil {
		return nil, report, err
	}
	return result, report, nil
}

var errResult = errors.New("unexpected PHP example result")

// The contract is one ordered record with UTF-8 string keys and values
// consisting of integers, strings or packed lists, at most two lists deep.
// Do not turn a mixed-key PHP array into a JSON object and lose key types.
func encode(v php.Value) (json.RawMessage, error) {
	if v.Kind() != php.KindArray || v.Len() == 0 || v.Len() > 16 {
		return nil, errResult
	}
	dst := make([]byte, 1, 160)
	dst[0] = '{'
	budget := 256
	for i := 0; i < v.Len(); i++ {
		pair, _ := v.PairAt(i)
		if pair.Key.Kind() != php.KindString {
			return nil, errResult
		}
		if i > 0 {
			dst = append(dst, ',')
		}
		var err error
		dst, err = field(dst, pair.Key, 0, &budget)
		if err != nil {
			return nil, err
		}
		dst, err = field(append(dst, ':'), pair.Value, 2, &budget)
		if err != nil {
			return nil, err
		}
	}
	return append(dst, '}'), nil
}

func field(dst []byte, v php.Value, depth int, budget *int) ([]byte, error) {
	*budget -= 1
	if *budget < 0 {
		return nil, errResult
	}
	switch v.Kind() {
	case php.KindInt:
		return strconv.AppendInt(dst, v.Int(), 10), nil
	case php.KindString:
		s := v.String()
		if len(s) > 128 || !utf8.ValidString(s) {
			return nil, errResult
		}
		// Plain printable ASCII can be copied verbatim between quotes.
		// Let encoding/json handle all escapes, HTML delimiters and UTF-8.
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c < ' ' || c > '~' || c == '\\' || c == '"' || c == '<' || c == '>' || c == '&' {
				b, err := json.Marshal(s)
				return append(dst, b...), err
			}
		}
		dst = append(dst, '"')
		dst = append(dst, s...)
		return append(dst, '"'), nil
	case php.KindArray:
		if depth == 0 || v.Len() > *budget {
			return nil, errResult
		}
		dst = append(dst, '[')
		for i := 0; i < v.Len(); i++ {
			p, _ := v.PairAt(i)
			if p.Key != php.Int(int64(i)) {
				return nil, errResult
			}
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = field(dst, p.Value, depth-1, budget)
			if err != nil {
				return nil, err
			}
		}
		return append(dst, ']'), nil
	}
	return nil, errResult
}
