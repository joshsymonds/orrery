package enginehost

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// QueueWardenName returns the name of the queue warden of host. A warden's name keys its notice with the owner and
// heads the sign of each fault it reports.
func QueueWardenName(host string) string {
	return "queue warden on " + host
}

// FleetWardenName returns the name of the fleet warden that runs on controller, as QueueWardenName names a queue warden.
func FleetWardenName(controller string) string {
	return "fleet warden on " + controller
}

// WardenTold is the notice of a warden that stands with the owner: Cause is what it is about, as the warden named it,
// Text is its words and then the board they were told with, and At is when the owner was first told of the cause. A
// notice told before tells named their cause has none.
type WardenTold struct {
	Cause string
	Text  string
	At    time.Time
}

// WardenOwner is how a warden reaches the owner. One notice stands for each warden at a time, under the warden's name
// (QueueWardenName, FleetWardenName), and the cause it was told under decides what a later tell does.
type WardenOwner interface {
	// Told returns the notice that stands for warden, and false when none stands.
	Told(ctx context.Context, warden string) (WardenTold, bool)
	// Tell tells the owner text under cause, and reports whether the owner was alerted. A tell under the cause of the
	// notice that stands changes that notice's text in place and alerts no one. Any other tell replaces the notice that
	// stands, and alerts the owner once.
	Tell(ctx context.Context, warden, cause, text string) bool
	// Clear alerts the owner once that the notice that stands for warden no longer holds, with text, and reports whether
	// a notice stood. When none stands it does nothing.
	Clear(ctx context.Context, warden, text string) bool
}

// WardenLedger is the part of the failure ledger a warden records its faults in and reads them back from.
// *store.Store satisfies it.
type WardenLedger interface {
	RecordFailure(ctx context.Context, rec store.FailureRecord, at time.Time) error
	FailureItems(ctx context.Context, filter store.FailureFilter) ([]store.FailureItem, error)
}

// WardenReported is one fault a warden reported that the failure ledger still holds: the ledger item, the cause the
// warden named, the words of its newest report, the item's state, how many reports it has and when the newest came.
type WardenReported struct {
	Item        int64
	Cause       string
	Words       string
	State       string
	Occurrences int
	Last        time.Time
}

// WardenReports is the faults a warden reported that the failure ledger holds open or fixing. Listed holds the most
// recently reported of them, at most wardenReportsListed, and Held counts them all. Err says why they could not be
// read.
type WardenReports struct {
	Listed []WardenReported
	Held   int
	Err    string
}

// wardenReportsListed is how many reported faults a warden's prompt lists. The prompt counts the rest and names the
// calls of the failure tools that list them.
const wardenReportsListed = 5

// wardenNoChoiceCause is the cause the engine names for a warden step that gave no choice, in the notice it tells the
// owner and the fault it records.
const wardenNoChoiceCause = "no choice"

// The heads of the boards a warden's notice ends with, by which the words of a notice are cut from its text.
const (
	wardenBoardHead = "Board of host "
	fleetBoardHead  = "Fleet board, read at "
)

// wardenOwnerRole follows a warden's role in its prompt. It says what reaches the owner and what is recorded for the
// session that steers the engine, and how a repeated tell and a cleared notice are handled.
const wardenOwnerRole = `
Who hears what. The owner hears from you only what is the owner's call: a machine that is gone, spending, or giving up
on work. Tell is for that. Each tell names its cause, a short name that you keep the same for as long as the notice is
about the same thing. One notice of yours stands with the owner at a time. A tell under the standing notice's cause
changes that notice's words and alerts no one. A tell under a new cause replaces the notice and alerts the owner once.
When what the standing notice says no longer holds, return cleared with your choice, and the owner is alerted once that
it cleared.
A fault of the engine is not the owner's call: a choice the engine refuses or cannot carry out, a reading the engine
should have and lacks, work that no choice of yours can move. Report it. The engine records it in the failure ledger
once for its cause, where the session that steers the engine reads it, and a later report of the same cause adds an
occurrence to that record. The ledger alerts no one. So when a fault you have already reported, listed below, still
stops work, tell the owner under that fault's cause in place of reporting it again.
`

const noticeWordsBytes = 240

// wardenNoticeText returns the text of a warden's notice: its words, then the board they are told with.
func wardenNoticeText(words, board string) string {
	return JudgeText(words, noticeWordsBytes) + "\n" + JudgeText(board, judgeBoardBytes)
}

// Keep distinct long causes distinct without exposing their secret or truncated suffix.
func noticeCause(cause string) string {
	shown := JudgeText(cause, judgeLabelBytes)
	if shown == cause {
		return cause
	}
	// A judge can repeat the displayed cause verbatim. Keep the fingerprint inside the same bound.
	const suffixBytes = 2 + sha256.Size*2
	return fmt.Sprintf("%s #%x", JudgeText(cause, judgeLabelBytes-suffixBytes), sha256.Sum256([]byte(cause)))
}

// wardenToldWords returns the words of the notice text, which ends with a board whose head is head: the text before the
// last such head, or all of it when it holds no board.
func wardenToldWords(text, head string) string {
	if i := strings.LastIndex(text, "\n"+head); i >= 0 {
		text = text[:i]
	}
	return strings.TrimSpace(text)
}

// wardenToldText returns what a warden's prompt says of its notice with the owner: when it was told, under what cause
// and in what words, and that a tell under that cause alerts no one. The board of the notice ends its text and has
// head as its head. A warden with no notice standing is told so.
func wardenToldText(told WardenTold, standing bool, head string) string {
	if !standing {
		return "\nNo notice of yours stands with the owner, so a tell alerts the owner.\n"
	}
	cause := "no cause"
	if told.Cause != "" {
		cause = "cause " + told.Cause
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\nYour notice that stands with the owner, told at %s under %s:\n",
		told.At.UTC().Format(time.RFC3339), cause)
	for _, line := range strings.Split(wardenToldWords(told.Text, head), "\n") {
		fmt.Fprintf(&out, "  %s\n", line)
	}
	out.WriteString("A tell under this cause changes these words and alerts no one. " +
		"Return cleared once they no longer hold.\n")
	return out.String()
}

// wardenReports returns the faults the warden named name reported under repository that the failure ledger holds open
// or fixing, the most recently reported first. A ledger that cannot be read is kept as its error.
func wardenReports(ctx context.Context, ledger WardenLedger, repository, name string) WardenReports {
	head := JudgeText(name, judgeLabelBytes) + ": "
	items, err := ledger.FailureItems(ctx, store.FailureFilter{Repository: repository, Search: head})
	if err != nil {
		return WardenReports{Err: err.Error()}
	}
	var reports WardenReports
	for _, item := range items {
		cause, own := strings.CutPrefix(item.Identity.Sign, head)
		if !own || (item.State != store.FailureOpen && item.State != store.FailureFixing) {
			continue
		}
		reports.Held++
		if len(reports.Listed) == wardenReportsListed {
			continue
		}
		reports.Listed = append(reports.Listed, WardenReported{
			Item: item.ID, Cause: cause, Words: item.Identity.Description, State: item.State,
			Occurrences: item.Occurrences, Last: item.Changed,
		})
	}
	return reports
}

// wardenReportsText returns what a warden's prompt says of the faults the warden named name reported under
// repository: each listed fault on one line, with its cause, its item, its state, its count of reports, when the
// newest came and its words, then how many more the ledger holds and the calls of the failure tools that list them
// and read one whole, worded as store.LedgerSlice.OthersLine words them. A warden with none is told so, and a ledger
// that was not read says why.
func wardenReportsText(repository, name string, reports WardenReports) string {
	if reports.Err != "" {
		return fmt.Sprintf("\nThe faults you reported were not read: %s.\n", reports.Err)
	}
	if reports.Held == 0 {
		return "\nThe failure ledger holds no fault you reported.\n"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\nFaults you reported that the failure ledger still holds (%d), newest first:\n", reports.Held)
	for _, fault := range reports.Listed {
		fmt.Fprintf(&out, "- cause %s: item %d, %s, reports %d, last at %s: %s\n", fault.Cause, fault.Item,
			fault.State, fault.Occurrences, fault.Last.UTC().Format(time.RFC3339),
			strings.Join(strings.Fields(fault.Words), " "))
	}
	if more := reports.Held - len(reports.Listed); more > 0 {
		fmt.Fprintf(&out, "- and %d more, not listed here. To list them, failure_list with "+
			"{\"repository\":%s,\"search\":%s} prints each item whose package, test, file, sign, kind or description "+
			"holds your name, with its description, and failure_get with {\"item\":<n>} prints one item whole, with "+
			"its occurrences. Both are reached as the MCP tool of their name or as `orrery tool NAME` with their JSON "+
			"arguments on stdin.\n", more, strconv.Quote(repository), strconv.Quote(name))
	}
	return out.String()
}

// wardenFault returns the occurrence the failure ledger records for a fault of the warden named name: the fault of
// cause, in words, that the step that ended as row says reported or met, with board as its key lines. It is recorded
// under the repository the step ran in, the warden's home, and keyed by the warden's name and the cause, so each cause
// is one item and each step that reports it one occurrence.
func wardenFault(name string, row store.StepRow, cause, words, board string) store.FailureRecord {
	return store.FailureRecord{
		Repository: row.Workspace, Source: row.ID, Commit: row.Revision, Ruling: store.FailureRulingWarden,
		KeyLines: strings.TrimSpace(JudgeText(board, judgeBoardBytes)),
		Identity: store.FailureIdentity{
			Sign:        JudgeText(name, judgeLabelBytes) + ": " + noticeCause(cause),
			Kind:        store.FailureKindOther,
			Description: JudgeText(words, noticeWordsBytes),
		},
	}
}

// wardenTellOutcome returns what a warden's next step is told of a tell under cause: that the owner was alerted, or that
// the cause already stood and its notice was changed.
func wardenTellOutcome(alerted bool, cause string) string {
	if alerted {
		return fmt.Sprintf("tell: the owner was alerted under cause %q", cause)
	}
	return fmt.Sprintf("tell: cause %q already stands with the owner, so its notice was changed and no one was alerted",
		cause)
}

// wardenClearOutcome returns what a warden's next step is told of a cleared return: that the owner was alerted that the
// notice cleared, or that no notice stood.
func wardenClearOutcome(stood bool) string {
	if stood {
		return "cleared: the owner was alerted that the standing notice no longer holds"
	}
	return "cleared: no notice stood with the owner, so no one was alerted"
}

// wardenClearText returns the text of the notice that tells the owner a warden's standing notice cleared: why, then the
// board.
func wardenClearText(why, board string) string {
	return wardenNoticeText("Cleared: "+why, board)
}

// wardenReportOutcome returns what a warden's next step is told of a report of cause: that the ledger recorded it, or
// why it did not.
func wardenReportOutcome(cause string, err error) string {
	if err != nil {
		return fmt.Sprintf("report failed: cause %q was not recorded: %v", cause, err)
	}
	return fmt.Sprintf("report: cause %q recorded in the failure ledger; the owner was not told", cause)
}
