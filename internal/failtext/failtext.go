// Package failtext reads the text of a failure so that one run's failure compares with the runs before it. Two runs
// of the same failure print different numbers, durations, addresses, host names, ids, hashes and temporary paths, so
// raw text never repeats. Normalize takes all of that out.
package failtext

import (
	"regexp"
	"strings"
	"unicode"
)

// Placeholder is what Normalize puts in place of each word that holds a digit, each hash and each temporary path.
const Placeholder = "#"

var (
	// tempPath matches a path under a temporary directory, up to the white space, quote, bracket or separator that ends
	// it: a test's scratch directory is new on every run, whatever its name holds.
	tempPath = regexp.MustCompile(`(?:/private)?(?:/tmp|/var/folders|/var/tmp)/[^\s:'"()\[\]{},;]*`)
	// word matches a word as Normalize reads it: a run of anything but white space, brackets, quotes, colons, slashes
	// and the separators that set a value off. An address such as 0xc0001a2b40, a host such as orrery@ip-10-0-12-123
	// and a duration such as 1m2.5s are each one word, while a file position such as main.go:12:3, a subtest such as
	// TestParse/case_2 and a module path such as example.com/x/v2 keep the words that hold no digit, which name what
	// failed.
	word = regexp.MustCompile(`[^\s()\[\]{}<>,;:/"'=` + "`" + `]+`)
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
	return strings.Join(strings.Fields(mask(text)), " ")
}

// mask returns text with each path under a temporary directory and each word maskWord masks replaced by Placeholder,
// and its white space as it is.
func mask(text string) string {
	text = tempPath.ReplaceAllString(text, Placeholder)
	return word.ReplaceAllStringFunc(text, maskWord)
}

// maskWord returns Placeholder for w when it holds a digit or is hexMin or more hex letters, and w as it is otherwise.
func maskWord(w string) string {
	if strings.ContainsFunc(w, unicode.IsDigit) || (len(w) >= hexMin && strings.Trim(w, "abcdefABCDEF") == "") {
		return Placeholder
	}
	return w
}
