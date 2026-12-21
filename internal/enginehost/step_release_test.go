package enginehost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestReleaseEffectAtUnchangedHead(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	judge := &judgeLoopHaiku{replies: []judgeLoopReply{judgeLoopVerdict("met", "remote tag confirmed")}}
	f := newJudgeLoopFixture(t, judge, func(c *stepRunConfig) {
		stepDoneWriting(dir, start, nil, time.Minute, &fakeGatePools{})(c)
		c.schema, c.doneValue = kinds.ReleaseStepSchema, "done"
	})
	if got := f.run.stepLoopCommit(t.Context(), nil); got != start {
		t.Fatalf("unchanged local HEAD %q, want %s for an external effect", got, start)
	}
	_, done := f.start(t)
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"done","evidence":" "}`)})
	waitUntil(t, engineOf(f.run), "blank evidence sent back", func() bool {
		return len(f.sessions.continuedTexts()) == 1
	})
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(releaseTagResult)})
	waitRunEnd(t, done)
	row := f.row(t)
	if row.End != stepLoopEndDone || len(judge.callInputs()) != 1 || row.LoopRound != 2 {
		t.Fatalf("end %s, judge calls %d, checks %+v", row.End, len(judge.callInputs()), row.Checks)
	}
}

const releaseTagResult = `{"status":"done","evidence":"remote tag points to this checkout"}`

func TestReleaseEffectRestoresOnlyCheckedTree(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"unchanged", "moved", "dirty"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			dir, start := stepDoneRepo(t)
			judge := &judgeLoopHaiku{replies: []judgeLoopReply{judgeLoopVerdict("met", "remote tag confirmed")}}
			f := newJudgeLoopFixture(t, judge, func(c *stepRunConfig) {
				stepDoneWriting(dir, start, nil, time.Minute, &fakeGatePools{})(c)
				c.schema, c.doneValue = kinds.ReleaseStepSchema, "done"
			})
			check := stepLoopRecord(1, stepGitHeadCheck(t.Context(), f.run.host, dir, start))
			row := f.commit(t, store.StepReturn{ID: stepLoopID, Result: releaseTagResult, Checks: []store.StepCheck{
				{Round: 1, Name: stepLoopSchemaName, OK: true}, check,
			}}, store.StepLoop{ID: stepLoopID, Round: 1})
			switch change {
			case "moved":
				stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "later\n"})
			case "dirty":
				if err := os.WriteFile(filepath.Join(dir, "untracked"), []byte("later"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 4, Returned: true}, Found: true})
			_, done := f.start(t)
			waitRunEnd(t, done)
			end := f.row(t).End
			calls := len(judge.callInputs())
			if change == "unchanged" {
				if end != stepLoopEndDone || calls != 1 {
					t.Fatalf("original HEAD lost: end %s, judge calls %d", end, calls)
				}
			} else if end != stepLoopEndFailed || calls != 0 || len(f.sessions.continuedTexts()) != 0 {
				t.Fatalf("stale return judged or replayed: end %s, judge calls %d", end, calls)
			}
		})
	}
}
