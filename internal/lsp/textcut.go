// Rune-safe helpers to cut text to a byte budget.

package lsp

import "unicode/utf8"

// headAtRune returns the longest prefix of s that is at most n bytes long
// and does not end in the middle of a UTF-8 sequence.
func headAtRune(s string, n int) string {
	if n >= len(s) {
		return s
	}
	if n <= 0 {
		return ""
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// tailAtRune returns the longest suffix of s that is at most n bytes long
// and does not start in the middle of a UTF-8 sequence.
func tailAtRune(s string, n int) string {
	if n >= len(s) {
		return s
	}
	if n <= 0 {
		return ""
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}
