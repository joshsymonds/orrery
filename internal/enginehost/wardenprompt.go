package enginehost

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// Byte sizes wardenBytesText writes in.
const (
	wardenMiB = 1 << 20
	wardenGiB = 1 << 30
)

// WardenPromptInput is what WardenPrompt writes a warden step's prompt from. Board is the host's board as the step reads
// it, and Load is the host's load, with LoadErr saying why the load could not be read. Exceptional holds the marked runs
// with no task that the step rules on. Wake is the wake that started the step, and Last is what the warden's previous
// step decided, when it has one. Told is the notice of the warden that stands with the owner, when Standing says one
// does. Reports is the faults the warden reported that the failure ledger still holds, under Home, the repository the
// warden's steps run in.
type WardenPromptInput struct {
	Preview     *JudgePreview `json:"preview,omitempty"`
	Board       grants.Board
	Load        node.Load
	LoadErr     string
	Exceptional []ExceptionalRun
	Wake        grants.WardenWake
	Last        string
	Told        WardenTold
	Standing    bool
	Home        string
	Reports     WardenReports
}

// wardenRole opens a warden prompt. Its one %s is the host. It says what the warden is for, in the engine's words: to
// prevent congestion on the machine and rescue it when it occurs, with overpacking as the danger and underpacking as
// the warden's to fix at each look.
const wardenRole = `You are the warden of host %s. Your job is to prevent congestion on this machine, and to rescue it
when congestion occurs. Captures, node checks and step gates queue for its memory and CPU. The engine admits each by
what it counts: a sized run is counted at its whole size from its grant on, whether or not it uses it, and an unsized
run, one whose expected cost is unmeasured, counts as nothing and is admitted by the machine's readings, one per fresh
reading. That count is not the machine, and it errs both ways. Owner (2026-12-17): “I'd prefer machines slightly overpacked than underpacked.”
Overpacking is the danger: distinguish slight CPU oversubscription from exhausting memory. In particular, runs admitted past the
machine's real memory fail or stall every run beside them, and a run granted moments ago has not grown to its size
yet, so room a reading shows may already be spoken for. Underpacking is yours to fix at this look: when requests wait
while the readings show room that the running work will not take, admit them, as many as that room holds. Judge the
board below. Act when a choice fixes what you see; look again with nextCheckSeconds when you need a later reading to
judge. You are read-only: you change nothing except through the choice you return, and the engine carries it out. Each
wake is a new step with no memory of earlier ones, so judge from this prompt and from what the query tools read, not
from earlier steps.

The owner's words (2026-12-11): "give it some sensible default data, but give it a way to query for both the box
performance currently, historically, and performance metrics for that command." So this prompt carries a small default
slice of the board and the runs, enough to judge it, and seven query tools read the rest. Each is reached as the MCP tool
of its name, or as orrery tool NAME with its JSON arguments on stdin. None of them changes anything.
- machine_now {"machine":...}: the newest readings of a machine and every run counted on it, each with its whole pulse.
  It reads the rest of a run's processes beyond the five the prompt shows.
- machine_history {"machine":...,"minutes":...}: at most 60 rows of low, mean and high busy CPUs, memory and gate CPU
  over a window of the 14 days kept.
- command_metrics with {"grant":<grant>}, or with {"argv":[...],"project":<repository>}: a command's runs beyond the
  past runs the prompt shows, and every ruling on a grant beyond the five shown.
- failure_list with {"kind":"hang","open":true}, and failure_get with {"item":<n>}: the known hangs beyond those the
  prompt lists. failure_get reads one item whole, with its occurrences.

Prefer authenticated destination readings, even without a node. Without observations, machine_now gives an
instance's size and runs, and machine_history gives only its runs' loads at start and end.

The slice is meant to be enough to judge the board. Query only for what it does not show, since requests wait on the
machine while you read.

Weigh the section "Your owner's priorities" first when this prompt has one: it holds what the owner wants of this work,
in the owner's words, and your choice is measured against it. The code wakes and informs; the ruling decides. A step
woken for owner guidance says once, through tell, what in the guidance its choices cannot carry out.
An exceptional wake says what woke it. A stall is how long a run has gone with no progress.
A stalled run whose processes sit idle is the usual sign of a hang, though a stalled run still using its processes may
be slow instead. A run let go on is asked about again at the look it names, at its next point, or at a longer stall.
Judge a run's progress from its pulse before its age. The pulse is the run's own processes sampled as it runs, and it
counts only those, not the host's other work. A run's age says how long it has run, not whether it moves. A client
waiting on a daemon such as nix-daemon shows as idle while the daemon works, its bytes as well as its CPU, so a
binary-cache download that nix-daemon makes reads as idle.
Stop is for a run that is broken, whoever broke it, and not for one that is only slow. A stop ends the run now and keeps
its output. A node check ends as stopped by a ruling, with the reason and its output, which its triage reads. An
integrate's reproduction ends unjudged, and its integrate goes on. A command run ends stopped.
`

// wardenChoices closes a warden prompt: the choices a step may make and what the engine does with each.
const wardenChoices = `
Return one choice as JSON, for example {"choice":"wait","reason":"the runs granted a moment ago are still
growing","nextCheckSeconds":60}. The
fields are choice, the arguments of that choice, reason, which says why you decided as you did, and nextCheckSeconds,
which asks for a check of this host after that many seconds (0 asks for none). Any choice may carry nextCheckSeconds.
Any choice but tell may carry cleared, true when what your standing notice says no longer holds: the engine then
alerts the owner once that it cleared, with your reason and this board.

- reorder: requests, the ids of waiting requests in the order they should run. The engine moves those requests to the
  front of the queue in that order.
- cancel: capture, the ref of a queued or running capture, and reason, the reason the capture records. The engine ends
  that capture as cancelled by the warden and gives its briefs back to waiting, which wakes its epic's gatherer.
- ask: epic, briefs, the ids of the briefs the question concerns, and ask, the question. The engine messages that
  epic's gatherer, or the next one.
- wait: keep the queue as it is.
- tell: cause and words, one notice for the owner, for what is the owner's call. The engine sends the owner the words
  and this board under the cause, and alerts the owner only when the cause is not the standing notice's. Name
  nextCheckSeconds with it, so that you look again and can return cleared once it no longer holds.
- report: cause and words, a fault of the engine. The engine records the words and this board in the failure ledger
  under the cause, and tells the owner nothing.
- let_run: run, the grant of an exceptional run listed above, and nextCheckSeconds, above zero, after which the run is
  looked at again. The run goes on until then.
- rerun: run, the grant of an exceptional run listed above, and reason. The engine stops the run to rerun it on its own
  host.
- move: run, the grant of an exceptional run listed above, and host, the other host the run reruns on, and reason. The
  engine stops the run to rerun it on that host.
- stop: run, the grant of an exceptional command run or node check listed above, and reason. The engine ends that run
  now, with the reason as its end, and nothing reruns it.
- admit: requests, the ids of waiting requests, and reason. It waives what the engine judges on a machine: the reasons
  memory, cores, gpu, vram, settling, host unread, awaiting a fresh reading, and unsized with no reading. Host unread
  means the engine could not read this host's figures, not that the host cannot run work. Unsized with no reading
  means the request is unsized and its machine has no reading the engine could judge it by, so nothing but an admit
  starts it. The engine admits each named request whatever room it counts, as soon as its pool members are ready, and
  records you as its maker with your reason. It waives no pool rule: a request that waits on cap, members or listing
  is refused here, and runs when that wait ends. A request awaiting Warden needs a fleet member ruling. Host admit
  cannot grant it. Only the fleet Warden can approve a destination or defer it for another look.
`

// WardenPrompt returns the prompt of one warden step, written from in. It holds the warden's role, who hears what
// (wardenOwnerRole), the board of the host, the marked runs the step rules on, why the step woke, what the previous
// step decided when there is one, the notice of the warden that stands with the owner, the faults it reported that
// the failure ledger still holds, and the choices. It holds no epic's history: a step judges from the board and those
// alone.
func WardenPrompt(in WardenPromptInput) string {
	var out strings.Builder
	fmt.Fprintf(&out, wardenRole, JudgeText(in.Board.Host, judgeLabelBytes))
	out.WriteString(wardenOwnerRole)
	out.WriteString(estimateAdvice)
	out.WriteString(judgeDirection)
	out.WriteString(JudgeView(in.Preview))
	out.WriteString(wardenBoardText(in))
	if len(in.Exceptional) != 0 {
		out.WriteString(WatchdogPriorities)
	}
	out.WriteString(JudgeText(wardenExceptionalText(in.Board.At, in.Exceptional), judgeExceptionalBytes))
	out.WriteString(JudgeText(wardenWakeText(in.Wake), judgeWakeBytes))
	if in.Last != "" {
		fmt.Fprintf(&out, "\nYour last step decided: %s\n", JudgeText(in.Last, judgeNoteBytes))
	}
	out.WriteString(JudgeText(wardenToldText(in.Told, in.Standing, wardenBoardHead), judgeStandingBytes))
	out.WriteString(
		JudgeText(wardenReportsText(in.Home, QueueWardenName(in.Board.Host), in.Reports), judgeStandingBytes),
	)
	return JudgeText(out.String(), judgeBodyBytes-len(wardenChoices)) + wardenChoices
}

// wardenBoardText returns the board of the host of in: its running and waiting requests, then the host's state and
// load. A host whose state was not read says since when its reads have failed, for how long, and the last one's error.
func wardenBoardText(in WardenPromptInput) string {
	board := in.Board
	var out strings.Builder
	fmt.Fprintf(&out, "\n"+wardenBoardHead+"%s, read at %s.\n", board.Host, board.At.UTC().Format(time.RFC3339))
	fmt.Fprintf(&out, "Running (%d):\n", len(board.Running))
	if len(board.Running) == 0 {
		out.WriteString("- none\n")
	}
	for _, run := range firstRows(board.Running) {
		memory := "memory now unread"
		if run.CurrentSeen {
			memory = "memory now " + wardenBytesText(float64(run.Current))
		}
		expected := wardenExpectedText(board.Host, run.Expected)
		fmt.Fprintf(&out, "- ref %s, grant %s, epic %s, kind %s, argv %s. Expected %s; %s; running %s%s.\n",
			run.Ref, run.Grant, run.Epic, run.Kind, JudgeCommand(run.Command, true), expected,
			memory, wardenAgeText(board.At, run.Since), wardenAdmitText(run.Admit))
		out.WriteString(run.Comparison)
	}
	if n := len(board.Running) - judgeRows; n > 0 {
		fmt.Fprintf(&out, "- %d more running; %s\n", n, boardCall("", board.Running[judgeRows].Grant, ""))
	}
	fmt.Fprintf(&out, "Waiting (%d), in queue order:\n", len(board.Waiting))
	if len(board.Waiting) == 0 {
		out.WriteString("- none\n")
	}
	for _, wait := range firstRows(board.Waiting) {
		expected := wardenExpectedText(board.Host, wait.Expected)
		fmt.Fprintf(&out, "- request %s, ref %s, epic %s, kind %s, argv %s. Expected %s; waited %s; reason %s%s.\n",
			wait.Request, wait.Ref, wait.Epic, wait.Kind, JudgeCommand(wait.Command, true), expected,
			wardenAgeText(board.At, wait.Since), wardenReasonText(board.Host, wait), wardenAdmitText(wait.Admit))
		out.WriteString(wait.Comparison)
	}
	if n := len(board.Waiting) - judgeRows; n > 0 {
		fmt.Fprintf(&out, "- %d more waiting; %s\n", n, boardCall(board.Waiting[judgeRows].Request, "", ""))
	}
	sample := board.Sample
	switch {
	case sample.Read:
		state := sample.State
		pressure := "pressure not read"
		if state.PressureRead {
			pressure = fmt.Sprintf("pressure some avg10 %.2f", state.PressureSomeAvg10)
		}
		fmt.Fprintf(&out, "Host: %s, memory %s available of %s, %.1f of %d CPUs busy.\n", pressure,
			wardenBytesText(float64(state.MemAvailable)), wardenBytesText(float64(state.MemTotal)),
			state.BusyCPUs, state.CPUs)
		gateCPUs := float64(state.CPUs) * sample.GateSliceCPUPercent / 100
		fmt.Fprintf(&out, "Gate slice: %s of %s memory, %.1f%% of %d CPUs (%.1f CPUs).\n",
			wardenBytesText(float64(state.GateSliceMemory)), wardenBytesText(float64(state.MemTotal)),
			sample.GateSliceCPUPercent, state.CPUs, gateCPUs)
	case sample.At.IsZero():
		out.WriteString("Host state not sampled yet.\n")
	default:
		fmt.Fprintf(&out, "Host state not read: reads have failed since %s, for %s, the last with: %s.\n",
			sample.UnreadSince.UTC().Format(time.RFC3339), wardenAgeText(board.At, sample.UnreadSince), sample.Unread)
	}
	if in.LoadErr != "" {
		fmt.Fprintf(&out, "Load: not read: %s.\n", in.LoadErr)
	} else {
		fmt.Fprintf(&out, "Load: %.0f%% of CPUs over one minute; memory %.0f%% in use.\n",
			in.Load.LoadPercent, in.Load.MemoryPercent)
	}
	return JudgeText(out.String(), judgeBoardBytes)
}

// wardenAdmitText returns what a board line says of the ruling admit, which admitted its request whatever room the
// engine counted on its machines: who made it and why, after "; ". It returns "" when no ruling admitted the request.
func wardenAdmitText(admit grants.AdmitRuling) string {
	if admit.Request == "" {
		return ""
	}
	return fmt.Sprintf(
		"; admitted whatever room the engine counts by %s: %s",
		admit.Maker,
		JudgeText(admit.Reason, 100),
	)
}

// hangDescriptionRunes is how many characters of a hang item's description the ruling's text shows.
const hangDescriptionRunes = 200

// RulingLines returns the lines of the Earlier rulings section of a ruling on ex's run: one line for each ruling in
// ex.Rulings, newest first, and then, when ex.RulingsMore counts more rulings on the grant, the line that says how many
// and that command_metrics reads them. It returns the line that says why the rulings were not read in their place when
// ex.RulingsErr is set, and no line when the run has no earlier ruling.
func RulingLines(ex ExceptionalRun) []string {
	if ex.RulingsErr != "" {
		return []string{"The earlier rulings on this run could not be read: " + ex.RulingsErr + "."}
	}
	lines := make([]string, 0, len(ex.Rulings)+1)
	for _, ruling := range ex.Rulings {
		lines = append(lines, "- "+rulingLine(ruling))
	}
	if ex.RulingsMore > 0 {
		count := fmt.Sprintf("%d more rulings on this run are", ex.RulingsMore)
		if ex.RulingsMore == 1 {
			count = "1 more ruling on this run is"
		}
		grant, err := json.Marshal(ex.Run.Grant)
		if err != nil {
			return append(lines, fmt.Sprintf("%s not listed here; cannot encode grant: %v", count, err))
		}
		lines = append(lines, fmt.Sprintf(`%s not listed here; command_metrics with {"grant":%s} reads them.`,
			count, grant))
	}
	return lines
}

// rulingLine returns one ruling as a ruling's lines name it: its time in UTC, its choice, the delay of its look for a
// let_run, and its reason, quoted.
func rulingLine(ruling store.RunRuling) string {
	choice := ruling.Choice
	if !ruling.NextLook.IsZero() {
		choice = fmt.Sprintf("%s for %ds", choice, int64(ruling.NextLook.Sub(ruling.At)/time.Second))
	}
	return fmt.Sprintf("%s %s, %q", ruling.At.UTC().Format("15:04"), choice, JudgeText(ruling.Reason, judgeFieldBytes))
}

// HangLines returns the lines of the Known hangs section of a ruling on ex's run: a head that says how many of the open
// hang items are shown, one line for each item (hangLine), and the ledger's line of the other open items. With no open
// hang item it says so and gives the ledger's line alone. It returns the line that says why the items were not read in
// their place when ex.HangsErr is set.
func HangLines(ex ExceptionalRun) []string {
	if ex.HangsErr != "" {
		return []string{"The known hangs could not be read: " + ex.HangsErr + "."}
	}
	if ex.Hangs.Open == 0 {
		return []string{"No hang item is open.", ex.Hangs.Ledger.OthersLine()}
	}
	lines := []string{fmt.Sprintf("(%d of %d open, newest first)", len(ex.Hangs.Items), ex.Hangs.Open)}
	for _, item := range ex.Hangs.Items {
		lines = append(lines, "- "+hangLine(item))
	}
	return append(lines, ex.Hangs.Ledger.OthersLine())
}

// hangLine returns one open hang item: its id, its package, its test when it has one, its occurrence count, when it last
// occurred in UTC, and its description cut to hangDescriptionRunes characters.
func hangLine(item store.FailureItem) string {
	id := item.Identity
	fields := []string{fmt.Sprintf("#%d %s", item.ID, orNone(id.Package))}
	if id.Test != "" {
		fields = append(fields, id.Test)
	}
	description := strings.Join(strings.Fields(judgeSafe(id.Description)), " ")
	return strings.Join(append(fields,
		fmt.Sprintf("%d occurrences", item.Occurrences),
		"last "+hangTimeText(item.Newest.Created),
		fmt.Sprintf("%q", firstRunes(description, hangDescriptionRunes)),
	), ", ")
}

// hangTimeText returns when a hang item last occurred, as 01-02 15:04 UTC, or unknown when it is not known.
func hangTimeText(at time.Time) string {
	if at.IsZero() {
		return "unknown"
	}
	return at.UTC().Format("01-02 15:04") + " UTC"
}

// firstRunes returns the first limit characters of text, or all of it when it holds no more.
func firstRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// RunEndText returns how a past run of a command ended by a ruling, as a history row says it: the ruling that stopped it
// with its choice, its time and its reason, and that no output was kept when it kept none; and the last ruling made on its
// grant while it ran, unless that is the ruling that stopped it. It returns "" for a run no ruling touched.
func RunEndText(run store.ProcessRun) string {
	var parts []string
	stopped := run.StopChoice != ""
	if stopped {
		parts = append(parts, fmt.Sprintf("stopped by a ruling (%s) at %s, %q",
			run.StopChoice, wardenStartedText(run.Ended), run.StopReason))
		if run.NoOutput {
			parts = append(parts, "no output was kept")
		}
	}
	last := run.LastRuling
	sameAsStop := stopped && last != nil && last.Choice == run.StopChoice && last.Reason == run.StopReason
	if last != nil && !sameAsStop {
		parts = append(parts, fmt.Sprintf("last ruling %s, %q", last.Choice, last.Reason))
	}
	return strings.Join(parts, "; ")
}

// wardenMemorySection returns a section of the ruling's memory, such as the earlier rulings or the known hangs, under its
// head: each line indented under it, or the head with none when there are no lines.
func wardenMemorySection(head string, lines []string) string {
	if len(lines) == 0 {
		return fmt.Sprintf("  %s: none.\n", head)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "  %s:\n", head)
	for _, line := range lines {
		fmt.Fprintf(&out, "  %s\n", line)
	}
	return out.String()
}

// wardenExceptionalText returns the marked runs the step rules on, read at at. For each run it holds the grant and mark,
// what woke the step for it, what the run is for, its machine, its normal time and points, how long it has run, whether
// its holder holds its lock and has not answered its re-attach, since when, its pulse, its command's history, the
// earlier rulings on its grant, the known hangs of its repository, its newest output and key lines, and the choices it
// may take. It returns "" when the step rules on no run.
func wardenExceptionalText(at time.Time, runs []ExceptionalRun) string {
	if len(runs) == 0 {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out,
		"\nExceptional runs you rule on (%d): each was woken by a stall, a point or a due look, and has no task.\n",
		len(runs))
	if n := len(runs) - judgeRows; n > 0 {
		fmt.Fprintf(&out, "%d more exceptional; %s\n", n, boardCall("", runs[judgeRows].Run.Grant, ""))
	}
	for _, ex := range firstRows(runs) {
		run := ex.Run
		fmt.Fprintf(&out, "- Grant %s, mark %s: %s.\n", run.Grant, wardenMarkText(run.Mark), ex.Purpose)
		fmt.Fprintf(&out, "  Woken by: %s.\n", wardenWokenText(run, ex.Woken))
		fmt.Fprintf(&out, "  %s; %s; failure point %s, disaster point %s; running %s.\n",
			wardenMachineText(run.Machine), wardenNormalText(run), wardenPointText(run.Point),
			wardenPointText(run.Disaster), wardenAgeText(at, run.Since))
		if ex.AttachWait.Waiting {
			fmt.Fprintf(&out, "  Its holder holds its lock and has not answered its re-attach, since %s.\n",
				ex.AttachWait.Since.UTC().Format(time.RFC3339))
		}
		for _, line := range PulseLines(ex.Pulse, at) {
			fmt.Fprintf(&out, "  %s\n", line)
		}
		out.WriteString(ex.FleetContext())
		out.WriteString(wardenHistoryText(ex))
		out.WriteString(wardenMemorySection("Earlier rulings on this run", RulingLines(ex)))
		out.WriteString(wardenMemorySection("Known hangs", HangLines(ex)))
		fmt.Fprintf(&out, "  Newest output: %s.\n", wardenNewestText(JudgeText(ex.Newest, judgeLineBytes)))
		out.WriteString(JudgeText(wardenKeyLinesText(ex.KeyLines), judgeNoteBytes))
		fmt.Fprintf(&out, "  Choices it may take: %s.\n", wardenChoiceNames(ex.Choices))
	}
	return out.String()
}

// wardenMachineText returns the machine a run reported, or that none was reported.
func wardenMachineText(machine string) string {
	if machine == "" {
		return "machine not reported"
	}
	return "machine " + machine
}

// wardenNormalText returns the normal run time of run and how many runs it is read from, or that it is unmeasured.
func wardenNormalText(run grants.BoardRun) string {
	if run.Normal <= 0 || run.NormalRuns <= 0 {
		return "normal time unmeasured"
	}
	return fmt.Sprintf("normal %s from %d runs", wardenDuration(run.Normal), run.NormalRuns)
}

// wardenMarkText returns the mark of a run, or none when it has none: a run woken by a stall or a look may have no mark.
func wardenMarkText(mark grants.RunMark) string {
	if mark == "" {
		return epicReasonNone
	}
	return string(mark)
}

// wardenWokenText returns what woke the step for run, as the wakes that named it give it, one part for each, or None
// when no wake named the run. A stall names the stall, the stall point and how many passing runs it is read from; a
// failure or disaster point names the point and its offset from the run's start; a look names the look an earlier
// ruling asked for and when it fell due.
func wardenWokenText(run grants.BoardRun, woken []grants.WokenRun) string {
	if len(woken) == 0 {
		return "None"
	}
	parts := make([]string, 0, len(woken))
	for _, wake := range woken {
		parts = append(parts, wardenWokenPartText(run, wake))
	}
	return strings.Join(parts, "; ")
}

// wardenWokenPartText returns one wake of run as a part of wardenWokenText.
func wardenWokenPartText(run grants.BoardRun, wake grants.WokenRun) string {
	switch wake.For {
	case grants.WakeForStall:
		return fmt.Sprintf("the stall of %s, past the stall point of %s, which is read from %d passing runs",
			wardenDuration(wake.Stall), wardenDuration(wake.StallPoint), wake.StallPointRuns)
	case grants.WakeForFailure:
		return "the failure point, " + wardenDuration(run.Point) + " after its start"
	case grants.WakeForDisaster:
		return "the disaster point, " + wardenDuration(run.Disaster) + " after its start"
	case grants.WakeForLook:
		return "the look an earlier ruling asked for, which fell due at " + wake.LookAt.UTC().Format(time.RFC3339)
	}
	return string(wake.For)
}

// wardenPointText returns an exceptional point as an offset from the run's start, or none when the run has no point.
func wardenPointText(point time.Duration) string {
	if point <= 0 {
		return epicReasonNone
	}
	return wardenDuration(point)
}

// wardenNewestText returns the newest line a run printed, quoted, or none when it has printed no line.
func wardenNewestText(newest string) string {
	if newest == "" {
		return epicReasonNone
	}
	return fmt.Sprintf("%q", newest)
}

// wardenHistoryText returns the history of the command of ex: its past runs, newest first, each with when it started,
// its exit, how long it ran, its machine, whether it was killed, and how a ruling ended it (RunEndText). It says why the
// history was not read when it was not.
func wardenHistoryText(ex ExceptionalRun) string {
	if ex.HistoryErr != "" {
		return fmt.Sprintf("  History not read: %s.\n", ex.HistoryErr)
	}
	if len(ex.History) == 0 {
		return "  History: no past run of this command.\n"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "  History of this command, newest first (%d):\n", len(ex.History))
	for _, past := range ex.History {
		ending := RunEndText(past)
		if ending != "" {
			ending = ", " + ending
		}
		fmt.Fprintf(&out, "  - started %s, %s, ran %s, %s%s%s, %s\n", wardenStartedText(past.Started),
			wardenExitText(past.Exit), wardenDuration(time.Duration(past.RunUsec)*time.Microsecond),
			wardenMachineText(past.Machine), wardenKilledText(past.Killed), ending,
			LongestStallText(past.LongestStallUsec))
	}
	return out.String()
}

// wardenStartedText returns when a past run started, or unknown when the store does not know.
func wardenStartedText(started time.Time) string {
	if started.IsZero() {
		return "unknown"
	}
	return started.UTC().Format(time.RFC3339)
}

// wardenExitText returns the exit code of a past run, or that it is unknown.
func wardenExitText(exit *int) string {
	if exit == nil {
		return "exit unknown"
	}
	return fmt.Sprintf("exit %d", *exit)
}

// wardenKilledText returns ", killed" for a past run that was killed, and nothing otherwise.
func wardenKilledText(killed *bool) string {
	if killed != nil && *killed {
		return ", killed"
	}
	return ""
}

// wardenKeyLinesText returns the key lines of a run, one each, or that it has none.
func wardenKeyLinesText(lines []string) string {
	if len(lines) == 0 {
		return "  Key lines: none.\n"
	}
	var out strings.Builder
	out.WriteString("  Key lines:\n")
	for _, line := range lines {
		fmt.Fprintf(&out, "  - %s\n", line)
	}
	return out.String()
}

// wardenChoiceNames returns the names of the choices a run may take, in order.
func wardenChoiceNames(choices []ExceptionalChoice) string {
	names := make([]string, len(choices))
	for i, choice := range choices {
		names[i] = string(choice)
	}
	return strings.Join(names, ", ")
}

// wardenWakeText returns why the step woke: the reasons that fired and one line per fact that fired.
func wardenWakeText(wake grants.WardenWake) string {
	reasons := make([]string, len(wake.Reasons))
	for i, reason := range wake.Reasons {
		reasons[i] = string(reason)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\nWoken at %s by %s.\n", wake.At.UTC().Format(time.RFC3339), strings.Join(reasons, ", "))
	for _, why := range wake.Why {
		fmt.Fprintf(&out, "- %s\n", why)
	}
	return out.String()
}

// wardenExpectedText returns what a request on the board of host is expected to cost: its peak memory, its CPU time,
// its run time and the cores it is expected to keep busy when it is sized, and unmeasured when it is not. A request
// judged on another machine than host, such as a gate box, says so: it waits for that machine's room or reading, not
// for this host's.
func wardenExpectedText(host string, expected grants.Expectation) string {
	elsewhere := expected.Machine != "" && expected.Machine != host
	if !expected.Measured {
		if elsewhere {
			return "unmeasured, judged on machine " + expected.Machine + ", not this host"
		}
		return "unmeasured"
	}
	run := "run unmeasured"
	if expected.RunUsec > 0 {
		run = "run " + wardenDuration(time.Duration(expected.RunUsec)*time.Microsecond)
	}
	cpu := (time.Duration(expected.CPUUsec) * time.Microsecond).Seconds()
	text := fmt.Sprintf("peak %s, %.1f CPU-s, %s, %.1f cores",
		wardenBytesText(float64(expected.PeakBytes)), cpu, run, expected.Cores())
	if elsewhere {
		text += fmt.Sprintf(", judged on machine %s, not this host", expected.Machine)
	}
	return text
}

// wardenReasonText returns why a waiting request on the board of host does not run yet: its reason, and the machine
// the engine judged that reason on when that is not host, such as a gate box the request may also run on. A request
// with routes waits for the reason of one of its places, so the reason alone would read as this host's when it is
// another's. An empty host names any machine the reason was judged on.
func wardenReasonText(host string, wait grants.BoardWait) string {
	if wait.MemberRejection != "" {
		return wait.MemberRejection
	}
	if wait.ReasonOn == "" || wait.ReasonOn == host {
		return string(wait.Reason)
	}
	return fmt.Sprintf("%s on machine %s", wait.Reason, wait.ReasonOn)
}

// wardenAgeText returns how long before now since was, to the second. A since after now reads as 0s.
func wardenAgeText(now, since time.Time) string {
	return wardenDuration(now.Sub(since))
}

// wardenDuration returns d to the second, as a duration reads, such as 1m30s. A negative d reads as 0s.
func wardenDuration(d time.Duration) string {
	return max(d, 0).Round(time.Second).String()
}

// wardenBytesText returns a byte count in GiB from one GiB up, and in MiB below it.
func wardenBytesText(bytes float64) string {
	if bytes >= wardenGiB {
		return fmt.Sprintf("%.1f GiB", bytes/wardenGiB)
	}
	return fmt.Sprintf("%.0f MiB", bytes/wardenMiB)
}
