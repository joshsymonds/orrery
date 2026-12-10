package interpret

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/keylines"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// The caps on what a triage's prompt lists: the lines of the change's diff stat, and the lines of each list of facts
// drawn from the gate's output.
const (
	triageStatLines = 60
	triageFactLines = 12
	triageBaseLines = 15
)

// The lines of a gate's output a triage's prompt names besides its failure lines (keylines.Failure): a source file and
// line, of any language, and a line that reports an error, a timeout or a kill.
var (
	triageFileLine  = regexp.MustCompile(`[\w./-]*[\w-]\.[A-Za-z]\w*:\d+`)
	triageErrorLine = regexp.MustCompile(
		`(?i)(^\s*(error|fatal|panic)\b|level=error|timeout|timed out|exceeded|deadline|killed|out of memory|` +
			`no space left)`,
	)
)

// triageFacts are the facts of a failed check that a triage's prompt states. orreryd gathers them in code, so the judge
// weighs them rather than goes looking for them: the kind of the node run the check belongs to, the gate's name, "" for
// a command, the run's path, the host the epic lives on as the store names it, the base the change under test is
// measured from, the check, the runs of the same gate before it, the change's diff stat or why it could not be read,
// the paths the change touches, the same gate's last run at the base, when one is recorded, and the slice of the failure
// ledger of the epic's repository related to the failure (store.Store.RelatedFailures), or why it could not be read.
//
// A failed gate of a writing step (StepGateTriage) has step set: its path is the step's id, its check's detail says how
// the gate ended, in place of a node run's exit, and it has no runs before it or at the base to state.
type triageFacts struct {
	nodeKind, gate, path, host, base string
	step                             bool
	detail                           string
	check                            store.NodeCheck
	earlier                          []triageEarlier
	diffStat, diffErr                string
	changed                          []string
	atBase                           store.NodeCheck
	hasBase                          bool
	ledger                           store.LedgerSlice
	ledgerErr                        string
}

// triageEarlier is a run of the same gate at the same commit before the triaged check: its check, and its triage when
// one is recorded.
type triageEarlier struct {
	check   store.NodeCheck
	triage  store.GateTriage
	triaged bool
}

// what names the triaged gate as a person reads it: a Done gate of an integrate run, a gate node's gate, or a command.
func (f triageFacts) what() string {
	switch {
	case f.nodeKind == kindIntegrate:
		return "Done gate " + f.gate
	case f.gate != "":
		return "gate " + f.gate
	}
	return "command"
}

// triageFacts gathers the facts of the check act triages, whose epic's rows are flow. The change under test is measured
// from the epic's stored base, or from its base when it has no stored base yet, to the check's revision, read with git
// in the epic's repository on its host. A diff git cannot read is a fact too: its error is stated in place of the diff.
func (r *Runner) triageFacts(
	ctx context.Context, epic store.EpicRow, act Action, check store.NodeCheck, flow store.EpicFlow,
) (triageFacts, error) {
	facts := triageFacts{
		nodeKind: act.NodeKind, gate: act.Items[1], path: act.Path, host: epic.Host, check: check,
		base: epic.StoredBase,
	}
	if facts.base == "" {
		facts.base = epic.Base
	}
	facts.ledger, facts.ledgerErr = relatedItems(ctx, r.store, epic.ID, check,
		kinds.SignIdentity(check, ledgerGate(act, check)).Sign)
	for _, id := range act.IDs[2:] {
		earlier, found := checkOf(flow.Checks, id)
		if !found {
			continue
		}
		run := triageEarlier{check: earlier}
		if i := slices.IndexFunc(flow.Triages, func(t store.GateTriage) bool { return t.Check == id }); i >= 0 {
			run.triage, run.triaged = flow.Triages[i], true
		}
		facts.earlier = append(facts.earlier, run)
	}
	facts.atBase, facts.hasBase = baseRun(flow.Checks, check, facts.base)
	if facts.base == "" {
		facts.diffErr = "the epic has no base to measure the change from"
		return facts, nil
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return triageFacts{}, fmt.Errorf("gather the facts of triage %s: %w", act.IDs[0], err)
	}
	facts.diffStat, facts.changed, facts.diffErr = changeOf(ctx, host, epic.Repository, facts.base, check.Revision)
	return facts, nil
}

// ledgerStore reads the failure ledger of an epic's repository. *store.Store satisfies it.
type ledgerStore interface {
	LedgerRepository(ctx context.Context, epic string) (string, error)
	FailureItems(ctx context.Context, filter store.FailureFilter) ([]store.FailureItem, error)
	RelatedFailures(ctx context.Context, q store.RelatedFailureQuery) (store.LedgerSlice, error)
}

// ledgerGate returns the name a failed check of act's run is recorded under in the failure ledger: the run's gate, or
// the check's argv for a command.
func ledgerGate(act Action, check store.NodeCheck) string {
	if gate := act.Items[1]; gate != "" {
		return gate
	}
	return strings.Join(check.Argv, " ")
}

// relatedItems returns the slice of the failure ledger of the repository epic's failures are recorded under that a
// triage of check, a failed check whose failure is keyed by sign when nothing names it, lists whole: the open items the
// epic reported, those whose package or test the check's output names (kinds.OutputNames), and those whose sign is
// sign, with the count of the others (store.Store.RelatedFailures). A read that fails returns why in their place, which
// the prompt states, and the triage goes on. A step gate's triage, which has no Runner, reads the same slice.
func relatedItems(
	ctx context.Context, ledger ledgerStore, epic string, check store.NodeCheck, sign string,
) (store.LedgerSlice, string) {
	slice, err := ledger.RelatedFailures(ctx, store.RelatedFailureQuery{
		Epic: epic, Names: kinds.OutputNames(check), Sign: sign,
	})
	if err != nil {
		return store.LedgerSlice{}, err.Error()
	}
	return slice, ""
}

// openLedgerItems returns every open item of the failure ledger of the repository epic's failures are recorded under,
// which a triage's return may name whether or not its prompt listed it (kinds.TriageIdentity).
func openLedgerItems(ctx context.Context, ledger ledgerStore, epic string) ([]store.FailureItem, error) {
	repository, err := ledger.LedgerRepository(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("read the failure ledger's repository of epic %s: %w", epic, err)
	}
	items, err := ledger.FailureItems(ctx, store.FailureFilter{Repository: repository, Open: true})
	if err != nil {
		return nil, fmt.Errorf("read the open failure items of %s: %w", repository, err)
	}
	return items, nil
}

// changeOf returns the change from base to revision in repo on host: its diff stat, cut by capStat, and the paths it
// touches, a rename listed under both its names. When git cannot read either, it returns why in place of both, since a
// triage states that as a fact of its own.
func changeOf(ctx context.Context, host hostexec.Host, repo, base, revision string) (string, []string, string) {
	stat, err := gitOutput(ctx, host, repo, "diff", "--stat=200", base, revision)
	if err != nil {
		return "", nil, err.Error()
	}
	listing, err := gitOutput(ctx, host, repo, "diff", "--name-only", "-z", "--no-renames", base, revision)
	if err != nil {
		return "", nil, err.Error()
	}
	var changed []string
	for path := range strings.SplitSeq(listing, "\x00") {
		if path != "" {
			changed = append(changed, path)
		}
	}
	return capStat(stat), changed, ""
}

// baseRun returns the latest check among checks, in their stored order, that ran the same argv as check at base and
// ended having run, other than check itself, and whether there is one.
func baseRun(checks []store.NodeCheck, check store.NodeCheck, base string) (store.NodeCheck, bool) {
	var latest store.NodeCheck
	found := false
	for _, other := range checks {
		if other.ID == check.ID || other.Revision != base || other.State == store.NodeRunning || other.NotRun != "" ||
			!slices.Equal(other.Argv, check.Argv) {
			continue
		}
		latest, found = other, true
	}
	return latest, found
}

// capStat returns stat, a git diff stat, cut to its first triageStatLines lines of files and its summary line, with a
// line that says how many lines of files were left out.
func capStat(stat string) string {
	lines := strings.Split(strings.TrimRight(stat, "\n"), "\n")
	if len(lines) <= triageStatLines+1 {
		return strings.Join(lines, "\n")
	}
	kept := slices.Clone(lines[:triageStatLines])
	kept = append(kept, fmt.Sprintf(" ... %d more files", len(lines)-1-triageStatLines), lines[len(lines)-1])
	return strings.Join(kept, "\n")
}

// triagePrompt returns the prompt of a gate triage: the facts orreryd gathered (triageFacts), the gate's output tails and
// key lines as TriageText reads them, how to weigh the facts, and what to return. The judgement of the facts is the
// judge's.
func triagePrompt(facts triageFacts) string {
	var prompt strings.Builder
	if facts.step {
		prompt.WriteString(triageStepIntro)
	} else {
		prompt.WriteString(triageNodeIntro)
	}
	facts.writeGate(&prompt)
	facts.writeWhere(&prompt)
	facts.writeChange(&prompt)
	facts.writeNamed(&prompt)
	facts.writeBase(&prompt)
	facts.writeItems(&prompt)
	facts.writeTails(&prompt)
	facts.writeKeyLines(&prompt)
	prompt.WriteString(triageGuide)
	return prompt.String()
}

// triageNodeIntro opens the prompt of a node check's triage: what its verdicts do, and what the judge weighs.
const triageNodeIntro = "A gate failed, and you decide why: because of the change under test, because of the machine " +
	"it ran on, or by chance. orreryd gathered the facts below; the judgement is yours.\n\n" +
	"A verdict of environment or flake runs the gate again. A verdict of change fails the gate as it would fail " +
	"with no triage, and the planner decides what to do with the failure: for a Done gate that sends the work it " +
	"checked back to be fixed. A wrong change costs a round of work, and a wrong environment or flake costs a " +
	"rerun. The earlier runs of this gate at this commit, and what their triages found, are listed below: judge " +
	"from them whether another rerun can pass, or would fail the same way again. When a rerun is futile, answer " +
	"change and say why in your reason, since only the planner can change what the gate runs on.\n\n"

// triageStepIntro opens the prompt of a failed step gate's triage: what its verdicts do to the step, and what the judge
// weighs. A step's gate has no earlier runs at its commit listed below it, so the judge weighs the facts alone.
const triageStepIntro = "A gate failed in a step that is writing a change, and you decide why: because of the change " +
	"under test, because of the machine it ran on, or by chance. orreryd gathered the facts below; the judgement is " +
	"yours.\n\n" +
	"A verdict of environment or flake runs the gate again. A verdict of change sends the step back to fix its " +
	"change, with your reason. A wrong change costs a round of the step's work, and a wrong environment or flake " +
	"costs a rerun. When a rerun would fail the same way again, answer change and say why in your reason.\n\n"

// writeGate writes the Gate section: what ran, at which commit, its argv and limit, how it ended, and the runs of the
// same gate at the same commit before it, with what their triages found.
func (f triageFacts) writeGate(prompt *strings.Builder) {
	prompt.WriteString("## Gate\n")
	if f.step {
		fmt.Fprintf(prompt, "The %s ran at commit %s, in step %s.\n", f.what(), f.check.Revision, f.path)
		fmt.Fprintf(prompt, "It ended: %s.\n\n", f.detail)
		return
	}
	fmt.Fprintf(prompt, "The %s of %s run %s, at commit %s.\n", f.what(), f.nodeKind, f.path, f.check.Revision)
	fmt.Fprintf(prompt, "It ran: %s\n", strings.Join(f.check.Argv, " "))
	if f.check.Limit > 0 {
		fmt.Fprintf(prompt, "Its limit is %ds.\n", f.check.Limit)
	}
	fmt.Fprintf(prompt, "It %s.\n", checkEnding(f.check))
	if !f.check.Ended.IsZero() && !f.check.Created.IsZero() {
		fmt.Fprintf(prompt, "It ended %ds after it was queued, its wait for pool slots included.\n",
			int64(f.check.Ended.Sub(f.check.Created).Seconds()))
	}
	if len(f.earlier) == 0 {
		prompt.WriteString("It is the first run of this gate at this commit.\n\n")
		return
	}
	fmt.Fprintf(prompt, "It is run %d of this gate at this commit. The runs before it:\n", len(f.earlier)+1)
	for i, run := range f.earlier {
		fmt.Fprintf(prompt, "- run %d %s", i+1, checkEnding(run.check))
		if run.triaged {
			fmt.Fprintf(prompt, ", and its triage found %s", run.triage.Verdict)
			if run.triage.Evidence != "" {
				fmt.Fprintf(prompt, ", quoting %q", run.triage.Evidence)
			}
			if run.triage.Reason != "" {
				fmt.Fprintf(prompt, ": %s", run.triage.Reason)
			}
		}
		prompt.WriteString(".\n")
	}
	prompt.WriteString("\n")
}

// writeWhere writes the Where it ran section: the host the epic lives on, and the first lines the gate printed on each
// stream, which a runner that wraps the gate tends to fill with where it ran the gate and the load there. They are the
// key lines that name no failure (keylines.Failure), since after each stream's first keylines.HeadLines lines the key
// lines keep only failure lines, and the tails may have cut them off. A check that kept no key lines gives the first
// lines of its stderr and stdout tails instead, which may start part way.
func (f triageFacts) writeWhere(prompt *strings.Builder) {
	prompt.WriteString("## Where it ran\n")
	if f.host == "" {
		prompt.WriteString("The store names no host for the epic.\n")
	} else {
		fmt.Fprintf(prompt, "The epic lives on host %s, as the store names it.\n", f.host)
	}
	keyed := strings.Join(f.check.KeyLines, "\n")
	notFailure := func(line string) bool { return !keylines.Failure(line) }
	if first := matchingLines([]string{keyed}, notFailure); len(first) > 0 {
		prompt.WriteString("The first lines the gate printed on each stream, from the start of its output. A runner " +
			"that wraps the gate may say in them where it ran the gate and the load there:\n")
		writeList(prompt, first)
		prompt.WriteString("\n")
		return
	}
	if strings.TrimSpace(keyed) != "" {
		prompt.WriteString("Each line the gate printed first names a failure, so its output does not say where it " +
			"ran.\n\n")
		return
	}
	var first []string
	for _, tail := range []string{f.check.Stderr, f.check.Stdout} {
		first = append(first, firstLines(tail, keylines.HeadLines)...)
	}
	if len(first) == 0 {
		prompt.WriteString("The gate printed nothing, so its output does not say where it ran.\n\n")
		return
	}
	prompt.WriteString("The gate's output kept no key lines. The first lines of its stderr and stdout tails, which " +
		"may start part way through the output; a runner that wraps the gate may say in them where it ran the gate " +
		"and the load there:\n")
	writeList(prompt, first)
	prompt.WriteString("\n")
}

// firstLines returns the first n lines of text that are not blank, as kinds.TriageText reads it and trimmed.
func firstLines(text string, n int) []string {
	var lines []string
	for raw := range strings.Lines(kinds.TriageText(text)) {
		if line := strings.TrimSpace(raw); line != "" {
			lines = append(lines, line)
			if len(lines) == n {
				break
			}
		}
	}
	return lines
}

// writeChange writes the Change section: the diff stat of the change under test from the base to the gate's commit, or
// why it could not be read.
func (f triageFacts) writeChange(prompt *strings.Builder) {
	prompt.WriteString("## The change under test\n")
	switch {
	case f.diffErr != "":
		fmt.Fprintf(prompt, "The change from the base could not be read: %s\n\n", f.diffErr)
	case strings.TrimSpace(f.diffStat) == "":
		fmt.Fprintf(prompt, "The gate's commit changes nothing over the base %s.\n\n", f.base)
	default:
		fmt.Fprintf(prompt, "git diff --stat %s %s:\n```\n%s\n```\n\n", f.base, f.check.Revision, f.diffStat)
	}
}

// writeNamed writes the What the failure names section: the lines that say how the gate failed (keylines.Failure), the
// files and lines, each with whether the change touches its file, and the other error, timeout and kill lines the key
// lines and the output tails hold.
func (f triageFacts) writeNamed(prompt *strings.Builder) {
	prompt.WriteString("## What the failure names\n")
	failures := newest(allMatching(f.check, keylines.Failure))
	files := fileLines(f.check)
	reported := newest(slices.DeleteFunc(allMatching(f.check, triageErrorLine.MatchString), func(line string) bool {
		return slices.Contains(failures, line)
	}))
	if len(failures)+len(files)+len(reported) == 0 {
		prompt.WriteString("Neither the output tails nor the key lines hold a failure line, file line or error " +
			"line.\n\n")
		return
	}
	writeNamedList(prompt, "Failure lines", failures)
	if len(files) > 0 {
		prompt.WriteString("Files and lines:\n")
		for _, ref := range files {
			touched := "the change does not touch it"
			if f.touches(ref) {
				touched = "the change touches this file"
			}
			fmt.Fprintf(prompt, "- %s (%s)\n", ref, touched)
		}
	}
	writeNamedList(prompt, "Other error, timeout and kill lines", reported)
	prompt.WriteString("\n")
}

// touches reports whether the change touches the file ref names, a file and line: a changed path is the file, or ends
// with it after a slash.
func (f triageFacts) touches(ref string) bool {
	file, _, _ := strings.Cut(ref, ":")
	file = strings.TrimPrefix(file, "./")
	return slices.ContainsFunc(f.changed, func(path string) bool {
		return path == file || strings.HasSuffix(path, "/"+file)
	})
}

// writeBase writes the At the base section: how the same command last ended at the base, with the last lines of its
// output tails, or that no run of it there is recorded.
func (f triageFacts) writeBase(prompt *strings.Builder) {
	if f.step {
		return
	}
	prompt.WriteString("## The same gate at the base\n")
	if !f.hasBase {
		fmt.Fprintf(prompt, "No run of the same command at the base %s is recorded.\n\n", f.base)
		return
	}
	fmt.Fprintf(prompt, "The latest run of the same command at the base %s %s.\n", f.base, checkEnding(f.atBase))
	if !f.atBase.Ended.IsZero() && !f.atBase.Created.IsZero() {
		fmt.Fprintf(prompt, "It ended %ds after it was queued.\n",
			int64(f.atBase.Ended.Sub(f.atBase.Created).Seconds()))
	}
	for _, tail := range []struct{ name, text string }{{"stdout", f.atBase.Stdout}, {"stderr", f.atBase.Stderr}} {
		if lines := lastLines(kinds.TriageText(tail.text), triageBaseLines); lines != "" {
			fmt.Fprintf(prompt, "The last lines of its %s:\n```\n%s\n```\n", tail.name, lines)
		}
	}
	prompt.WriteString("\n")
}

// writeItems writes the Open ledger items section: the open items of the failure ledger of the epic's repository that
// relate to the failure, each whole, with its id, why it is listed, its identity and its description; how many other
// items are open and the commands that search them (store.LedgerSlice.OthersLine); or why they could not be read in
// their place; and how the triage names the failure against them.
func (f triageFacts) writeItems(prompt *strings.Builder) {
	prompt.WriteString("## Open ledger items\nThe failure ledger of the epic's repository keeps one item for each " +
		"failure its gates reported that no epic caused. ")
	switch {
	case f.ledgerErr != "":
		fmt.Fprintf(prompt, "Its open items could not be read, so none is listed here: %s\n", f.ledgerErr)
	case len(f.ledger.Items) == 0:
		prompt.WriteString("None of its open items relates to this failure: none was reported by this epic, has a " +
			"package or test the gate's output names, or has this failure's sign.\n")
	default:
		prompt.WriteString("Its open items that relate to this failure, each whole: those this epic reported, those " +
			"whose package or test the gate's output names, and those whose sign is this failure's sign:\n")
		for _, item := range f.ledger.Items {
			fmt.Fprintf(prompt, "- item %d, %s: %s. Said: %s\n", item.ID, relatedWords(item.Why),
				identityLine(item.Identity), orNone(oneLine(item.Identity.Description)))
		}
	}
	if f.ledgerErr == "" {
		prompt.WriteString(f.ledger.OthersLine() + "\n")
	}
	fmt.Fprintf(prompt, triageNamingGuide, strings.Join(store.FailureKinds(), ", "))
	prompt.WriteString("\n")
}

// relatedWords returns the words for why an open item relates to the failure a triage judges: this epic reported it,
// the gate's output names its package or test, or its sign is the failure's.
func relatedWords(why string) string {
	switch why {
	case store.KnownFailureReported:
		return "reported by this epic"
	case store.KnownFailureOutput:
		return "its package or test is in the gate's output"
	default:
		return "its sign is this failure's"
	}
}

// identityLine returns the identity of a ledger item as the Open ledger items section names it: its package, test,
// file, sign and kind, each one line and "(none)" when it is empty.
func identityLine(identity store.FailureIdentity) string {
	return fmt.Sprintf("package %s, test %s, file %s, sign %s, kind %s",
		orNone(oneLine(identity.Package)), orNone(oneLine(identity.Test)), orNone(oneLine(identity.File)),
		orNone(oneLine(identity.Sign)), orNone(oneLine(identity.Kind)))
}

// oneLine returns text with each run of white space made one space, so a field of an item lists on one line.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// orNone returns text, or "(none)" when text is empty.
func orNone(text string) string {
	if text == "" {
		return "(none)"
	}
	return text
}

// triageNamingGuide is the part of the Open ledger items section that says how the triage names the failure: whatever
// its verdict, its item when it is one of the repository's open items, listed above or found by searching the ledger,
// or else its identity, with the kinds an identity may take, which the format's %s is, other when no kind fits. A
// package and a test it gives must appear in the gate's output, or the identity is not kept and the failure is named by
// its sign.
const triageNamingGuide = `Whatever your verdict, name what failed in your return:
- item: when the failure is one of the repository's open items, listed above or found with the commands above, that
  item's id, as an integer. Any open item of the repository is used, listed here or not.
- identity: when it is none of them, the failure's identity: package, as the output's failure lines print it; test, as
  the output prints it, where a subtest may be named by itself, or empty when the failure is in no test; file, the file
  the failure names, or empty when it names none; kind, one of %s, other when no other kind fits; and description,
  what the failure said, in a line or two.
Leave both out when you name neither. A package and a test you give must appear in the gate's output, or the identity
is not kept and the failure is named by its sign instead. A timed-out check whose kept output shows a package and no
test is that package with kind hang and no test.
`

// writeTails writes the Output tails section: the newest part of each stream of the check that orreryd kept, as
// kinds.TriageText reads it, which with the key lines is the text every quote is checked against. A failed step gate's
// tails are kept at a size the node checks' are not, so their section does not state it.
func (f triageFacts) writeTails(prompt *strings.Builder) {
	prompt.WriteString("## Output tails\n")
	if f.step {
		prompt.WriteString("orreryd keeps the newest output of each stream, so a stream may start part way. ")
	} else {
		fmt.Fprintf(prompt, "orreryd keeps the newest %d bytes of each stream, so a stream may start part way. ",
			store.NodeOutputMax)
	}
	prompt.WriteString("Every quote you return is checked against these tails and the key lines below, with runs of " +
		"white space read as one space.\n")
	for _, tail := range []struct{ name, text string }{{"stdout", f.check.Stdout}, {"stderr", f.check.Stderr}} {
		text := strings.TrimRight(kinds.TriageText(tail.text), "\n")
		if strings.TrimSpace(text) == "" {
			fmt.Fprintf(prompt, "### %s\n(empty)\n", tail.name)
			continue
		}
		fmt.Fprintf(prompt, "### %s\n```\n%s\n```\n", tail.name, text)
	}
	prompt.WriteString("\n")
}

// writeKeyLines writes the Key lines section: the key lines of the check that orreryd kept, as kinds.TriageText reads them,
// which every quote is checked against with the tails. A node check's are of its whole output, before its tails were cut.
func (f triageFacts) writeKeyLines(prompt *strings.Builder) {
	if f.step {
		fmt.Fprintf(prompt, "## Key lines\norreryd keeps these lines of the gate's output tails, both streams, in the "+
			"order the gate wrote them: the first %d lines of each stream, and the lines that name a failure, at most "+
			"%d lines and %d bytes in all. A line longer than %d bytes keeps its start and its end around \" ... \".\n",
			keylines.HeadLines, keylines.MaxLines, keylines.MaxBytes, keylines.LineMax)
	} else {
		fmt.Fprintf(prompt, "## Key lines\norreryd keeps these lines of the gate's whole output, both streams, in the "+
			"order the gate wrote them, before the tails above are cut: the first %d lines of each stream, and the "+
			"newest lines that name a failure, such as a failing test, package or lint finding, a panic, a timeout or a "+
			"failed task, at most %d lines and %d bytes in all. A line longer than %d bytes keeps its start and its end "+
			"around \" ... \". A line here may be gone from the tails.\n", keylines.HeadLines, keylines.MaxLines,
			keylines.MaxBytes, keylines.LineMax)
	}
	text := strings.TrimRight(kinds.TriageText(strings.Join(f.check.KeyLines, "\n")), "\n")
	if strings.TrimSpace(text) == "" {
		prompt.WriteString("(none)\n\n")
		return
	}
	fmt.Fprintf(prompt, "```\n%s\n```\n\n", text)
}

// triageGuide is the part of a triage's prompt that says how to weigh the facts and what to return.
const triageGuide = `## How to decide
- environment: the machine the gate ran on failed it, not the change. A lint or test run cut short by its own time
  budget or a timeout while the load was far above the CPU count, a lost connection or box, a full disk, or a killed
  process are such failures, when nothing points at the change. An exit of 75 is the gate's own word that its
  environment failed it, and its output says how; weigh it as such, with the earlier runs.
- flake: the gate failed by chance and would pass if run again as it is: a test known to be timing-sensitive or racy
  failed, the change does not touch it or what it tests, and nothing in the change makes it fail.
- change: the change under test failed the gate. A failing test, a lint finding or a build error in code the change
  touches, or a failure the same gate does not show at the base, points here.

Weigh the facts against each other rather than any one alone. A heavy load is no proof: a change can make a test hang,
and a hang under load reads as a timeout. Ask whether the same gate passed at the base, whether the failing test,
package or file is one the change touches, and whether the earlier runs of this gate failed the same way. A gate that
failed the same way again after a rerun is less likely a flake. When the facts do not settle it, answer change.

You may read files in this worktree, which is checked out at the gate's commit, run read-only git commands such as
git log, git show and git diff, and run the orrery failures commands the Open ledger items section names. Do not run
the gate, its tests, builds or linters: the machine may be loaded, and the facts above are what you judge.

## Return
Return status done, with:
- verdict: environment, flake or change.
- evidence: for environment or flake, the line or lines of the output tails or key lines above that show it, one per
  line, copied exactly as they stand. Each is checked against the tails and key lines, and a verdict whose evidence is
  not found there counts as change. Leave it empty for change.
- citation: for change, the failing test or lint line copied exactly from the tails or key lines, such as its --- FAIL
  line or its file:line finding. Leave it empty when they show none.
- reason: why, in one or two sentences.
- item or identity: as the Open ledger items section above says. Leave both out when you name neither.
`

// checkEnding names how check ended: it did not run, it was lost at a restart, it ran past its limit and was killed,
// or it exited with its exit.
func checkEnding(check store.NodeCheck) string {
	switch {
	case check.NotRun == store.LostAtRestart:
		return "was lost at a restart of orreryd"
	case check.NotRun != "":
		return "did not run: " + check.NotRun
	case check.TimedOut:
		return fmt.Sprintf("ran past its limit and was killed (exit %d)", check.Exit)
	case check.Exit == store.EnvironmentExit:
		return fmt.Sprintf("exited %d, the exit by which a gate says by convention that its environment failed it, "+
			"not the change: its box went away, its run was killed, or it found no slot or grant", check.Exit)
	}
	return fmt.Sprintf("exited %d without running past its limit", check.Exit)
}

// allMatching returns the lines of check's key lines, then its stderr and then its stdout (checkTexts), that match
// reports, as matchingLines reads them.
func allMatching(check store.NodeCheck, match func(string) bool) []string {
	return matchingLines(checkTexts(check), match)
}

// matchingLines returns the lines of texts, in order, as kinds.TriageText reads them and trimmed, that are not blank
// and that match reports of the line with its newline taken off, each once.
func matchingLines(texts []string, match func(string) bool) []string {
	var lines []string
	for _, text := range texts {
		for raw := range strings.Lines(kinds.TriageText(text)) {
			line := strings.TrimSpace(raw)
			if line != "" && match(strings.TrimSuffix(raw, "\n")) && !slices.Contains(lines, line) {
				lines = append(lines, line)
			}
		}
	}
	return lines
}

// fileLines returns the source files and lines check's output names, such as tmuxctl_test.go:533 or FooSpec.scala:12,
// each once, in the order allMatching reads them, keeping the newest triageFactLines of them.
func fileLines(check store.NodeCheck) []string {
	var refs []string
	for _, text := range checkTexts(check) {
		read := kinds.TriageText(text)
		for _, at := range triageFileLine.FindAllStringIndex(read, -1) {
			ref := read[at[0]:at[1]]
			if networkAddress(read, at[0], at[1]) || slices.Contains(refs, ref) {
				continue
			}
			refs = append(refs, ref)
		}
	}
	return newest(refs)
}

// networkAddresses are the words that put a network address after them in a tool's output, such as Go's dial tcp
// proxy.golang.org:443 or a DNS lookup's lookup host:53.
func networkAddresses() []string {
	return []string{"tcp ", "udp ", "tcp4 ", "tcp6 ", "dial ", "lookup ", "connect to ", "://"}
}

// networkAddress reports whether the file and line text[start:end] matched is a host and port instead: it follows a word
// networkAddresses names, or user@ or a URL's scheme, or a path follows it, as in a URL's host:port/path.
func networkAddress(text string, start, end int) bool {
	before := text[:start]
	if strings.HasSuffix(before, "@") || strings.HasPrefix(text[end:], "/") {
		return true
	}
	for _, word := range networkAddresses() {
		if strings.HasSuffix(before, word) {
			return true
		}
	}
	return false
}

// checkTexts returns the texts of check's output that a triage's facts are drawn from, in the order they are read: its
// key lines, which come from the whole output and so hold its first lines, then its stderr and its stdout tails, which
// hold its newest lines.
func checkTexts(check store.NodeCheck) []string {
	return []string{strings.Join(check.KeyLines, "\n"), check.Stderr, check.Stdout}
}

// newest returns the last triageFactLines of lines, all of them when there are no more.
func newest(lines []string) []string {
	if len(lines) <= triageFactLines {
		return lines
	}
	return lines[len(lines)-triageFactLines:]
}

// lastLines returns the last n lines of text that are not blank, joined by newlines.
func lastLines(text string, n int) string {
	var lines []string
	for raw := range strings.Lines(text) {
		if line := strings.TrimRight(raw, "\n"); strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// writeList writes each of lines as an item of a list.
func writeList(prompt *strings.Builder, lines []string) {
	for _, line := range lines {
		fmt.Fprintf(prompt, "- %s\n", line)
	}
}

// writeNamedList writes lines under name as a list, and nothing when lines is empty.
func writeNamedList(prompt *strings.Builder, name string, lines []string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(prompt, "%s:\n", name)
	writeList(prompt, lines)
}
