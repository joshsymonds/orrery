// Package evidence holds the evidence item a Requirement or task names, and how a run of it passes.
package evidence

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"strings"
	"time"
)

// Kind is how an item shows its evidence: a test, a capture, supplied files or a closure. An item stored before kinds
// is kindless, the empty Kind.
type Kind string

// The kinds an item may state. A test runs a capture beside the test files it lists in Tests, a capture runs a capture
// alone, supplied evidence is files a person supplies, and a closure is a correction-round task's evidence.
const (
	KindTest     Kind = "test"
	KindCapture  Kind = "capture"
	KindSupplied Kind = "supplied"
	// KindClosure is a correction-round task's evidence: a closure item has no capture, runs no red and no green, and
	// the round's closure check settles it. Only CheckTask accepts it; Check refuses it.
	KindClosure Kind = "closure"
)

// Source is one repository-relative path an item reads at a pinned commit.
type Source struct {
	Path   string `json:"path"`
	Commit string `json:"commit"`
}

// Item is the evidence a Requirement or task names: the capture a run executes, the limit it runs under in seconds,
// the artifacts it leaves, the files a person supplies in place of a capture, the conclusion the evidence supports,
// and the judge that reads it. Kind is the item's kind, and Tests a test item's test files. Sources are the paths the
// item reads at pinned commits, and AfterRelease marks an item read after its epic is released. These are left out of
// the stored form when empty or false, so an item stored without them reads and writes back unchanged.
type Item struct {
	Capture      []string `json:"capture"`
	Limit        int64    `json:"limit"`
	Artifacts    []string `json:"artifacts"`
	Supplied     []string `json:"supplied"`
	Conclusion   string   `json:"conclusion"`
	Judge        string   `json:"judge"`
	Kind         Kind     `json:"kind,omitempty"`
	Tests        []string `json:"tests,omitempty"`
	Sources      []Source `json:"sources,omitempty"`
	AfterRelease bool     `json:"afterRelease,omitempty"`
	// BaselineShows predicts a literal in a successful task baseline. It
	// never changes what a witness or candidate must demonstrate.
	BaselineShows string `json:"baselineShows,omitempty"`
}

// Current reports whether item is spec as stored: true when the two encode to the same JSON, the form an item is
// stored and a run keeps its item in. A run counts only while its kept item is current with the item now stored
// (O3d5a). An item that does not encode is never current.
func Current(spec, item Item) bool {
	want, err := json.Marshal(spec)
	if err != nil {
		return false
	}
	got, err := json.Marshal(item)
	if err != nil {
		return false
	}
	return bytes.Equal(want, got)
}

// maxLimitSeconds is the largest limit in whole seconds whose duration fits in a time.Duration.
const maxLimitSeconds = math.MaxInt64 / int64(time.Second)

// Check returns one line per refusal of item, in field order capture, limit, artifacts, supplied, conclusion, judge,
// kind, tests, afterRelease, and nil when item is well formed. A line is `<field>: <reason>`, or
// `<field>[<j>]: <reason>` for one element of a list.
func Check(item Item) []string {
	lines := checkFields(item)
	if item.BaselineShows != "" {
		lines = append(lines, "baselineShows: only allowed on task captures")
	}
	return lines
}

func checkFields(item Item) []string {
	var lines []string
	lines = append(lines, captureLines(item)...)
	lines = append(lines, limitLines(item)...)
	lines = append(lines, artifactLines(item)...)
	lines = append(lines, suppliedLines(item)...)
	if strings.TrimSpace(item.Conclusion) == "" {
		lines = append(lines, "conclusion: empty or blank")
	}
	if strings.TrimSpace(item.Judge) == "" {
		lines = append(lines, "judge: empty or blank")
	}
	lines = append(lines, kindLines(item)...)
	lines = append(lines, testsLines(item)...)
	lines = append(lines, markLines(item)...)
	return lines
}

// CheckTask returns one line per refusal of item as a task's evidence, and nil when it is well formed. Task captures
// can predict the output of an expected successful baseline. Closure items supply only the conclusion.
func CheckTask(item Item) []string {
	lines := checkFieldsForTask(item)
	if item.BaselineShows != "" && (strings.TrimSpace(item.BaselineShows) == "" || item.AfterRelease ||
		(item.Kind != KindTest && item.Kind != KindCapture)) {
		lines = append(lines, "baselineShows: use a nonblank output literal on a pre-release task test or capture")
	}
	return lines
}

func checkFieldsForTask(item Item) []string {
	if item.Kind != KindClosure {
		return checkFields(item)
	}
	var lines []string
	if len(item.Capture) > 0 {
		lines = append(lines, "capture: set on a closure item")
	}
	if item.Limit != 0 {
		lines = append(lines, "limit: set on a closure item")
	}
	if len(item.Artifacts) > 0 {
		lines = append(lines, "artifacts: set on a closure item")
	}
	if len(item.Supplied) > 0 {
		lines = append(lines, "supplied: set on a closure item")
	}
	if strings.TrimSpace(item.Conclusion) == "" {
		lines = append(lines, "conclusion: empty or blank")
	}
	if item.Judge != "" {
		lines = append(lines, "judge: set on a closure item; the round's closure check settles it")
	}
	if len(item.Tests) > 0 {
		lines = append(lines, "tests: set on a closure item")
	}
	return append(lines, markLines(item)...)
}

// kindLines returns the refusal of the kind field: no kind, a closure kind, a kind that is none of the three, or a kind
// whose field the item lacks.
func kindLines(item Item) []string {
	switch item.Kind {
	case "":
		return []string{"kind: none, name test, capture or supplied"}
	case KindClosure:
		return []string{"kind: closure is for a task in a correction round only; " +
			"a Requirement's or an amendment's item is test, capture or supplied"}
	case KindTest:
		if len(item.Capture) == 0 {
			return []string{"kind: test without a capture"}
		}
	case KindCapture:
		if len(item.Capture) == 0 {
			return []string{"kind: capture without a capture"}
		}
	case KindSupplied:
		if len(item.Supplied) == 0 {
			return []string{"kind: supplied without supplied files"}
		}
	default:
		return []string{fmt.Sprintf("kind: %q is not test, capture or supplied", item.Kind)}
	}
	return nil
}

// testsLines returns the refusals of the tests field: a test item without test files, test files beside a capture or
// supplied kind, and each bad path.
func testsLines(item Item) []string {
	var lines []string
	switch {
	case item.Kind == KindTest && len(item.Tests) == 0:
		lines = append(lines, "tests: none, a test item lists its test files")
	case (item.Kind == KindCapture || item.Kind == KindSupplied) && len(item.Tests) > 0:
		lines = append(lines, fmt.Sprintf("tests: set on a %s item", item.Kind))
	}
	return append(lines, PathLines("tests", item.Tests)...)
}

// markLines returns the refusal of the afterRelease mark: only a test or capture item is read after release, so the
// mark on any other kind, or on an item with no kind, gets one line.
func markLines(item Item) []string {
	if !item.AfterRelease {
		return nil
	}
	switch item.Kind {
	case KindTest, KindCapture:
		return nil
	case "":
		return []string{"afterRelease: set on an item with no kind; " +
			"only a test or capture item is read after release"}
	default:
		return []string{fmt.Sprintf("afterRelease: set on a %s item; "+
			"only a test or capture item is read after release", item.Kind)}
	}
}

// captureLines returns the refusals of the capture field: neither a capture nor supplied files, an empty element, and
// a first program without a slash.
func captureLines(item Item) []string {
	var lines []string
	if len(item.Capture) == 0 && len(item.Supplied) == 0 {
		lines = append(lines, "capture: none, name a capture or supplied files")
	}
	for j, arg := range item.Capture {
		switch {
		case arg == "":
			lines = append(lines, fmt.Sprintf("capture[%d]: empty", j))
		case j == 0 && !strings.Contains(arg, "/"):
			lines = append(lines, "capture[0]: not a path with a / in it")
		}
	}
	return lines
}

// limitLines returns the refusal of the limit field: a limit outside 1 to maxLimitSeconds with a capture, or any
// limit without one.
func limitLines(item Item) []string {
	switch {
	case len(item.Capture) == 0 && item.Limit != 0:
		return []string{"limit: set without a capture"}
	case len(item.Capture) > 0 && (item.Limit < 1 || item.Limit > maxLimitSeconds):
		return []string{fmt.Sprintf("limit: %d is outside 1 to %d seconds", item.Limit, maxLimitSeconds)}
	}
	return nil
}

// artifactLines returns the refusals of the artifacts field: artifacts without a capture, and each bad path.
func artifactLines(item Item) []string {
	var lines []string
	if len(item.Capture) == 0 && len(item.Artifacts) > 0 {
		lines = append(lines, "artifacts: set without a capture")
	}
	return append(lines, PathLines("artifacts", item.Artifacts)...)
}

// suppliedLines returns the refusals of the supplied field: supplied files beside a capture, and each bad path.
func suppliedLines(item Item) []string {
	var lines []string
	if len(item.Capture) > 0 && len(item.Supplied) > 0 {
		lines = append(lines, "supplied: set beside a capture")
	}
	return append(lines, PathLines("supplied", item.Supplied)...)
}

// PathLines returns one line per element of files that is not a usable repository file path, naming the element by
// its index in field. An element gets at most one line: the first rule it breaks.
func PathLines(field string, files []string) []string {
	var lines []string
	seen := make(map[string]bool, len(files))
	for j, file := range files {
		reason := FileRefusal(file)
		if reason == "" && seen[file] {
			reason = "named twice within the list"
		}
		seen[file] = true
		if reason != "" {
			lines = append(lines, fmt.Sprintf("%s[%d]: %s", field, j, reason))
		}
	}
	return lines
}

// FileRefusal checks one file for both ownership and evidence declarations.
func FileRefusal(file string) string {
	if !fileFormOK(file) {
		return "not a normalized repository-relative file path"
	}
	if inGitDir(file) {
		return "inside a .git directory"
	}
	return ""
}

// fileFormOK reports whether file is a normalized repository-relative file path: non-empty, no surrounding white
// space, no leading slash or backslash, already clean, and no . or .. component.
func fileFormOK(file string) bool {
	if file == "" || strings.TrimSpace(file) != file || strings.HasPrefix(file, "/") || strings.Contains(file, `\`) {
		return false
	}
	if path.Clean(file) != file {
		return false
	}
	for part := range strings.SplitSeq(file, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

// inGitDir reports whether file is a .git directory or lies inside one, at any depth and in any letter case. A file
// there could run code on later git operations, such as a hook.
func inGitDir(file string) bool {
	for part := range strings.SplitSeq(file, "/") {
		if strings.EqualFold(part, ".git") {
			return true
		}
	}
	return false
}
