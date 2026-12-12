package enginehost

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// The causes and the words of the standing notice tests, all invented.
const (
	standingCause      = "req-1 starved"
	standingOtherCause = "cap-1 past forecast"
	standingFault      = "admit refused"
	standingWarden     = "queue warden on box"
)

// wardenTellRow returns the row of a step that ended done telling the owner words under cause.
func wardenTellRow(cause, words string) store.StepRow {
	return wardenHomeRow(fmt.Sprintf(`{"status":"done","choice":"tell","cause":%q,"words":%q,"reason":"r"}`,
		cause, words))
}

// wardenReportRow returns the row of a step that ended done reporting a fault of the engine, in words, under cause.
func wardenReportRow(cause, words string) store.StepRow {
	return wardenHomeRow(fmt.Sprintf(`{"status":"done","choice":"report","cause":%q,"words":%q,"reason":"r"}`,
		cause, words))
}

// wardenHomeRow returns the row of a step that ran in the warden's home and ended done with result as its return.
func wardenHomeRow(result string) store.StepRow {
	row := wardenDoneRow(result)
	row.Workspace = wardenTestHome
	return row
}

// wakeAndFinish wakes the warden for a check of its host, and returns once the step the wake started, if any, has ended
// and its return is carried out.
func wakeAndFinish(t *testing.T, w *Warden) {
	t.Helper()
	w.Wake(t.Context(), wardenTestWake(grants.WakeCheck, "the check the last step asked for"))
	w.drives.Wait()
}

// wardenPromptOf returns the prompt of the i-th step the warden started, counted from one.
func wardenPromptOf(t *testing.T, f *wardenTestFakes, i int) string {
	t.Helper()
	starts := f.steps.stepStarts()
	if i > len(starts) {
		t.Fatalf("%d steps started, want step %d", len(starts), i)
	}
	return starts[i-1].Prompt
}

// wantPromptHolds fails the test unless prompt holds each of parts.
func wantPromptHolds(t *testing.T, prompt string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(prompt, part) {
			t.Errorf("prompt lacks %q:\n%s", part, prompt)
		}
	}
}

// TestWardenRepeatedTellChangesStandingNotice has the warden's steps tell the owner under one cause twice and then
// under another. The first tell alerts the owner. The repeat changes the standing notice and alerts no one, and the
// tell under the new cause alerts the owner once. Each step's prompt shows the notice that stands: when it was told,
// its cause, its words without the board, and that a tell under its cause alerts no one. The step after each tell is
// told what the tell did.
func TestWardenRepeatedTellChangesStandingNotice(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	f.steps.queue(wardenTellRow(standingCause, "req-1 has waited an hour with nothing running"))
	f.steps.queue(wardenTellRow(standingCause, "req-1 has now waited two hours"))
	f.steps.queue(wardenTellRow(standingOtherCause, "cap-1 runs at three times its forecast"))
	f.steps.queue(wardenHomeRow(`{"status":"done","choice":"wait","reason":"r"}`))
	for range 4 {
		wakeAndFinish(t, w)
	}

	told := f.owner.told()
	want := []wardenTell{
		{cause: standingCause, words: "req-1 has waited an hour with nothing running", alerted: true},
		{cause: standingCause, words: "req-1 has now waited two hours"},
		{cause: standingOtherCause, words: "cap-1 runs at three times its forecast", alerted: true},
	}
	if len(told) != len(want) {
		t.Fatalf("owner was given %d words, want %d: %+v", len(told), len(want), told)
	}
	for i, tell := range told {
		if tell.warden != standingWarden || tell.cause != want[i].cause || tell.words != want[i].words ||
			tell.alerted != want[i].alerted || tell.cleared {
			t.Errorf("tell %d = %+v, want cause %q, words %q, alerted %v", i, tell, want[i].cause, want[i].words,
				want[i].alerted)
		}
	}

	wantPromptHolds(
		t,
		wardenPromptOf(t, f, 1),
		"No notice of yours stands with the owner, so a tell alerts the owner.\n",
	)
	wantPromptHolds(t, wardenPromptOf(t, f, 2),
		"Your notice that stands with the owner, told at 2026-11-30T12:00:00Z under cause req-1 starved:\n"+
			"  req-1 has waited an hour with nothing running\n"+
			"A tell under this cause changes these words and alerts no one. Return cleared once they no longer hold.\n",
		`Your last step decided: tell: the owner was alerted under cause "req-1 starved"`)
	wantPromptHolds(t, wardenPromptOf(t, f, 3),
		"under cause req-1 starved:\n  req-1 has now waited two hours\n",
		`Your last step decided: tell: cause "req-1 starved" already stands with the owner, so its notice was changed `+
			"and no one was alerted")
	wantPromptHolds(t, wardenPromptOf(t, f, 4),
		"under cause cap-1 past forecast:\n  cap-1 runs at three times its forecast\n",
		`Your last step decided: tell: the owner was alerted under cause "cap-1 past forecast"`)
	for i := 2; i <= 4; i++ {
		prompt := wardenPromptOf(t, f, i)
		_, standing, found := strings.Cut(prompt, "Your notice that stands")
		standing, _, ended := strings.Cut(standing, "Return cleared once")
		if !found || !ended {
			t.Fatalf("prompt %d shows no standing notice:\n%s", i, prompt)
		}
		if strings.Contains(standing, wardenBoardHead) {
			t.Errorf("prompt %d shows the board of the standing notice with its words:\n%s", i, standing)
		}
	}
}

// TestWardenClearedAlertsOwnerOnce has a step return cleared while a notice stands, and another return it with none
// standing. The first has the owner alerted once that the notice cleared, with the step's reason and the board, and
// leaves no notice standing. The second alerts no one. Each next step is told which it was.
func TestWardenClearedAlertsOwnerOnce(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	f.steps.queue(wardenTellRow(standingCause, "req-1 has waited an hour with nothing running"))
	f.steps.queue(wardenHomeRow(`{"status":"done","choice":"wait","cleared":true,"reason":"req-1 was granted"}`))
	f.steps.queue(wardenHomeRow(`{"status":"done","choice":"wait","cleared":true,"reason":"the queue still drains"}`))
	f.steps.queue(wardenHomeRow(`{"status":"done","choice":"wait","reason":"r"}`))
	for range 4 {
		wakeAndFinish(t, w)
	}

	told := f.owner.told()
	if len(told) != 2 {
		t.Fatalf("owner was given %d words, want the tell and one clear: %+v", len(told), told)
	}
	gone := told[1]
	if !gone.cleared || !gone.alerted || gone.warden != standingWarden || gone.cause != standingCause ||
		gone.words != "Cleared: req-1 was granted" || !strings.Contains(gone.text, "Board of host box") {
		t.Errorf("clear = %+v, want the standing notice of %s cleared with the step's reason and the board",
			gone, standingWarden)
	}
	wantPromptHolds(t, wardenPromptOf(t, f, 3),
		"No notice of yours stands with the owner, so a tell alerts the owner.\n",
		"Your last step decided: wait: kept the queue; "+
			"cleared: the owner was alerted that the standing notice no longer holds")
	wantPromptHolds(t, wardenPromptOf(t, f, 4),
		"Your last step decided: wait: kept the queue; cleared: no notice stood with the owner, so no one was alerted")
}

// TestWardenStepStartsWhileNoticeStandsWithNothingWaiting checks the wakes of a host on which nothing waits. With no
// notice standing a wake starts no step. While a notice stands a wake starts one, so the warden can judge whether the
// notice still holds, and once that step returns it cleared the next wake starts none.
func TestWardenStepStartsWhileNoticeStandsWithNothingWaiting(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	f.broker.mu.Lock()
	f.broker.waiting = nil
	f.broker.mu.Unlock()

	wakeAndFinish(t, w)
	if got := len(f.steps.stepStarts()); got != 0 {
		t.Fatalf("%d steps started with nothing waiting and no notice standing, want none", got)
	}

	f.owner.Tell(t.Context(), standingWarden, standingCause, "req-1 has waited an hour\n"+wardenBoardHead+"box.")
	f.steps.queue(wardenHomeRow(`{"status":"done","choice":"wait","cleared":true,"reason":"nothing waits any more"}`))
	wakeAndFinish(t, w)
	if got := len(f.steps.stepStarts()); got != 1 {
		t.Fatalf("%d steps started with a notice standing, want one", got)
	}
	wantPromptHolds(t, wardenPromptOf(t, f, 1), "under cause req-1 starved:\n  req-1 has waited an hour\n")
	if told := f.owner.told(); len(told) != 2 || !told[1].cleared {
		t.Fatalf("owner was given %+v, want the tell and its clear", told)
	}

	wakeAndFinish(t, w)
	if got := len(f.steps.stepStarts()); got != 1 {
		t.Errorf("%d steps started after the notice cleared, want still one", got)
	}
}

// wardenLedgerItems returns the failure items st holds under the warden's home.
func wardenLedgerItems(t *testing.T, st *store.Store) []store.FailureItem {
	t.Helper()
	items, err := st.FailureItems(t.Context(), store.FailureFilter{Repository: wardenTestHome})
	if err != nil {
		t.Fatalf("FailureItems: %v", err)
	}
	return items
}

// TestWardenReportRecordsOneFaultAndTellsNoOne has the warden's steps report a fault of the engine twice under one
// cause, over a real failure ledger. The first report makes one open item under the warden's home, keyed by the
// warden's name and the cause, and the repeat adds an occurrence to it and makes no second item. The owner is told
// nothing by either. Each step's prompt lists the fault with its count of reports and its newest words. A step that
// then tells the owner under the fault's cause, as one does when a reported fault still stops work, alerts the owner
// once, and its repeat alerts no one.
func TestWardenReportRecordsOneFaultAndTellsNoOne(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	st := epicTestStore(t)
	f.wardenStore.ledger = st
	f.steps.queue(wardenReportRow(standingFault, "the engine refuses every admit of req-1"))
	f.steps.queue(wardenReportRow(standingFault, "the engine still refuses every admit of req-1"))
	wakeAndFinish(t, w)

	items := wardenLedgerItems(t, st)
	if len(items) != 1 {
		t.Fatalf("ledger holds %d items after one report, want one: %+v", len(items), items)
	}
	first := items[0]
	if first.Identity.Sign != standingWarden+": "+standingFault || first.State != store.FailureOpen ||
		first.Occurrences != 1 || first.Identity.Description != "the engine refuses every admit of req-1" {
		t.Errorf(
			"item after one report = %+v, want one open occurrence of %s: %s",
			first,
			standingWarden,
			standingFault,
		)
	}
	wantPromptHolds(t, wardenPromptOf(t, f, 1), "The failure ledger holds no fault you reported.\n")

	wakeAndFinish(t, w)
	items = wardenLedgerItems(t, st)
	if len(items) != 1 || items[0].ID != first.ID || items[0].Occurrences != 2 ||
		items[0].Identity.Description != "the engine still refuses every admit of req-1" {
		t.Fatalf("ledger after the repeat = %+v, want item %d with two occurrences and the repeat's words",
			items, first.ID)
	}
	wantPromptHolds(t, wardenPromptOf(t, f, 2),
		"Faults you reported that the failure ledger still holds (1), newest first:\n"+
			fmt.Sprintf("- cause admit refused: item %d, open, reports 1, last at 2026-11-30T12:00:00Z: ", first.ID)+
			"the engine refuses every admit of req-1\n",
		`Your last step decided: report: cause "admit refused" recorded in the failure ledger; the owner was not told`)
	if told := f.owner.told(); len(told) != 0 {
		t.Fatalf("owner was given %+v by the reports, want nothing", told)
	}

	f.steps.queue(wardenTellRow(standingFault, "no admit of req-1 is carried out, so its epic is stopped"))
	f.steps.queue(wardenTellRow(standingFault, "req-1 still waits on the refused admit"))
	wakeAndFinish(t, w)
	wakeAndFinish(t, w)
	wantPromptHolds(t, wardenPromptOf(t, f, 3),
		fmt.Sprintf("- cause admit refused: item %d, open, reports 2, last at 2026-11-30T12:00:00Z: ", first.ID)+
			"the engine still refuses every admit of req-1\n")
	told := f.owner.told()
	if len(told) != 2 || !told[0].alerted || told[1].alerted || told[0].cause != standingFault {
		t.Errorf("tells under the reported fault's cause = %+v, want the first to alert the owner and the repeat not",
			told)
	}
	if items = wardenLedgerItems(t, st); len(items) != 1 || items[0].Occurrences != 2 {
		t.Errorf("ledger after the tells = %+v, want the one item with its two occurrences", items)
	}
}

// TestWardenReportThatIsNotRecordedSaysSo checks that the step after a report the ledger refused is told the report was
// not recorded, with the ledger's error.
func TestWardenReportThatIsNotRecordedSaysSo(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	st := epicTestStore(t)
	f.wardenStore.ledger = st
	// A row with no workspace names no repository, which the ledger refuses.
	f.steps.queue(wardenDoneRow(`{"status":"done","choice":"report","cause":"admit refused","words":"w","reason":"r"}`))
	f.steps.queue(wardenHomeRow(`{"status":"done","choice":"wait","reason":"r"}`))
	wakeAndFinish(t, w)
	wakeAndFinish(t, w)
	wantPromptHolds(t, wardenPromptOf(t, f, 2),
		`Your last step decided: report failed: cause "admit refused" was not recorded: `)
	if items := wardenLedgerItems(t, st); len(items) != 0 {
		t.Errorf("ledger holds %+v, want nothing recorded", items)
	}
}

// TestWardenReportsTextCountsTheRest checks what a prompt says of reported faults: a ledger with more faults than the
// prompt lists counts the rest and names the calls of the failure tools that list them, another warden's item is left
// out, and a ledger that was not read says why.
func TestWardenReportsTextCountsTheRest(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	at := wardenTestTime()
	record := func(name, cause string, minute int) {
		t.Helper()
		row := store.StepRow{ID: name + cause, Workspace: wardenTestHome}
		rec := wardenFault(name, row, cause, "words of "+cause, wardenBoardHead+"box.")
		if err := st.RecordFailure(t.Context(), rec, at.Add(time.Duration(minute)*time.Minute)); err != nil {
			t.Fatalf("RecordFailure %s: %v", cause, err)
		}
	}
	for i := range wardenReportsListed + 2 {
		record(standingWarden, fmt.Sprintf("fault %d", i), i)
	}
	record("queue warden on other", "fault of another warden", 30)

	reports := wardenReports(t.Context(), st, wardenTestHome, standingWarden)
	if reports.Held != wardenReportsListed+2 || len(reports.Listed) != wardenReportsListed || reports.Err != "" {
		t.Fatalf("reports = %+v, want %d held and %d listed", reports, wardenReportsListed+2, wardenReportsListed)
	}
	if newest := reports.Listed[0]; newest.Cause != "fault 6" || newest.Words != "words of fault 6" {
		t.Errorf("first listed fault = %+v, want the newest, fault 6", newest)
	}
	text := wardenReportsText(wardenTestHome, standingWarden, reports)
	wantPromptHolds(
		t,
		text,
		"Faults you reported that the failure ledger still holds (7), newest first:\n- cause fault 6: item ",
		"- and 2 more, not listed here. To list them, failure_list with "+
			`{"repository":"/state/orrery/warden","search":"queue warden on box"} prints each item whose package, `+
			"test, file, sign, kind or description holds your name, with its description, and failure_get with "+
			`{"item":<n>} prints one item whole, with its occurrences. Both are reached as the MCP tool of their `+
			"name or as `orrery tool NAME` with their JSON arguments on stdin.\n",
	)
	if strings.Contains(text, "fault of another warden") || strings.Contains(text, "cause fault 1:") {
		t.Errorf("text lists another warden's fault or one past the listed count:\n%s", text)
	}

	unread := wardenReportsText(wardenTestHome, standingWarden, WardenReports{Err: "the store is busy"})
	if unread != "\nThe faults you reported were not read: the store is busy.\n" {
		t.Errorf("text of an unread ledger = %q", unread)
	}
}

// TestWardenOwnerRoleNamesNoDateQuoteOrMachine checks that the text that tells a warden who hears what is the engine's
// own: it quotes no one and names no date, and both wardens' prompts hold it.
func TestWardenOwnerRoleNamesNoDateQuoteOrMachine(t *testing.T) {
	t.Parallel()
	if strings.ContainsAny(wardenOwnerRole, "\"“”") {
		t.Errorf("the role quotes someone:\n%s", wardenOwnerRole)
	}
	if date := regexp.MustCompile(`\d{4}-\d{2}-\d{2}`).FindString(wardenOwnerRole); date != "" {
		t.Errorf("the role names the date %s", date)
	}
	for _, part := range []string{
		"The owner hears from you only what is the owner's call: a machine that is gone, spending, or giving up\non work.",
		"A tell under the standing notice's cause\nchanges that notice's words and alerts no one.",
		"A fault of the engine is not the owner's call",
		"The ledger alerts no one. So when a fault you have already reported, listed below, still\nstops work, " +
			"tell the owner under that fault's cause in place of reporting it again.",
	} {
		if !strings.Contains(wardenOwnerRole, part) {
			t.Errorf("the role lacks %q", part)
		}
	}
	queue := WardenPrompt(wardenTestInput(""))
	fleet := FleetWardenPrompt(FleetWardenPromptInput{Board: fleetPromptBoard(), Name: FleetWardenName("controller")})
	for name, prompt := range map[string]string{"queue": queue, "fleet": fleet} {
		if !strings.Contains(prompt, wardenOwnerRole) {
			t.Errorf("the %s warden's prompt lacks the role:\n%s", name, prompt)
		}
	}
}

// fleetHomeRow returns the row of a fleet warden step that ran in the warden's home and ended done with result.
func fleetHomeRow(result string) store.StepRow {
	row := wardenDoneRow(result)
	row.Workspace = fleetTestHome
	return row
}

// wakeAndFinish wakes the fleet warden for no room, and returns once the step the wake started has ended and its return
// is carried out.
func (f *fleetWardenTest) wakeAndFinish() {
	f.wake(grants.FleetWakeNoRoom)
	f.warden.drives.Wait()
}

// fleetLedgerItems returns the failure items the fleet warden's store holds under the warden's home.
func (f *fleetWardenTest) fleetLedgerItems() []store.FailureItem {
	f.t.Helper()
	items, err := f.store.FailureItems(f.t.Context(), store.FailureFilter{Repository: fleetTestHome})
	if err != nil {
		f.t.Fatalf("FailureItems: %v", err)
	}
	return items
}

// TestFleetWardenRepeatedTellAndCleared has the fleet warden tell the owner twice under one cause and then return
// cleared. The first tell alerts the owner, the repeat changes the standing notice and alerts no one, and the cleared
// return alerts the owner once and leaves no notice standing. Each step's prompt shows what stands and what the last
// step's tell did.
func TestFleetWardenRepeatedTellAndCleared(t *testing.T) {
	f := newFleetWardenTest(t, "")
	f.steps.queue(fleetHomeRow(
		`{"choice":"tell","cause":"quota","tell":"gates are out of quota","reason":"owner call","nextLook":900}`))
	f.steps.queue(fleetHomeRow(
		`{"choice":"tell","cause":"quota","tell":"gates are still out of quota","reason":"owner call","nextLook":900}`))
	f.steps.queue(fleetHomeRow(`{"choice":"wait","cleared":true,"reason":"the quota was raised","nextLook":900}`))
	f.steps.queue(fleetHomeRow(`{"choice":"wait","reason":"the queue is moving","nextLook":900}`))
	for range 4 {
		f.wakeAndFinish()
	}

	name := "fleet warden on " + fleetTestController
	told := f.owner.told()
	if len(told) != 3 {
		t.Fatalf("owner was given %d words, want two tells and one clear: %+v", len(told), told)
	}
	if !told[0].alerted || told[1].alerted || told[0].cause != "quota" || told[1].cause != "quota" ||
		told[0].warden != name {
		t.Errorf("tells = %+v, want the first under quota to alert the owner and the repeat not", told[:2])
	}
	gone := told[2]
	if !gone.cleared || !gone.alerted || gone.cause != "quota" ||
		wardenToldWords(gone.text, fleetBoardHead) != "Cleared: the quota was raised" ||
		!strings.Contains(gone.text, fleetBoardHead) {
		t.Errorf("clear = %+v, want the quota notice cleared with the step's reason and the fleet's board", gone)
	}
	wantPromptHolds(t, f.prompt(0), "No notice of yours stands with the owner, so a tell alerts the owner.\n")
	wantPromptHolds(t, f.prompt(1),
		"Your notice that stands with the owner, told at 2026-11-30T12:00:00Z under cause quota:\n"+
			"  gates are out of quota\n"+
			"A tell under this cause changes these words and alerts no one.",
		"Your last step decided tell under cause quota (reason: owner call).\nThe engine carried it out.\n"+
			"tell: the owner was alerted under cause \"quota\".\n")
	wantPromptHolds(t, f.prompt(2),
		"under cause quota:\n  gates are still out of quota\n",
		"tell: cause \"quota\" already stands with the owner, so its notice was changed and no one was alerted.\n")
	wantPromptHolds(t, f.prompt(3),
		"No notice of yours stands with the owner, so a tell alerts the owner.\n",
		"cleared: the owner was alerted that the standing notice no longer holds.\n")
}

// TestFleetWardenReportRecordsOneFaultAndTellsNoOne has the fleet warden report a fault of the engine twice under one
// cause. The reports make one open item in the failure ledger with two occurrences, under the warden's home and keyed
// by the fleet warden's name and the cause, and the owner is told nothing. The next step's prompt lists the fault.
func TestFleetWardenReportRecordsOneFaultAndTellsNoOne(t *testing.T) {
	f := newFleetWardenTest(t, "")
	report := `{"choice":"report","cause":"launch refused","tell":"every launch of gates ends at once",` +
		`"reason":"no choice of mine launches","nextLook":900}`
	f.steps.queue(fleetHomeRow(report))
	f.steps.queue(fleetHomeRow(report))
	f.steps.queue(fleetHomeRow(`{"choice":"wait","reason":"the queue is moving","nextLook":900}`))
	for range 3 {
		f.wakeAndFinish()
	}

	items := f.fleetLedgerItems()
	if len(items) != 1 {
		t.Fatalf("ledger holds %d items, want one: %+v", len(items), items)
	}
	item := items[0]
	if item.Identity.Sign != "fleet warden on "+fleetTestController+": launch refused" || item.Occurrences != 2 ||
		item.State != store.FailureOpen || item.Identity.Description != "every launch of gates ends at once" {
		t.Errorf("item = %+v, want the open launch refused fault of the fleet warden with two occurrences", item)
	}
	if told := f.owner.told(); len(told) != 0 {
		t.Errorf("owner was given %+v, want nothing", told)
	}
	wantPromptHolds(t, f.prompt(0), "The failure ledger holds no fault you reported.\n")
	wantPromptHolds(t, f.prompt(2),
		"Faults you reported that the failure ledger still holds (1), newest first:\n"+
			fmt.Sprintf("- cause launch refused: item %d, open, reports 2, last at 2026-11-30T12:00:00Z: ", item.ID)+
			"every launch of gates ends at once\n",
		"Your last step decided report under cause launch refused (reason: no choice of mine launches).\n"+
			"The engine carried it out.\n"+
			"report: cause \"launch refused\" recorded in the failure ledger; the owner was not told.\n")
}

// TestFleetWardenNoChoiceIsRecordedAndToldToNoOne checks that a fleet warden step that ends without a choice is recorded
// in the failure ledger under the cause no choice, with how the step ended, and that the owner is told nothing.
func TestFleetWardenNoChoiceIsRecordedAndToldToNoOne(t *testing.T) {
	f := newFleetWardenTest(t, "")
	f.steps.queue(store.StepRow{
		End: stepLoopEndFailed, Reason: "its session ended before it returned", Workspace: fleetTestHome,
	})
	f.wakeAndFinish()

	items := f.fleetLedgerItems()
	if len(items) != 1 {
		t.Fatalf("ledger holds %d items, want one: %+v", len(items), items)
	}
	wantWords := "the fleet warden gave no choice: its step ended failed: its session ended before it returned"
	if got := items[0]; got.Identity.Sign != "fleet warden on "+fleetTestController+": no choice" ||
		got.Identity.Description != wantWords || got.Occurrences != 1 {
		t.Errorf("item = %+v, want the no choice fault of the fleet warden, in the words %q", got, wantWords)
	}
	if told := f.owner.told(); len(told) != 0 {
		t.Errorf("owner was given %+v, want nothing", told)
	}
}
