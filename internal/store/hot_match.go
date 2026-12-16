package store

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// HotKeywordMatch reports whether title contains word, ignoring case. Letters and digits match on
// word edges, so "Go" hits "Go 1.25" and "Go1.25" but not "Google"; CJK text has no word edges and
// matches anywhere.
func HotKeywordMatch(title, word string) bool {
	t, w := strings.ToLower(title), strings.ToLower(strings.TrimSpace(word))
	if w == "" {
		return false
	}
	first, _ := utf8.DecodeRuneInString(w)
	last, _ := utf8.DecodeLastRuneInString(w)
	for off := 0; off <= len(t)-len(w); {
		i := strings.Index(t[off:], w)
		if i < 0 {
			return false
		}
		i += off
		before, _ := utf8.DecodeLastRuneInString(t[:i])
		after, _ := utf8.DecodeRuneInString(t[i+len(w):])
		if !(i > 0 && sameWord(before, first)) && !(i+len(w) < len(t) && sameWord(last, after)) {
			return true
		}
		_, size := utf8.DecodeRuneInString(t[i:])
		off = i + size
	}
	return false
}

// sameWord reports whether two neighbouring runes belong to one word: two letters or two digits of a
// script that separates words.
func sameWord(a, b rune) bool {
	letter := func(r rune) bool {
		return unicode.IsLetter(r) && !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana)
	}
	return letter(a) && letter(b) || unicode.IsDigit(a) && unicode.IsDigit(b)
}

// HotWords splits keyword rules into watch and block words.
func HotWords(list []HotKeyword) (watch, block []string) {
	for _, k := range list {
		if k.Kind == "block" {
			block = append(block, k.Word)
		} else {
			watch = append(watch, k.Word)
		}
	}
	return watch, block
}

// HotMatches returns the words that title hits.
func HotMatches(title string, words []string) []string {
	var out []string
	for _, w := range words {
		if HotKeywordMatch(title, w) {
			out = append(out, w)
		}
	}
	return out
}
