package store

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// cutHeadShare is the share of a cut text's bytes its leading lines may keep: a half. The rest goes to its end.
const cutHeadShare = 2

// cutKeepingEnd returns text when it is at most limit bytes. A longer text keeps its leading lines, as many whole lines
// as fit in half of limit and at least its first line, cut to that half, then the line `[<n> bytes cut]`, which counts
// the bytes left out, then its newest bytes, which fill the rest of limit: the leading lines say what failed and what
// it left behind, such as the steps a stopped release landed and their undo, and a failure's output ends with how it
// failed, so a cut drops the middle. The head is cut at a rune start and the end starts at one, so the result is valid
// UTF-8 when text is, and it is at most limit bytes, exactly limit when no rune straddles a cut. A limit too small for
// the cut line keeps only the newest bytes.
func cutKeepingEnd(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	head := leadingLines(text, limit/cutHeadShare)
	// fixed is the bytes of the first line and of the cut line less its count, which takes the fewest digits that
	// still hold the count of what the end leaves out. A tail that starts later, at a rune start, leaves out a few bytes
	// more, and the count it then writes is at most one digit longer than the room it lost.
	fixed := len(head) + len(cutMark(0)) - 1
	for digits := 1; ; digits++ {
		room := limit - fixed - digits
		if room <= 0 {
			return tailBytes(text, limit)
		}
		if len(strconv.Itoa(len(text)-len(head)-room)) <= digits {
			tail := tailBytes(text, room)
			return head + cutMark(len(text)-len(head)-len(tail)) + tail
		}
	}
}

// cutMark returns the line a cut puts between the first line it keeps and the end it keeps, counting the n bytes it
// left out.
func cutMark(n int) string {
	return fmt.Sprintf("\n[%d bytes cut]\n", n)
}

// leadingLines returns the leading whole lines of text that fit in limit bytes, without the last one's line break, and,
// when even the first does not fit, the first line cut as firstLine cuts it.
func leadingLines(text string, limit int) string {
	end := 0
	for end < len(text) {
		next := strings.IndexByte(text[end:], '\n')
		if next < 0 || end+next > limit {
			break
		}
		end += next + 1
	}
	if end == 0 {
		return firstLine(text, limit)
	}
	return text[:end-1]
}

// firstLine returns the first line of text, without its line break, cut to at most limit bytes at a rune start.
func firstLine(text string, limit int) string {
	line, _, _ := strings.Cut(text, "\n")
	if len(line) <= limit {
		return line
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return line[:cut]
}
