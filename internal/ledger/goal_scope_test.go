package ledger

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

// Each scheduler pass after pausing should revisit only the Goal's timeline.
// Count the rows entering the window functions, independent of host speed.
func TestGoalUsagePausedTimeline(t *testing.T) {
	ctx := t.Context()
	l, err := Open(ctx, filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	const id = "paused"
	if err = l.Observe(ctx, []Execution{{Session: id, Action: "session", At: 1}}); err != nil {
		t.Fatal(err)
	}
	const query = goalTurnTimelineSQL + " SELECT count(*) FROM timeline"
	var total int
	for i := range 99 {
		ref, at := fmt.Sprintf("write%d", i), 10*int64(i)+2
		if err = l.Observe(ctx, []Execution{
			{Session: id, Action: "prompt", Ref: ref, At: at},
			{Session: id, Action: "taken", Ref: ref, At: at + 1},
			{Session: id, Action: "turn_end", Answered: []string{ref}, Outcome: "success", At: at + 5},
		}); err != nil {
			t.Fatal(err)
		}
		if err = l.RecordClaude(ctx, id, at+3, &session.Report{
			ID: ref, Input: new(int64(40)), Output: new(int64(8)),
		}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			continue
		}
		var rows int
		if err = l.db.QueryRowContext(ctx, query, `{"writes":{"write0":"write0"}}`, id, 1).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		total += rows
		if i%49 == 0 && total != 3*i {
			t.Errorf("%d ordinary turns processed %d timeline rows, want %d", i, total, 3*i)
		}
	}
}
