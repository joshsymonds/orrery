// Package failtext reads the text of a failure for the no-progress backstops that compare one run's failure with the
// runs before it. Two runs of the same failure print different numbers, durations, ids, hashes and temporary paths, so
// raw text never repeats; Normalize takes those out, so the same failure reads the same. Tail keeps the newest lines of
// a stream, the part a backstop compares and a hand-off quotes.
package failtext

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Placeholder is what Normalize puts in place of each number, duration, id, hash and temporary path.
const Placeholder = "#"

// The bounds of Tail: it keeps at most TailLines lines, each cut to at most LineMax bytes.
const (
	TailLines = 8
	LineMax   = 200
)

// cutMark ends a line Tail cut to LineMax bytes.
const cutMark = " ..."

var (
	// uuid matches a UUID in any case.
	uuid = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	// tempPath matches a path under a temporary directory, up to the white space, quote, bracket or separator that ends
	// it: a test's or a gate's scratch directory is new on every run.
	tempPath = regexp.MustCompile(`(?:/private)?(?:/tmp|/var/folders|/var/tmp)/[^\s:'"()\[\]{},;]*`)
	// word matches a run of ASCII letters and digits, which hexWord reads as a hash or an id when it is all hex digits.
	word = regexp.MustCompile(`[0-9A-Za-z]+`)
	// number matches a run of digits, with its decimal part and a duration's unit, and a run of such parts, as Go
	// prints a duration such as 1m2.5s: each is one placeholder.
	number = regexp.MustCompile(`(?:\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h)?)+`)
)

// hexMin is the shortest run of hex digits Normalize reads as a hash or an id: a git short hash has seven.
const hexMin = 7

// Normalize returns text with what differs between two runs of the same failure taken out, so the two compare equal:
// each UUID, each path under a temporary directory, each word of hexMin or more hex digits, and each number, with its
// decimal part and a duration's unit, becomes Placeholder. Each run of white space becomes one space, and none is left
// at its ends. A timing such as (0.03s) or after 12s, a load line such as `load 3.12 2.80 2.11 nproc 64`, a request
// id, a commit hash and a test's scratch directory all read the same on every run.
func Normalize(text string) string {
	text = uuid.ReplaceAllString(text, Placeholder)
	text = tempPath.ReplaceAllString(text, Placeholder)
	text = word.ReplaceAllStringFunc(text, hexWord)
	text = number.ReplaceAllString(text, Placeholder)
	return strings.Join(strings.Fields(text), " ")
}

// hexWord returns Placeholder for w, a run of letters and digits, when it is hexMin or more hex digits, and w as it is
// otherwise.
func hexWord(w string) string {
	if len(w) < hexMin || strings.Trim(w, "0123456789abcdefABCDEF") != "" {
		return w
	}
	return Placeholder
}

// Tail returns the newest lines of text, as a hand-off quotes a stream and a backstop compares it: its last TailLines
// lines that are not blank, each with its trailing space trimmed and cut to LineMax bytes, joined by newlines. A
// carriage return ends a line too, so a progress line that redraws itself is read as the lines it drew. Lines are
// counted rather than bytes, so two runs whose numbers differ in length keep the same lines. It returns "" for text
// with no line that is not blank.
func Tail(text string) string {
	lines := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' })
	kept := make([]string, 0, TailLines)
	for i := len(lines) - 1; i >= 0 && len(kept) < TailLines; i-- {
		if line := strings.TrimRight(lines[i], " \t"); strings.TrimSpace(line) != "" {
			kept = append(kept, cutLine(line))
		}
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return strings.Join(kept, "\n")
}

// cutLine returns line, or its first LineMax bytes, cut back to the start of a rune, followed by cutMark when it is
// longer than that.
func cutLine(line string) string {
	if len(line) <= LineMax {
		return line
	}
	end := LineMax
	for end > 0 && !utf8.RuneStart(line[end]) {
		end--
	}
	return line[:end] + cutMark
}
