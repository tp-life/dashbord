package httpx

import (
	"bytes"
	"testing"
	"unicode/utf8"
)

func TestSplitIncompleteUTF8ReassemblesAcrossReads(t *testing.T) {
	text := []byte("部署完成 ✅ ok 中文日志")
	// Feed the stream in every possible 1..7 byte chunking and make sure each emitted frame is valid
	// UTF-8 and the concatenation equals the original text.
	for size := 1; size <= 7; size++ {
		var out, carry []byte
		for i := 0; i < len(text); i += size {
			end := min(i+size, len(text))
			chunk := append(append([]byte(nil), carry...), text[i:end]...)
			valid, rest := SplitIncompleteUTF8(chunk)
			if !utf8.Valid(valid) {
				t.Fatalf("size %d: emitted invalid UTF-8 %q", size, valid)
			}
			out = append(out, valid...)
			carry = append([]byte(nil), rest...)
		}
		out = append(out, carry...)
		if !bytes.Equal(out, text) {
			t.Fatalf("size %d: got %q want %q", size, out, text)
		}
	}
}

func TestSplitIncompleteUTF8PassesInvalidBytesThrough(t *testing.T) {
	in := []byte{'a', 0xff, 'b'}
	valid, rest := SplitIncompleteUTF8(in)
	if !bytes.Equal(valid, in) || len(rest) != 0 {
		t.Fatalf("plain invalid bytes must not be held back: valid=%q rest=%q", valid, rest)
	}
}
