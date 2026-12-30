package php

import (
	"context"
	"encoding/binary"
	"errors"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

func TestStringBuiltins(t *testing.T) {
	for _, tt := range []struct {
		src  string
		want Value
	}{
		{`return strlen(string:"A中🙂");`, Int(8)},
		{`return mb_strlen(encoding:null,string:"A中🙂");`, Int(3)},
		{`return mb_strlen("A中🙂","8bit");`, Int(8)},
		{`return mb_strlen("é🇨🇳");`, Int(4)},
		{`return mb_strlen(123,"Utf8");`, Int(3)},
		{`return mb_substr("中A🙂B",-3,-1);`, String("A🙂")},
		{`return mb_substr(encoding:'UTF-8',string:"中A🙂B",start:-2);`, String("🙂B")},
		{`return mb_substr("A中🙂B",-PHP_INT_MAX,PHP_INT_MAX);`, String("A中🙂B")},
		{`return mb_substr("A中🙂B",0,-PHP_INT_MAX);`, String("")},
		{`return mb_substr("\xff\xfe\x41\x00\x3d\xd8\x00\xde",1,1,"UTF-16");`, String("\xd8\x3d\xde\x00")},
		{`return mb_substr("\x00\xd8\x00\xdc\x30",0,null,"UTF-16LE");`, String("\x00\xd8\x00\xdc?\x00")},
		{`return mb_substr("\xfe\xff\xd8\x00\x00b",0,null,"UTF-16BE");`, String("\xfe\xff\x00?\x00b")},
		{`return mb_substr("1234567",-1,null,"UCS-2");`, String("567")},
		{`return mb_substr("1234567",1,PHP_INT_MAX,"UTF-32");`, String("567")},
		{`return substr("A中🙂B",offset:-5,length:4);`, String("🙂")},
		{`return substr("A中🙂B",1,1);`, String("\xe4")},
		{`return substr("ABC",PHP_INT_MIN,PHP_INT_MAX);`, String("ABC")},
		{`return strpos("中0中","中",-3);`, Int(4)},
		{`return strpos("abc","",3);`, Int(3)},
		{`return strpos("abc","d");`, Bool(false)},
		{`return str_contains("中a","")&&str_starts_with(needle:"中",haystack:"中a")&&str_ends_with("中a","a");`, Bool(true)},
		{`return strtolower("ÖAb中C").strtoupper("öÄòA2ßz");`, String("Öab中cöÄòA2ßZ")},
		{`class Key{function __toString():string{return "中A";}} return mb_strlen(new Key);`, Int(2)},
		{`return mb_strlen("\x81\x30\x81\x30\x81A","GB18030");`, Int(2)},
	} {
		v, e := New().Eval(context.Background(), tt.src)
		if e != nil || v != tt.want {
			t.Errorf("%s got %v (%v), want %v", tt.src, v, e, tt.want)
		}
	}
	for src, want := range map[string]ErrorKind{
		`declare(strict_types=1); strlen(4);`: "TypeError", `declare(strict_types=1);mb_strlen(4);`: "TypeError", `mb_strlen([]);`: "TypeError",
		`mb_strlen("x","something");`: "ValueError", `mb_strlen("x","");`: "ValueError", `mb_strlen("x","UTF_8");`: "ValueError",
		`mb_substr("abc",PHP_INT_MIN);`: "ValueError", `mb_substr("a",0,PHP_INT_MIN);`: "ValueError",
		`mb_substr("abc",PHP_INT_MIN,0,[]);`: "TypeError",
		`mb_substr("a",0,1,"gbk");`:          "ValueError", `substr(length:2,string:"s");`: "ArgumentCountError",
		`strpos("a","",2);`: "ValueError", `strpos("a","b",PHP_INT_MIN);`: "ValueError", `str_contains([],"a");`: "TypeError",
	} {
		_, e := New().Eval(context.Background(), src)
		if !errors.Is(e, want) {
			t.Errorf("%s: %v, want %v", src, e, want)
		}
	}
}

func TestFunctionExists(t *testing.T) {
	for _, fast := range []bool{false, true} {
		vm := New(WithOptimizations(fast))
		callable := func(*Call, []Value) (Value, error) { return Int(7), nil }
		const script = `namespace Rules;
			function Apply(){return 8;}
			spl_autoload_register(function($class){throw new \Exception('no autoload');});
			return [function_exists('apply'),function_exists('Rules\\Apply'),function_exists(function:'\\RULES\\apply'),
				function_exists('Missing::run'),function_exists('mb_strlen'),function_exists('Host\\Fee'),function_exists('json_validate'),
				function_exists('strlen'),function_exists('other'),function_exists('function_exists')];`
		if err := vm.Register("Host\\Fee", callable); err != nil {
			t.Fatal(err)
		}
		v, err := vm.Eval(context.Background(), script)
		if err != nil {
			t.Fatal(err)
		}
		want := []bool{false, true, true, false, true, true, true, true, false, true}
		if v.Len() != len(want) {
			t.Fatal(v)
		}
		for i, w := range want {
			x, ok := v.Lookup(Int(int64(i)))
			if !ok || x != Bool(w) {
				t.Fatalf("item %d: got %v, want %v", i, x, w)
			}
		}
		if err := vm.Register("FuNcTiOn_ExIsTs", callable); err == nil {
			t.Fatal("replaced builtin")
		}
		if err := vm.ResetForReuse(); err != nil {
			t.Fatal(err)
		}
		long := strings.Repeat("PHp", 16000)
		if err := vm.Register(long, callable); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]bool{"Rules\\Apply": false, "\\HOST\\Fee": true, "\\strlen": true, "\\\\strlen": false, "strlen\x00": false, "\\": false, "\\" + long: true, strings.ToLower(long): true} {
			got, err := vm.Call(context.Background(), "function_exists", String(name))
			if err != nil || got != Bool(want) {
				t.Fatalf("name %.50q: %v %v", name, got, err)
			}
		}
	}
}

func TestASCIICase(t *testing.T) {
	vm := New()
	var sequence [256]byte
	for i := range sequence {
		sequence[i] = byte(i)
	}
	for _, fn := range []string{"strtolower", "strtoupper"} {
		first := byte('A')
		if fn == "strtoupper" {
			first = 'a'
		}
		for offset := 0; offset < 64; offset++ {
			for _, size := range []int{1, 7, 8, 9, 31, 32, 33, 64, 127, 128, 129, 191, 192, 193, 256, 767, 768, 769, 2048, 4095, 32768} {
				s := strings.Repeat("!", offset) + strings.Repeat(string(sequence[:]), 1+size/256)[:size]
				data := []byte(s)
				for i, c := range data {
					if c >= first && c < first+26 {
						data[i] ^= 0x20
					}
				}
				got, e := vm.Call(context.Background(), fn, String(s))
				if e != nil || got != String(string(data)) {
					t.Fatalf("%s offset %d size %d: %.60x %v", fn, offset, size, got.String(), e)
				}
			}
		}
	}
}

func TestCaseAfterLongUnchangedPrefix(t *testing.T) {
	vm := New()
	blank := strings.Repeat("\x00^.\xff0:!@", 12000)
	for _, fn := range []string{"strtolower", "strtoupper"} {
		first := byte('A')
		if fn == "strtoupper" {
			first = 'a'
		}
		for _, start := range []int{31, 32, 33, 255, 256, 257, 511, 512, 513, 1024, 4095, 4096, 4097, 32767, 32768, 32769, 65536, 65537} {
			for _, x := range []byte{0, first - 1, first, first + 25, first + 26, first + 128, 0xff} {
				b := []byte(blank[:start+67])
				b[start] = x
				s := String(string(b))
				var memory int64
				if x >= first && x < first+26 {
					b[start] ^= 32
					memory = int64(len(b))
				}
				v, err := vm.Call(context.Background(), fn, s)
				if err != nil || v != String(string(b)) {
					t.Fatalf("%s first difference near %d, byte %x: %v", fn, start, x, err)
				}
				stats, err := vm.LastStats()
				if err != nil || stats.MemoryCharged != memory {
					t.Fatal(fn, start, x, stats, err)
				}
			}
		}
	}
}

func TestMultibyteBoundaries(t *testing.T) {
	for _, enc := range []string{strings.Repeat("A", 65), "UTF-8\x00ASCII"} {
		_, err := New().Call(context.Background(), "mb_strlen", String("abc"), String(enc))
		var ex *Error
		if !errors.As(err, &ex) || ex.Kind != "ValueError" {
			t.Fatalf("encoding %q: %v", enc, err)
		}
	}
	ctx := context.Background()
	vm := New()
	for _, tc := range []struct {
		enc, s string
		n      int
	}{
		{"UTF-8", "\xed\xa0\x80", 3}, {"UTF-8", "\xe1\x80\x41", 2}, {"UTF-8", "\xf0\x90\x80", 1}, {"8bit", "\x80", 1},
		{"UTF-16", "\xfe\xff\xd8\x00\xdc\x00", 1}, {"UTF-16LE", "\x00\xd8\x00\xdc\x00", 2}, {"utf-16be", "\xd8\x00\x00", 2},
		{"UTF-32", "\x00\x00\x00\x41\x80", 1}, {"ucs2", "\x80", 0}, {"GBK", "\xd6\xd0A\xb9\xfa", 3},
		{"gb18030", "\x81\x30\x81\x30", 1}, {"gb18030", "\xe4\x30\x81\x30", 2}, {"Big5", "\xc8\x80\x80\x81", 3},
		{"BIG5", "\xc8\xa1\xa1", 2}, {"SJIS", "\x81\x40\x81\x40", 2}, {"Shift_JIS", "\xf0A", 2}, {"CP932", "\xf0A", 1}, {"gb2312", "\xaa\xa1\x40", 2},
	} {
		v, err := vm.Call(ctx, "mb_strlen", String(tc.s), String(tc.enc))
		if err != nil || v != Int(int64(tc.n)) {
			t.Errorf("%s %x: %v %v", tc.enc, tc.s, v, err)
		}
	}
	got, err := vm.Call(ctx, "mb_substr", String("\xe1\x80\x41\xff"), Int(0))
	if err != nil || got != String("?A?") {
		t.Fatal(got, err)
	}
	if _, err = New(WithLimits(Limits{MaxSteps: 16})).Call(ctx, "mb_strlen", String(strings.Repeat("a", 1<<16))); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	if _, err = New(WithLimits(Limits{MaxMemory: 128})).Call(ctx, "strtoupper", String(strings.Repeat("a", 1<<16))); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}

func TestSubstringBoundaries(t *testing.T) {
	vm := New()
	for _, unit := range []string{"A", "🙂", "测试abc✨", "a\xee\x80x", "a\xc0\x80b", "中\xff\xff\xf0\x80", "é✈︎\u2028"} {
		text := strings.Repeat(unit, 65536/len(unit)) + "abc"
		// Build an independent list of PHP's character boundaries and
		// normalized replacement bytes. Exercise offsets beyond the end.
		var norm strings.Builder
		count := 0
		for s := text; s != ""; {
			n, ok := mbRune(s)
			if ok {
				norm.WriteString(s[:n])
			} else {
				norm.WriteByte('?')
			}
			s = s[n:]
			count++
		}
		chars := []rune(norm.String())
		if len(chars) != count {
			t.Fatal("normalization")
		}
		for _, span := range [][2]int64{{0, 0}, {0, 1}, {1, 8}, {7, 4137}, {256, 32767}, {4095, 100000}, {-1, 5}, {-12, 4}, {-4096, -2}, {-4097, 256}, {int64(count), 2}, {int64(count + 100), 30}, {0, -9}, {-100000, -1}, {-6, -20}, {int64(count - 1), 5}} {
			lo, hi := substringRange(len(chars), span[0], span[1])
			want := string(chars[lo:hi])
			got, e := vm.Call(context.Background(), "mb_substr", String(text), Int(span[0]), Int(span[1]))
			if e != nil || got != String(want) {
				t.Fatalf("unit %x span %v got %.60x (%v) want %.60x", unit, span, got.String(), e, want)
			}
		}
	}
}

func checkScan(t testing.TB, s string) {
	t.Helper()
	r := run{ctx: context.Background()}
	n := r.utf8Length(s)
	i, count := countUTF8Blocks(s, 0)
	if i < 0 || i > len(s) || !utf8.ValidString(s[:i]) || utf8.RuneCountInString(s[:i]) != count {
		t.Fatalf("invalid prefix %d/%d runes %d %.80x", i, len(s), count, s)
	}
	i, count = countUTF8Vectors(s, 0)
	if i < 0 || i > len(s) || !utf8.ValidString(s[:i]) || utf8.RuneCountInString(s[:i]) != count {
		t.Fatalf("invalid portable prefix %d/%d runes %d %.80x", i, len(s), count, s)
	}
	skipped, runes := countMBBlocks(s)
	vectorEnd, vectorCount := countMBVectors(s)
	if vectorEnd < 0 || vectorEnd > len(s) || vectorEnd == 0 && vectorCount != 0 {
		t.Fatalf("mb vector counts %d/%d of %d", vectorEnd, vectorCount, len(s))
	}
	words, total := countMBWords(s)
	if words < 0 || words > len(s) || total < 0 || total > words || words == 0 && total != 0 {
		t.Fatalf("mb words counts %d/%d of %d", words, total, len(s))
	}
	if skipped < 0 || skipped > len(s) {
		t.Fatal(skipped)
	}
	expected, at := 0, 0
	for rest := s; len(rest) > 0; expected++ {
		// Reference the standard decoder independently of the VM table.
		ch, k := utf8.DecodeRuneInString(rest)
		if ch == utf8.RuneError && k == 1 {
			k = 0
			for k < len(rest) && k < 3 && !utf8.FullRuneInString(rest[:k+1]) {
				k++
			}
			k = max(1, k)
		}
		if skipped > 0 && at < skipped && at+k >= skipped && (at+k != skipped || expected+1 != runes) {
			t.Fatalf("mbstring skipped %d (%d chars), expected %d (%d) for %.80x", skipped, runes, at+k, expected+1, s)
		}
		if at < vectorEnd && at+k >= vectorEnd && (at+k != vectorEnd || expected+1 != vectorCount) {
			t.Fatalf("mb vectors skipped %d (%d chars) vs %d (%d) for %.80x", vectorEnd, vectorCount, at+k, expected+1, s)
		}
		if words > 0 && at < words && at+k >= words && (at+k != words || expected+1 != total) {
			t.Fatalf("mb words skipped %d (%d chars) vs %d (%d) for %.80x", words, total, at+k, expected+1, s)
		}
		at += k
		rest = rest[k:]
	}
	if n != expected {
		t.Fatalf("got %d want %d for %.80x", n, expected, s)
	}
	for _, mask := range []byte{jsonSpecial, jsonSpecial | jsonUnescapedSlashes | jsonEscapeLines, jsonSpecial | jsonHexTag | jsonHexAmp | jsonHexApos, jsonSpecial | jsonShort} {
		plain := 0
		for plain < min(len(s), 32768) && jsonASCII[s[plain]]&mask == 0 {
			plain++
		}
		if got := plainJSON(s, mask); got != plain {
			t.Fatalf("mask %x: plain %d, want %d for %.80x", mask, got, plain, s)
		}
		u := 0
		for u < min(len(s), 32768) {
			c, width := utf8.DecodeRuneInString(s[u:])
			if width == 1 && jsonASCII[s[u]]&mask != 0 || mask&jsonEscapeLines != 0 && (c == '\u2028' || c == '\u2029') {
				break
			}
			u += width
		}
		if mask&(jsonHexTag|jsonHexAmp|jsonHexApos) == 0 && len(s) <= stringWindow {
			n, chars := countUTF8Vectors(s, mask)
			if n < 0 || n > u || !utf8.ValidString(s[:n]) || utf8.RuneCountInString(s[:n]) != chars {
				t.Fatalf("unsafe vector prefix %d (%d chars), limit %d mask %x %.80x", n, chars, u, mask, s)
			}
		}
		if got := unicodeJSON(s, mask); got != u {
			t.Fatalf("mask %x: unicode %d, want %d for %.80x", mask, got, u, s)
		}
	}
	for _, slash := range []bool{true, false} {
		pos := plainJSONBlocks(s, slash)
		if pos < 0 || pos > len(s) {
			t.Fatal(pos)
		}
		for j := range pos {
			c := s[j]
			if c < 32 || c >= 128 || c == '"' || c == '\\' || slash && c == '/' {
				t.Fatalf("scan crossed byte %x at %d", c, j)
			}
		}
	}
}

// Long runs of four-byte characters maximize the number of valid
// continuations. Check window boundaries with partial final prefixes.
func TestDenseUTF8Windows(t *testing.T) {
	for _, unit := range []string{"😄", "\U0010ffff", "\U00010000", "\xf0\x9f\x82!", "茶😘", "x\xed\x9f\xbf\xf4\x8f\xbf\xbf"} {
		fill := strings.Repeat(unit, 32769/len(unit)+1)
		for _, size := range []int{255, 256, 257, 511, 512, 513, 32767, 32768, 32769} {
			for align := range 8 {
				checkScan(t, strings.Repeat("a", align)+fill[:size-align])
			}
		}
	}
}

func TestScanBoundaries(t *testing.T) {
	for _, c := range []string{"a", "é", "中", "🙂", "\xe0\x80\x80", "\xed\xa0\x80", "\xf4\x90\x80\x80", "\xf0\x80\x80\x80", "\xc0\x80", "\xf5\x80\x80\x80", "\xff", "\"", "\\", "/", "\n", "\u2028", "\u2029", "\u2060", "<", "&", "'"} {
		for i := 0; i < 65; i++ {
			checkScan(t, strings.Repeat("a", i)+c+strings.Repeat("中😀a", 32))
			checkScan(t, strings.Repeat("a", 32736+i)+c+strings.Repeat("x", 64))
		}
	}
	random := rand.New(rand.NewSource(783))
	for range 512 {
		var s strings.Builder
		for range 256 {
			if random.Intn(80) == 0 {
				s.WriteByte(byte(random.Intn(256)))
				continue
			}
			s.WriteRune(rune(random.Intn(utf8.MaxRune + 1)))
		}
		checkScan(t, s.String())
	}
}

func FuzzTextScan(f *testing.F) {
	for _, s := range []string{"", "lightweight", "中🙂éñ™", strings.Repeat("☺", 42), strings.Repeat("中🤔a", 256) + "\u2028", strings.Repeat("x", 4095) + "\u2029", "abc\xffz\xe1\x80\x41", strings.Repeat("x", 30) + "\xf0\x90\x80"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) <= 65536 {
			checkScan(t, s)
			// Transform arbitrary binary data in both directions.
			r := run{ctx: context.Background(), memory: 1 << 20, steps: 1 << 20}
			for _, upper := range []bool{false, true} {
				first := byte('A')
				if upper {
					first = 'a'
				}
				got := r.asciiCase(String(s), s, upper).String()
				if len(got) != len(s) {
					t.Fatal("size changed")
				}
				for i := 0; i < len(s); i++ {
					c := s[i]
					if c-first < 26 {
						c ^= 0x20
					}
					if got[i] != c {
						t.Fatalf("case %v offset %d: %d vs %d", upper, i, got[i], c)
					}
				}
			}
		}
	})
}

func TestMalformedVectorPrefixes(t *testing.T) {
	// Exhaust every lead and second byte, with the third/fourth bytes
	// both valid and invalid. Change alignment at each group boundary.
	var s strings.Builder
	for lead := 0x80; lead < 256; lead++ {
		for second := 0; second < 256; second++ {
			for _, tail := range []string{"\x80\xbf", "\xbf\x00", "\x7f\x80", "\xc0\xff"} {
				s.WriteByte(byte(lead))
				s.WriteByte(byte(second))
				s.WriteString(tail)
				s.WriteByte('x')
			}
		}
		if lead%4 == 3 {
			raw := s.String()
			checkScan(t, raw)
			checkScan(t, "123"+raw)
			s.Reset()
		}
	}
}

func TestTriplePrefix(t *testing.T) {
	// Mutate each lead and continuation lane independently. Every byte
	// is included, including overlong prefixes, surrogates and controls.
	const sample = "价格小計コスト값"
	if len(sample) != 24 || triplePrefix(sample, true) != 24 {
		t.Fatal("expected eight three-byte characters")
	}
	for _, prefix := range []string{"", sample} {
		for i := range len(sample) {
			b := []byte(sample)
			for c := range 256 {
				b[i] = byte(c)
				s := prefix + string(b) + sample
				for _, escape := range []bool{false, true} {
					n := triplePrefix(s, escape)
					if n < 0 || n > len(s) || n%24 != 0 || !utf8.ValidString(s[:n]) || utf8.RuneCountInString(s[:n]) != n/3 {
						t.Fatalf("width %d, byte %d at %d, %.72x", n, c, i, s)
					}
					if escape && strings.ContainsAny(s[:n], "\u2028\u2029") {
						t.Fatal("line terminator consumed", n, c, i)
					}
				}
				checkScan(t, s)
			}
		}
	}
	for _, last := range []string{"\u2028", "\u2029", "\u0800", "\ud7ff", "\ue000", "\uffff", "\xed\xa0\x80", "\xe1\x80", "\xe1"} {
		for i := 0; i < 8; i++ {
			s := strings.Repeat("漢", i) + last + strings.Repeat("語", 16)
			checkScan(t, s)
			checkScan(t, strings.Repeat("漢", 1358)+s)
		}
	}
}

// Put split pairs on either side of SIMD, staging and poll boundaries.
// Use the Go standard decoder as an independent length oracle. The test
// alphabet excludes U+FFFD so a replacement can be identified unambiguously.
func TestUTF16Boundaries(t *testing.T) {
	ctx := context.Background()
	vm := New()
	for _, le := range []bool{false, true} {
		enc, bom := "UTF-16BE", "\xfe\xff"
		var order binary.ByteOrder = binary.BigEndian
		if le {
			enc, bom, order = "UTF-16LE", "\xff\xfe", binary.LittleEndian
		}
		for _, n := range []int{1, 2, 3, 4, 8, 15, 16, 17, 127, 128, 129, 511, 512, 513, 2047, 2048, 2049, 16383, 16384, 16385, 32769} {
			for _, odd := range []bool{false, true} {
				units := make([]uint16, n)
				pattern := []uint16{0x0000, 0x4e2d, 0x00da, 0x00df, 0xd800, 0xd800, 0xdc00, 0xdfff, 0x41}
				raw := make([]byte, n*2)
				for i := range units {
					x := pattern[i%len(pattern)]
					if i%16 == 15 {
						x = 0xdbff
					}
					if i > 0 && i%16 == 0 {
						x = 0xdfff
					}
					order.PutUint16(raw[i*2:], x)
					units[i] = x
				}
				decoded := utf16.Decode(units)
				if pairs := utf16Pairs(raw, le); pairs != n-len(decoded) {
					t.Fatal(n, le, pairs)
				}
				if odd {
					raw = append(raw, 0xdd)
					decoded = append(decoded, utf8.RuneError)
				}
				for i, c := range decoded {
					if c == utf8.RuneError {
						decoded[i] = '?'
					}
				}
				for _, name := range []string{enc, "UTF-16"} {
					data, outOrder := string(raw), order
					if name == "UTF-16" {
						data = bom + data
						outOrder = binary.BigEndian
					}
					x, e := vm.Call(ctx, "mb_strlen", String(data), String(name))
					if e != nil || x != Int(int64(len(decoded))) {
						t.Fatal(n, odd, name, x, e, len(decoded))
					}
					for _, bounds := range [][2]int64{{0, int64(len(decoded))}, {-3, 2}, {1, -1}, {-23, 7}, {int64(len(decoded)), 1}} {
						left, right := substringRange(len(decoded), bounds[0], bounds[1])
						want := utf16.Encode(decoded[left:right])
						dst := make([]byte, 2*len(want))
						for i, q := range want {
							outOrder.PutUint16(dst[i*2:], q)
						}
						got, e := vm.Call(ctx, "mb_substr", String(data), Int(bounds[0]), Int(bounds[1]), String(name))
						if e != nil || got != String(string(dst)) {
							t.Fatalf("n=%d odd=%v encoding=%s range=%v got=%.32x want=%.32x err=%v", n, odd, name, bounds, got.String(), dst, e)
						}
					}
				}
			}
		}
	}
}

func TestCaseBackendBoundaries(t *testing.T) {
	for name, fn := range map[string]func([]byte, byte) int{"portable": foldCaseVectors, "avx2": caseAVX2} {
		for _, first := range []byte{'A', 'a'} {
			for _, size := range []int{0, 31, 32, 63, 127, 191, 192, 193, 255, 256, 767, 768, 769, 1023, 1024, 1535, 1536, 1537, 4095, 4096, 4097} {
				for _, align := range []int{0, 1, 13, 31} {
					raw := make([]byte, align+size+32)
					for i := range raw {
						raw[i] = byte(i*133 + 71)
					}
					n := fn(raw[align:align+size], first)
					if n < 0 || n > size {
						t.Fatal(name, n, size)
					}
					for i, x := range raw {
						want := byte(i*133 + 71)
						if i >= align && i < align+n && want-first < 26 {
							want ^= 32
						}
						if x != want {
							t.Fatal(name, align, size, first, i, x, want)
						}
					}
				}
			}
		}
	}
}
