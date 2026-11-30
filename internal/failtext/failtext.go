// Package failtext reads the text of a failure for the no-progress backstops that compare one run's failure with the
// runs before it, and is the one place that text is normalized. Two runs of the same failure print different numbers,
// durations, addresses, host names, ids, hashes and temporary paths, in a different order, so raw text never repeats.
// Normalize takes all of that out, NormalizeKeepingExits does too but keeps the exits a text states, FailureSet reads
// the failure lines of an output as a set, Signature reads only what says how a run failed, and FailingNames reads the
// tests, packages, files and tasks a failure names, so the same failure reads the same. FailureLines gives the failure
// lines as they came, for a prompt to quote, and Tail keeps the newest lines of a stream, the part a hand-off quotes.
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
	// word matches a word as Normalize reads it: a run of anything but white space, brackets, quotes, colons, slashes
	// and the separators that set a value off. An address such as 0xc0001a2b40, a host such as orrery@ip-10-0-12-123
	// and a duration such as 1m2.5s are each one word, while a file position such as main.go:12:3, a subtest such as
	// TestParse/case_2 and a module path such as example.com/x/v2 keep the words that hold no digit, which name what
	// failed.
	word = regexp.MustCompile(`[^\s()\[\]{}<>,;:/"'=` + "`" + `]+`)
	// exitStated matches an exit a text states, `exit <n>` or `exited <n>`, which NormalizeKeepingExits keeps: an exit
	// is a structured fact, and an exit of 1 and one of 137 are two failures.
	exitStated = regexp.MustCompile(`\bexit(?:ed)? -?\d+\b`)
	// failingName matches the name a failure line (keylines.Failure) gives, in one of its groups: a failing Go test, a
	// failing Go package, the file of a compiler's or linter's finding, or a failed Gradle task.
	failingName = regexp.MustCompile(
		`^\s*--- FAIL:\s+(\S+)|^FAIL\s+(\S+)|^(\S+\.\w+):\d+:\d+: |Execution failed for task '([^']+)'`,
	)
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

// NormalizeKeepingExits returns text normalized as Normalize normalizes it, except that each exit text states, `exit
// <n>` or `exited <n>`, is kept as it is, for a key that compares the exit as a fact.
func NormalizeKeepingExits(text string) string {
	var out strings.Builder
	last := 0
	for _, match := range exitStated.FindAllStringIndex(text, -1) {
		out.WriteString(mask(text[last:match[0]]))
		out.WriteString(text[match[0]:match[1]])
		last = match[1]
	}
	out.WriteString(mask(text[last:]))
	return strings.Join(strings.Fields(out.String()), " ")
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

// lines returns the lines of text as keylines reads them: with its terminal escapes taken out (keylines.Plain), and each
// part a newline or a carriage return ends read as a line of its own, as a terminal shows it.
func lines(text string) []string {
	var out []string
	for line := range strings.SplitSeq(keylines.Plain(text), "\n") {
		out = append(out, strings.Split(line, "\r")...)
	}
	return out
}

// FailureLines returns the failure lines of text, the lines keylines.Failure finds, read as lines reads them and
// trimmed, in the order they came, with nothing masked: what a prompt quotes of a failure.
func FailureLines(text string) []string {
	var out []string
	for _, line := range lines(text) {
		if keylines.Failure(line) {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

// NamePrefix opens each name FailureSet adds to the failure lines it reads.
const NamePrefix = "name: "

// FailureSet returns the failure lines of text (FailureLines) as a set that two runs of the same failure share: each
// read as Normalize reads it and then cut to LineMax bytes, and then each name the lines give (FailingNames) after
// NamePrefix, cut alike, sorted, with each kept once. The order the output came in, how often a line came, and what
// each line's numbers and ids were do not change it, while the names keep the digits that tell TestParse2 from
// TestParse3 or one migration file from another apart, which Normalize masks.
func FailureSet(text string) []string {
	failures := FailureLines(text)
	names := FailingNames(text)
	set := make([]string, 0, len(failures)+len(names))
	for _, line := range failures {
		set = append(set, cutLine(Normalize(line)))
	}
	for _, name := range names {
		set = append(set, cutLine(NamePrefix+name))
	}
	slices.Sort(set)
	return slices.Compact(set)
}

// FailingNames returns the names the failure lines of text (FailureLines) give, sorted and each once: a failing Go
// test, a failing Go package, the file of a compiler's or linter's finding, or a failed Gradle task. keylines decides
// which lines say a gate failed; failingName only reads the name out of one, and a failure line that names nothing,
// such as a failure message, gives no name. A relative name is not masked: a test's, a package's or a file's name in
// its repository is the same on every run of one failure, and the digits in it tell two failures apart. An absolute
// path is read as maskedPath reads it, since its directories, a remote box's work directory or a scratch directory,
// differ from run to run.
func FailingNames(text string) []string {
	var names []string
	for _, line := range FailureLines(text) {
		match := failingName.FindStringSubmatch(line)
		for _, name := range match[min(1, len(match)):] {
			if name != "" {
				names = append(names, maskedPath(name))
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// maskedPath returns name, a failing name, with its directories masked when it is an absolute path: a path under a
// temporary directory becomes Placeholder, and each part of any other that maskWord masks, one that holds a digit or is
// a hash, becomes Placeholder, so /home/u/gate/run-17/internal/a.go reads /home/u/gate/#/internal/a.go on every run. A
// relative name is returned as it is.
func maskedPath(name string) string {
	if !strings.HasPrefix(name, "/") {
		return name
	}
	name = tempPath.ReplaceAllString(name, Placeholder)
	parts := strings.Split(name, "/")
	for i, part := range parts[:len(parts)-1] {
		parts[i] = maskWord(part)
	}
	return strings.Join(parts, "/")
}

// Signature returns what says how a run that ended with exit failed, read from text, its output, as a set that two
// runs of the same failure share. A line that states the exit itself, ending `(exit <exit>)` as a wrapper such as a
// remote gate prints its reason, is a reason line, read as lines reads it. The signature is the reason lines when text
// has any, since they say why the run ended as it did, each read as Normalize reads it and then cut to LineMax bytes,
// sorted, with each kept once, and its failure lines as FailureSet reads them otherwise, joined by newlines. Text with
// neither has the empty signature, so two such runs read the same: nothing in them tells them apart.
func Signature(text string, exit int) string {
	suffix := "(exit " + strconv.Itoa(exit) + ")"
	var reasons []string
	for _, line := range lines(text) {
		if strings.HasSuffix(strings.TrimSpace(line), suffix) {
			reasons = append(reasons, cutLine(Normalize(line)))
		}
	}
	if len(reasons) == 0 {
		return strings.Join(FailureSet(text), "\n")
	}
	slices.Sort(reasons)
	return strings.Join(slices.Compact(reasons), "\n")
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
