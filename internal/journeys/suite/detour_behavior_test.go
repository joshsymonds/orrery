package suite

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// Read the private destination after publication, independently of what the
// writers claimed. The first-parent chain gives the actual contribution order,
// including the working daily report while the accounting fix is absent.
func (w *detour) observeBehaviors(ctx context.Context, rec journeys.Recorder, tip string) error {
	repo := filepath.Join(findingHome, "origin.git")
	base := w.initial.Load()
	if base == nil || !findingCommitID.MatchString(*base) || !findingCommitID.MatchString(tip) {
		return errors.New("missing report history endpoints")
	}
	out, err := findingGitHost().Git(ctx, hostexec.GitCall{
		Dir: repo, Args: []string{"log", "--first-parent", "--reverse", "--format=%H %P", *base + ".." + tip},
	})
	if err != nil {
		return errors.New("cannot read published report history")
	}
	events := rec.Snapshot()
	order := []string{"T5", "T2", "T3", "T6", "T4"}
	if w.ledgerRequired() {
		order[2], order[3] = order[3], order[2]
	}
	rows := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(rows) != len(order) {
		return errors.New("unexpected report integration count")
	}
	parent := *base
	for i, row := range rows {
		fields := strings.Fields(row)
		if len(fields) != 3 || fields[1] != parent || !findingCommitID.MatchString(fields[0]) ||
			fields[2] != movedHead(events, "written-"+order[i]) {
			return errors.New("report integration does not match the contribution")
		}
		parent = fields[0]
		result, err := released.ObserveReports(ctx, repo, parent)
		if err != nil {
			return err
		}
		rec.Emit(reportObservation(parent, result))
	}
	return nil
}

const observedReport = "report-behavior"

func reportObservation(commit string, got released.ReportBehavior) journeys.Event {
	outcome := "neither"
	switch {
	case got.Daily && got.Greeting:
		outcome = "both"
	case got.Daily:
		outcome = "daily"
	case got.Greeting:
		outcome = "greeting"
	}
	return journeys.Event{
		Source: "observer", Kind: journeys.Proof, Name: observedReport, Outcome: outcome, Data: []byte(commit),
	}
}

func (v reportVariant) demonstratedBehaviors(events []journeys.Event) bool {
	want := []string{"neither", "daily", "daily", "daily", "both"}
	if v == detourDailyRequired {
		want[1], want[2] = "neither", "neither"
	}
	seen := make(map[string]bool)
	var last string
	for _, e := range events {
		if e.Name != observedReport {
			continue
		}
		last = string(e.Data)
		if len(want) == 0 || e.Source != "observer" || e.Kind != journeys.Proof ||
			!findingCommitID.MatchString(last) || seen[last] || e.Outcome != want[0] {
			return false
		}
		seen[last] = true
		want = want[1:]
	}
	return len(want) == 0 && last == movedHead(events, "reports-verified")
}

func TestDetourRejectsFalseProgress(t *testing.T) {
	t.Parallel()
	events := make([]journeys.Event, 1, 6)
	events[0] = journeys.Event{
		Source: "observer", Name: "reports-verified", Outcome: "ok", Data: []byte(fanoutCommit("5")),
	}
	for i, id := range []string{"1", "2", "3", "4", "5"} {
		events = append(
			events,
			reportObservation(fanoutCommit(id), released.ReportBehavior{Daily: i > 0, Greeting: i == 4}),
		)
	}
	if !detourHappy.demonstratedBehaviors(events) || detourDailyRequired.demonstratedBehaviors(events) {
		t.Fatal("missing observed progression")
	}
	for _, change := range []func([]journeys.Event){
		func(e []journeys.Event) { e[1].Outcome = "daily" },    // maintenance alone
		func(e []journeys.Event) { e[2].Outcome = "greeting" }, // right count, wrong behavior
		func(e []journeys.Event) { e[3].Outcome = "neither" },  // regression
		func(e []journeys.Event) { e[4].Data = e[2].Data },
		func(e []journeys.Event) { e[4].Source = "peer" },
		func(e []journeys.Event) { e[5].Outcome = "daily" },
		func(e []journeys.Event) { e[0].Data = e[4].Data },
	} {
		bad := append([]journeys.Event(nil), events...)
		change(bad)
		if detourHappy.demonstratedBehaviors(bad) {
			t.Errorf("accepted false progress: %v", bad)
		}
	}
}
