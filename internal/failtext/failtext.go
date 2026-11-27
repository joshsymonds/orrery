// Package failtext reads the text of a failure for the no-progress backstops that compare one run's failure with the
// runs before it. Two runs of the same failure print different numbers, durations, addresses, host names, ids, hashes
// and temporary paths, in a different order, so raw text never repeats. Signature reads only what says how a run
// failed, with all of that taken out, as a set, so the same failure reads the same. Tail keeps the newest lines of a
// stream, the part a hand-off quotes.
package failtext

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/keylines"
)

// Placeholder is what Normalize puts in place of each word that holds a digit, each hash and each temporary path.
const Placeholder = "#"

// The bounds of Tail and Signature: Tail keeps at most TailLines lines, and each line either keeps is cut to at most
// LineMax bytes. Signature cuts a line only once Normalize has read it, so the cut never moves with the width of a
// number.
const (
	TailLines = 8
	LineMax   = 200
)

// cutMark ends a line cut to LineMax bytes.
const cutMark = " ..."

var (
	// tempPath matches a path under a temporary directory, up to the white space, quote, bracket or separator that ends
	// it: a test's or a gate's scratch directory is new on every run, whatever its name holds.
	tempPath = regexp.MustCompile(`(?:/private)?(?:/tmp|/var/folders|/var/tmp)/[^\s:'"()\[\]{},;]*`)
	// word matches a word as Normalize reads it: a run of anything but white space, brackets, quotes and the
	// separators that set a value off, so an address such as 0xc0001a2b40, a host such as orrery@ip-10-0-12-123, a
	// duration such as 1m2.5s and a file position such as main.go:12:3 are each one word.
	word = regexp.MustCompile(`[^\s()\[\]{}<>,;"'=` + "`" + `]+`)
)

// hexMin is the shortest word of hex letters alone that Normalize reads as a hash or an id: a git short hash has
// seven.
const hexMin = 7

// Normalize returns text with what differs between two runs of the same failure taken out, so the two compare equal:
// each path under a temporary directory, each word that holds a digit, and each word of hexMin or more hex letters
// becomes Placeholder. Each run of white space becomes one space, and none is left at its ends. A timing such as
// (0.03s), a load line such as `load 3.12 2.80 2.11 nproc 64`, an address, a host name with its address in it, a
// request id, a commit hash and a test's scratch directory all read the same on every run.
func Normalize(text string) string {
	text = tempPath.ReplaceAllString(text, Placeholder)
	text = word.ReplaceAllStringFunc(text, maskWord)
	return strings.Join(strings.Fields(text), " ")
}

// maskWord returns Placeholder for w when it holds a digit or is hexMin or more hex letters, and w as it is otherwise.
func maskWord(w string) string {
	if strings.ContainsFunc(w, unicode.IsDigit) || (len(w) >= hexMin && strings.Trim(w, "abcdefABCDEF") == "") {
		return Placeholder
	}
	return w
}

// Signature returns what says how a run that ended with exit failed, read from text, its output, as a set that two
// runs of the same failure share: each line of text is read as keylines reads it, a carriage return ending a line
// too. A line that states the exit itself, ending `(exit <exit>)` as a wrapper such as a remote gate prints its reason,
// is a reason line, and any other failure line keylines.Failure finds is a failure line. The signature is the reason
// lines when text has any, since they say why the run ended as it did, and its failure lines otherwise: each read as
// Normalize reads it and then cut to LineMax bytes, sorted, with each kept once, joined by newlines. The order the
// output came in, how often a line came, and what each line's numbers and ids were do not change it. Text with neither
// has the empty signature, so two such runs read the same: nothing in them tells them apart.
func Signature(text string, exit int) string {
	suffix := "(exit " + strconv.Itoa(exit) + ")"
	var reasons, failures []string
	for line := range strings.SplitSeq(keylines.Plain(text), "\n") {
		for part := range strings.SplitSeq(line, "\r") {
			switch {
			case strings.HasSuffix(strings.TrimSpace(part), suffix):
				reasons = append(reasons, cutLine(Normalize(part)))
			case keylines.Failure(part):
				failures = append(failures, cutLine(Normalize(part)))
			}
		}
	}
	lines := failures
	if len(reasons) > 0 {
		lines = reasons
	}
	slices.Sort(lines)
	return strings.Join(slices.Compact(lines), "\n")
}

// Tail returns the newest lines of text, as a hand-off quotes a stream: its last TailLines lines that are not blank,
// each with its trailing space trimmed and cut to LineMax bytes, joined by newlines. A carriage return ends a line
// too, so a progress line that redraws itself is read as the lines it drew. It returns "" for text with no line that
// is not blank. Tail is for reading; a backstop compares Signature.
func Tail(text string) string {
	lines := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' })
	kept := make([]string, 0, TailLines)
	for i := len(lines) - 1; i >= 0 && len(kept) < TailLines; i-- {
		if line := strings.TrimRight(lines[i], " \t"); strings.TrimSpace(line) != "" {
			kept = append(kept, cutLine(line))
		}
	}
	slices.Reverse(kept)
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
