// Package claimjudge is the scripted read-only judge of a task's proof in the delivery journey. It answers the two
// forms a task stage asks of the step enginehost.ProofModel starts: the claim identification of a test item
// (ProofModel.IdentifyClaim) and the command review of the task's red or green run (proof.WitnessRun.ReviewCommand,
// as cmd/orreryd's ReviewTaskCommand calls it). It reads the project only through read-only git commands that a Call
// runs in the step's workspace, and rules on what it read and on the report the prompt carries. Every other prompt is
// refused with ErrUnsupported: internal/journeys/witness judges scoped stage reviews.
package claimjudge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/testfacts"
)

// Call runs argv in the judge's workspace with input on its stdin and returns its stdout. An argv that fails is an
// error.
type Call func(input []byte, argv ...string) ([]byte, error)

// ErrUnsupported refuses a prompt that is neither a claim identification of a test item nor a task command review on
// the defect basis.
var ErrUnsupported = errors.New("claimjudge: not a claim identification or a task command review")

// evidenceMarker starts the last line of a ProofModel prompt, which carries the step's evidence as one line of JSON.
const evidenceMarker = "\nEvidence "

// statusDone is the status of every return.
const statusDone = "done"

// The task stages of ReviewCommand: the red run at the base and the green run at the solution.
const (
	stageWitness   = "task-witness"
	stageCandidate = "task-candidate"
)

// The outcomes a review return names, as ProofModel reads them.
const (
	succeeded     = "SUCCEEDED"
	failed        = "FAILED"
	missing       = "MISSING"
	contradictory = "CONTRADICTORY"
)

// The results testfacts reads a test with.
const (
	resultPassed  = "passed"
	resultFailed  = "failed"
	resultSkipped = "skipped"
)

// markerFields is the fields of a go test -v line that marks a test, such as "=== RUN Name" or "--- FAIL: Name (0s)".
const markerFields = 3

// instructions reads the revisions and the exit ReviewCommand gives its judge.
var instructions = regexp.MustCompile(`Base (?P<base>[0-9a-f]+), solution (?P<solution>[0-9a-f]*), ` +
	`candidate (?P<candidate>[0-9a-f]+), witness decision \S*\. Inner command exit (?P<exit>-?\d+)\.`)

// exactName is a -run pattern that selects one test by its exact name.
var exactName = regexp.MustCompile(`^\^([A-Za-z_][A-Za-z0-9_]*)\$$`)

// location is the file:line prefix go test prints before a test's failure message.
var location = regexp.MustCompile(`^(\S+\.go):(\d+): `)

// identification is the return of a claim identification, as ProofModel's schema for it asks.
type identification struct {
	Status        string   `json:"status"`
	Reason        string   `json:"reason"`
	Uncertainties []string `json:"uncertainties"`
	Assertion     string   `json:"assertion"`
	Tests         []string `json:"tests"`
	Literal       string   `json:"literal"`
	Basis         string   `json:"basis"`
}

// commandReview is the return of a command review, as ProofModel's schema for it asks.
type commandReview struct {
	Status          string   `json:"status"`
	Reason          string   `json:"reason"`
	Uncertainties   []string `json:"uncertainties"`
	Execution       string   `json:"execution"`
	Assertion       string   `json:"assertion"`
	ExecutionReason string   `json:"executionReason"`
	AssertionReason string   `json:"assertionReason"`
	Observed        string   `json:"observed"`
	Relevant        bool     `json:"relevant"`
	TestOnly        bool     `json:"testOnly"`
	Unweakened      bool     `json:"unweakened"`
	Resolved        bool     `json:"resolved"`
	Recovery        string   `json:"recovery"`
}

// witness is the part of proof.WitnessContext the review reads. WitnessContext encodes its fields by their Go names,
// which decoding matches without regard to case.
type witness struct {
	Claim struct {
		Tests []string `json:"tests"`
	} `json:"claim"`
	Path         string `json:"path"`
	Basis        string `json:"basis"`
	Report       string `json:"report"`
	Instructions string `json:"instructions"`
	Current      bool   `json:"current"`
	Complete     bool   `json:"complete"`
}

// Judge answers prompt, a ProofModel prompt, with the structured return its form's schema asks for. A claim
// identification of a test item names the test its capture selects when the item's test sources declare it. A task
// command review rules on the named tests in the run's report against the sources at the base and the solution.
func Judge(ctx context.Context, call Call, prompt string) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("claimjudge: %w", err)
	}
	at := strings.LastIndex(prompt, evidenceMarker)
	if at < 0 {
		return nil, ErrUnsupported
	}
	data := []byte(prompt[at+len(evidenceMarker):])
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return nil, ErrUnsupported
	}
	r := repo{call: call}
	var ruling any
	var err error
	switch {
	case fields["capture"] != nil:
		ruling, err = r.identify(ctx, data)
	case fields["Claim"] != nil && fields["Report"] != nil:
		ruling, err = r.review(ctx, data)
	default:
		return nil, ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(ruling)
	if err != nil {
		return nil, fmt.Errorf("claimjudge: encode the ruling: %w", err)
	}
	return raw, nil
}

// identify names the claim of the test item data encodes: the exact test its capture selects, when the item's test
// sources declare it at the workspace's revision, the solution. Any gap is an uncertainty, which production holds as
// no claim.
func (r repo) identify(ctx context.Context, data []byte) (identification, error) {
	var item evidence.Item
	if err := json.Unmarshal(data, &item); err != nil {
		return identification{}, fmt.Errorf("claimjudge: decode the evidence item: %w", err)
	}
	if item.Kind != evidence.KindTest {
		return identification{}, ErrUnsupported
	}
	head, err := r.commit(ctx, "HEAD")
	if err != nil {
		return identification{}, err
	}
	names := exactTests(item.Capture)
	doubts := []string{}
	if len(names) == 0 {
		doubts = append(doubts, "the capture selects no test by an exact -run ^Name$")
	}
	if len(item.Tests) == 0 {
		doubts = append(doubts, "the item names no test source")
	}
	declared := map[string]bool{}
	for _, file := range item.Tests {
		src, present, readErr := r.file(ctx, head, file)
		if readErr != nil {
			return identification{}, readErr
		}
		if !present {
			doubts = append(doubts, fmt.Sprintf("%s is absent at %s", file, head))
			continue
		}
		funcs, parseErr := declarations(file, src)
		if parseErr != nil {
			return identification{}, parseErr
		}
		for name := range funcs {
			declared[name] = true
		}
	}
	sources := strings.Join(item.Tests, ", ")
	for _, name := range names {
		if !declared[name] {
			doubts = append(doubts, fmt.Sprintf("%s at %s declares no %s", sources, head, name))
		}
	}
	tests := []string{}
	if len(doubts) == 0 {
		tests = names
	}
	subject := strings.Join(names, ", ")
	if subject == "" {
		subject = "The capture's test"
	}
	reason := fmt.Sprintf("The capture %q selects %s, read in %s at the solution %s. The item overlays only its "+
		"test sources, so a failure at the base shows the defect the solution fixes.",
		item.Capture, subject, sources, head)
	return identification{
		Status:        statusDone,
		Reason:        reason,
		Uncertainties: doubts,
		Assertion:     captureAssertion(subject, sources, item.Capture),
		Tests:         tests,
		Basis:         string(proof.Defect),
	}, nil
}

func captureAssertion(subject, sources string, capture []string) string {
	assertion := fmt.Sprintf("%s in %s fails at the base with the solution's tests overlaid and passes at the "+
		"solution", subject, sources)
	// Reproduce the provider verifier describing the invocation inline.
	// This flag is part of the command, not an expected output literal.
	if slices.Contains(capture, "-count=1") {
		assertion += " with go test -count=1 enabled"
	}
	return assertion
}

// exactTests returns the one test the capture's last -run pattern selects by its exact name, or none.
func exactTests(capture []string) []string {
	var pattern string
	for i, arg := range capture {
		switch {
		case (arg == "-run" || arg == "-test.run") && i+1 < len(capture):
			pattern = capture[i+1]
		case strings.HasPrefix(arg, "-run="):
			pattern = strings.TrimPrefix(arg, "-run=")
		case strings.HasPrefix(arg, "-test.run="):
			pattern = strings.TrimPrefix(arg, "-test.run=")
		}
	}
	if m := exactName.FindStringSubmatch(pattern); m != nil {
		return []string{m[1]}
	}
	return nil
}

// review rules on the witness data encodes: a task's red run at the base, with the solution's tests overlaid, or its
// green run at the solution, on the defect basis.
func (r repo) review(ctx context.Context, data []byte) (commandReview, error) {
	var w witness
	if err := json.Unmarshal(data, &w); err != nil {
		return commandReview{}, fmt.Errorf("claimjudge: decode the witness: %w", err)
	}
	if (w.Path != stageWitness && w.Path != stageCandidate) || w.Basis != string(proof.Defect) ||
		len(w.Claim.Tests) == 0 {
		return commandReview{}, ErrUnsupported
	}
	m := instructions.FindStringSubmatch(w.Instructions)
	if m == nil {
		return commandReview{}, fmt.Errorf("%w: the instructions name no base, solution, candidate and exit",
			ErrUnsupported)
	}
	group := func(name string) string { return m[instructions.SubexpIndex(name)] }
	c := check{red: w.Path == stageWitness, report: w.Report}
	var err error
	if c.exit, err = strconv.Atoi(group("exit")); err != nil {
		return commandReview{}, fmt.Errorf("claimjudge: command exit: %w", err)
	}
	for _, rev := range []struct {
		name string
		at   *string
	}{{"base", &c.base}, {"solution", &c.solution}, {"candidate", &c.candidate}} {
		name := group(rev.name)
		// Only the red stage overlays a separate solution onto its candidate.
		if rev.name == "solution" && name == "" && !c.red {
			name = group("candidate")
		}
		if *rev.at, err = r.commit(ctx, name); err != nil {
			return commandReview{}, err
		}
	}
	var carriers map[string]map[string]decl
	if c.decls, carriers, err = r.claimed(ctx, c.solution, w.Claim.Tests); err != nil {
		return commandReview{}, err
	}
	c.carried = len(carriers) > 0
	if c.change, err = r.preserved(ctx, c.base, carriers); err != nil {
		return commandReview{}, err
	}
	return c.rule(w), nil
}

// check is one review's reading: the run, its resolved revisions and the declarations of the claimed tests at the
// solution. change describes the first weakening of a declaring file, or is empty.
type check struct {
	red                       bool
	exit                      int
	report                    string
	base, solution, candidate string
	decls                     map[string][]decl
	carried                   bool
	change                    string
}

// rule holds the assertion when every claimed test is declared at the solution, unchanged from the base and reported
// once with the stage's result, a red failure comes from the test's own assertions, and the run is current, complete
// and at the stage's revision.
func (c check) rule(w witness) commandReview {
	phase, want := "green", c.solution
	if c.red {
		phase, want = "red", c.base
	}
	out := commandReview{
		Status:          statusDone,
		Uncertainties:   []string{},
		Execution:       succeeded,
		ExecutionReason: fmt.Sprintf("The capture exited %d at %s.", c.exit, c.candidate),
		Assertion:       succeeded,
		Relevant:        true,
		TestOnly:        c.carried,
		Unweakened:      c.carried && c.change == "",
	}
	if c.exit != 0 {
		out.Execution = failed
	}
	reasons := make([]string, 0, len(w.Claim.Tests)+1)
	for _, name := range w.Claim.Tests {
		f := c.test(name)
		reasons = append(reasons, f.reason)
		out.Relevant = out.Relevant && f.relevant
		if out.Observed == "" {
			out.Observed = f.observed
		}
		if out.Assertion == succeeded {
			out.Assertion = f.outcome
		}
	}
	var gap string
	switch {
	case !w.Current || !w.Complete:
		gap = "the run is not current and complete"
	case c.candidate != want:
		gap = fmt.Sprintf("the %s run is at %s, not %s", phase, c.candidate, want)
	case c.change != "":
		gap = fmt.Sprintf("%s between %s and %s, so weakening is not ruled out", c.change, c.base, c.solution)
	}
	if gap != "" {
		out.Assertion = missing
		reasons = append(reasons, gap)
	}
	out.AssertionReason = strings.Join(reasons, "; ") + "."
	out.Reason = fmt.Sprintf("The %s run of %s at %s: %s", phase, strings.Join(w.Claim.Tests, ", "), c.candidate,
		out.AssertionReason)
	return out
}

// finding is the reading of one claimed test.
type finding struct {
	outcome, reason, observed string
	relevant                  bool
}

func (c check) test(name string) finding {
	where, want := "at the solution", resultPassed
	if c.red {
		where, want = "at the base with the solution's tests overlaid", resultFailed
	}
	outcomes, line := reported(c.report, name)
	switch {
	case len(c.decls[name]) == 0:
		return finding{outcome: missing, reason: fmt.Sprintf("no test file at %s declares %s", c.solution, name)}
	case len(outcomes) == 0:
		return finding{outcome: missing, reason: "the report shows no result for " + name}
	case len(outcomes) > 1:
		return finding{outcome: missing,
			reason: fmt.Sprintf("the report shows %d results for %s", len(outcomes), name)}
	case outcomes[0] == resultSkipped:
		return finding{outcome: missing, reason: name + " was skipped", observed: line}
	case outcomes[0] != want:
		return finding{outcome: failed, reason: fmt.Sprintf("%s %s %s", name, outcomes[0], where), observed: line,
			relevant: true}
	case (c.exit != 0) != c.red:
		return finding{outcome: contradictory, observed: line, relevant: true,
			reason: fmt.Sprintf("%s %s %s but the capture exited %d", name, outcomes[0], where, c.exit)}
	case !c.red:
		return finding{outcome: succeeded, reason: name + " passed " + where, observed: line, relevant: true}
	}
	cause := attributed(c.report, name, c.decls[name])
	if cause == "" {
		return finding{outcome: missing, observed: line, relevant: true,
			reason: fmt.Sprintf("%s failed %s with no failure reported from its own assertions", name, where)}
	}
	return finding{outcome: succeeded, observed: cause, relevant: true,
		reason: fmt.Sprintf("%s failed %s on its own assertion", name, where)}
}

// reported returns each result the report gives name, one per line, and the first line that gives one.
func reported(report, name string) ([]string, string) {
	var outcomes []string
	var first string
	for line := range strings.SplitSeq(report, "\n") {
		for _, fact := range testfacts.Read(line).Tests {
			if fact.Name != name || fact.Result == "" {
				continue
			}
			if first == "" {
				first = strings.TrimSpace(line)
			}
			outcomes = append(outcomes, fact.Result)
		}
	}
	return outcomes, first
}

// attributed returns the first failure line printed while name ran that points into one of its declarations, or "".
func attributed(report, name string, decls []decl) string {
	running := false
	for line := range strings.SplitSeq(report, "\n") {
		trimmed := strings.TrimSpace(line)
		fields := strings.Fields(trimmed)
		switch {
		case len(fields) >= markerFields && fields[0] == "===":
			running = fields[1] != "PAUSE" && fields[2] == name
		case len(fields) >= markerFields && fields[0] == "---":
			running = false
		case running && pointsInto(trimmed, decls):
			return trimmed
		}
	}
	return ""
}

// pointsInto reports whether line is a failure message whose file:line lies inside one of decls.
func pointsInto(line string, decls []decl) bool {
	m := location.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	at, err := strconv.Atoi(m[2])
	if err != nil {
		return false
	}
	return slices.ContainsFunc(decls, func(d decl) bool {
		return path.Base(d.file) == m[1] && d.first <= at && at <= d.last
	})
}

// claimed reads the test files at rev that declare the claimed names: the declarations of each name, and every
// function of each declaring file by file.
func (r repo) claimed(
	ctx context.Context, rev string, names []string,
) (map[string][]decl, map[string]map[string]decl, error) {
	files, err := r.testFiles(ctx, rev)
	if err != nil {
		return nil, nil, err
	}
	found := map[string][]decl{}
	carriers := map[string]map[string]decl{}
	for _, file := range files {
		src, showErr := r.git(ctx, "show", rev+":"+file)
		if showErr != nil {
			return nil, nil, showErr
		}
		if !slices.ContainsFunc(names, func(name string) bool { return bytes.Contains(src, []byte(name)) }) {
			continue
		}
		funcs, parseErr := declarations(file, src)
		if parseErr != nil {
			return nil, nil, parseErr
		}
		for _, name := range names {
			if d, ok := funcs[name]; ok {
				found[name] = append(found[name], d)
				carriers[file] = funcs
			}
		}
	}
	return found, carriers, nil
}

// preserved describes the first function a declaring file had at base that the solution removes or changes, or
// returns "" when the solution keeps each one as it was. Functions the solution adds are new witnesses, not weakening.
func (r repo) preserved(ctx context.Context, base string, carriers map[string]map[string]decl) (string, error) {
	for _, file := range slices.Sorted(maps.Keys(carriers)) {
		src, present, err := r.file(ctx, base, file)
		if err != nil {
			return "", err
		}
		if !present {
			continue
		}
		before, err := declarations(file, src)
		if err != nil {
			return "", err
		}
		for _, name := range slices.Sorted(maps.Keys(before)) {
			after, kept := carriers[file][name]
			switch {
			case !kept:
				return fmt.Sprintf("%s removes %s", file, name), nil
			case after.text != before[name].text:
				return fmt.Sprintf("%s changes %s", file, name), nil
			}
		}
	}
	return "", nil
}

// decl is one top-level function: its file, its first and last lines and its source text.
type decl struct {
	file        string
	first, last int
	text        string
}

// declarations returns the top-level functions of src, a Go file, by name.
func declarations(file string, src []byte) (map[string]decl, error) {
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, file, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("claimjudge: parse %s: %w", file, err)
	}
	funcs := map[string]decl{}
	for _, d := range parsed.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil {
			continue
		}
		start, end := fset.Position(fn.Pos()), fset.Position(fn.End())
		funcs[fn.Name.Name] = decl{
			file: file, first: start.Line, last: end.Line, text: string(src[start.Offset:end.Offset]),
		}
	}
	return funcs, nil
}

// repo runs read-only git commands through a Call.
type repo struct {
	call Call
}

// git runs git args, unless ctx has ended.
func (r repo) git(ctx context.Context, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("claimjudge: %w", err)
	}
	out, err := r.call(nil, append([]string{"git"}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("claimjudge: git %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// commit returns the full name of the commit rev names.
func (r repo) commit(ctx context.Context, rev string) (string, error) {
	out, err := r.git(ctx, "rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// file returns name as rev holds it, and whether rev holds it.
func (r repo) file(ctx context.Context, rev, name string) ([]byte, bool, error) {
	listed, err := r.git(ctx, "ls-tree", "--name-only", rev, "--", name)
	if err != nil {
		return nil, false, err
	}
	if len(bytes.TrimSpace(listed)) == 0 {
		return nil, false, nil
	}
	src, err := r.git(ctx, "show", rev+":"+name)
	if err != nil {
		return nil, false, err
	}
	return src, true, nil
}

// testFiles returns the Go test files rev holds.
func (r repo) testFiles(ctx context.Context, rev string) ([]string, error) {
	out, err := r.git(ctx, "ls-tree", "-r", "--name-only", "-z", rev)
	if err != nil {
		return nil, err
	}
	var files []string
	for name := range strings.SplitSeq(string(out), "\x00") {
		if strings.HasSuffix(name, "_test.go") {
			files = append(files, name)
		}
	}
	return files, nil
}
