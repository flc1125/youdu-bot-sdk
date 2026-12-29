package youdubot

import (
	"cmp"
	"errors"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// DefaultTextLimit is the reference plugin's chunk size in UTF-16 code units.
// The actual server limit can vary by deployment.
const DefaultTextLimit = 4000

// SplitText splits UTF-8 text into parts of at most limit UTF-16 code units.
// Zero selects [DefaultTextLimit]. It preserves whitespace and rune boundaries.
// A negative limit, invalid UTF-8 or a rune too large for one part returns an error.
func SplitText(text string, limit int) ([]string, error) {
	if !utf8.ValidString(text) {
		return nil, errInvalidUTF8
	}
	return splitValidText(text, limit)
}

func splitValidText(text string, limit int) ([]string, error) {
	if limit < 0 {
		return nil, errors.New("youdubot: negative text limit")
	}
	limit = cmp.Or(limit, DefaultTextLimit)
	var parts []string
	for len(text) > limit {
		end := textBreak(text, limit)
		if end == 0 {
			return nil, errors.New("youdubot: text limit cannot fit a character")
		}
		if end == len(text) {
			break
		}
		parts = append(parts, text[:end])
		text = text[end:]
	}
	return append(parts, text), nil
}

// Prefer paragraphs, lines and spaces in the last 40% of a full window.
// Track UTF-16 lengths for the limit and byte positions for the actual split.
func textBreak(text string, limit int) int {
	earliest := limit * 3 / 5
	var units, paragraph, line, space int
	for i, r := range text {
		n := utf16.RuneLen(r)
		if units+n > limit {
			return cmp.Or(paragraph, line, space, i)
		}
		if units >= earliest && unicode.IsSpace(r) {
			space = i + utf8.RuneLen(r)
			if r == '\n' {
				if i > 0 && text[i-1] == '\n' {
					paragraph = space
				}
				line = space
			}
		}
		units += n
	}
	return len(text)
}
