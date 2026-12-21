package enginehost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestEngineerChecksBeforeRunningGate(t *testing.T) {
	t.Parallel()
	dir, base := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "retained"})
	pools := &fakeGatePools{}
	gate := stepDoneScript(t, "exit 0")
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		stepDoneWriting(dir, base, []string{gate}, time.Minute, pools)(cfg)
		cfg.unjudged, cfg.role = true, "implementer"
		cfg.returnCheck = func(_ context.Context, value json.RawMessage) []string {
			if strings.Contains(string(value), "question") {
				return []string{"omit question on done"}
			}
			return nil
		}
	})
	_, done := f.start(t)
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE","question":"also?"}`)})
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	waitRunEnd(t, done)
	row := f.row(t)
	if row.End != stepLoopEndDone || row.LoopRound != 2 || len(pools.requested()) != 1 {
		t.Fatalf("end %q, requests %d, checks %+v", row.End, len(pools.requested()), row.Checks)
	}
	checks := stepDoneRoundChecks(row.Checks, 2)
	if got := stepDoneCheck(
		t,
		checks,
		stepGitHeadName,
	); !got.OK || got.Detail != "HEAD is "+commit || !row.Lines.Counted ||
		row.Lines.Files != 1 {
		t.Fatalf("missing checked candidate: %+v %+v", got, row.Lines)
	}
}

func TestEngineerCorrectsDeclarationsBeforeGate(t *testing.T) {
	t.Parallel()
	dir, base := stepDoneRepo(t)
	stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "retained"})
	pools := &fakeGatePools{}
	gate := stepDoneScript(t, "exit 0")
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		stepDoneWriting(dir, base, []string{gate}, time.Minute, pools)(cfg)
		cfg.unjudged, cfg.role = true, "implementer"
		cfg.returnCheck = func(context.Context, json.RawMessage) []string { return nil }
	})
	_, done := f.start(t)
	for _, value := range []string{
		`{"status":"DONE","declared_files":[{"path":"absent","reason":"reverted"}]}`,
		`{"status":"DONE","gate_changes":[{"path":"absent","reason":"reverted"}]}`,
		`{"status":"DONE","gate_changes":[{"path":"pkg/owned.txt","reason":"required"}]}`,
	} {
		f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(value)})
	}
	waitRunEnd(t, done)
	row := f.row(t)
	if row.End != stepLoopEndDone || row.LoopRound != 3 || len(pools.requested()) != 1 {
		t.Fatalf("end %q, requests %d, checks %+v", row.End, len(pools.requested()), row.Checks)
	}
	for i, field := range []string{"declared_files", "gate_changes"} {
		check := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, i+1), "declarations")
		if check.OK || !strings.Contains(check.Detail, field+" path absent from the checked diff: absent") {
			t.Fatalf("missing correction for %s: %+v", field, check)
		}
	}
}

func TestEngineerResumeStoredReturnKeepsUnjudged(t *testing.T) {
	t.Parallel()
	haiku := &judgeLoopHaiku{replies: []judgeLoopReply{judgeLoopVerdict("met", "unnecessary")}}
	dir, base := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "retained"})
	f := newJudgeLoopFixture(t, haiku, func(cfg *stepRunConfig) {
		stepDoneWriting(dir, base, nil, time.Minute, nil)(cfg)
		cfg.unjudged, cfg.role = true, "implementer"
	})
	row := f.commit(t,
		store.StepReturn{ID: stepLoopID, Result: `{"status":"DONE"}`, Checks: []store.StepCheck{
			{Round: 1, Name: stepLoopSchemaName, OK: true},
			{Round: 1, Name: stepLoopReturnName, OK: true},
			{Round: 1, Name: stepGitHeadName, OK: true, Revision: commit, Detail: "HEAD is " + commit},
		}},
		store.StepLoop{ID: stepLoopID, Round: 1},
	)
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 4, Returned: true}, Found: true})
	_, done := f.start(t)
	waitRunEnd(t, done)
	if row := f.row(t); row.End != stepLoopEndDone || len(haiku.callInputs()) != 0 {
		t.Fatalf("end %q, judge calls %d", row.End, len(haiku.callInputs()))
	}
}

func TestEngineerDetachedGate(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"retained", "moved", "dirty"} {
		t.Run(state, func(t *testing.T) { t.Parallel(); testEngineerDetachedGate(t, state) })
	}
}

func testEngineerDetachedGate(t *testing.T, candidate string) {
	t.Helper()
	dir, base := stepDoneRepo(t)
	checked := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "checked"})
	state := gateShortStateDir(t)
	counter, release := filepath.Join(t.TempDir(), "starts"), filepath.Join(t.TempDir(), "release")
	pools := &fakeGatePools{}
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		stepDoneWriting(dir, base, nil, time.Minute, pools)(cfg)
		cfg.unjudged, cfg.role, cfg.stateDir = true, "implementer", state
		cfg.returnCheck = func(context.Context, json.RawMessage) []string { return nil }
	})
	f.run.roundCommit = checked
	run := resumeGateRun(t, state, f.run.gateSession(1), counter, release)
	gateDetachedRun(t, pools, run, counter)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	holder := filepath.Join(state, gateHoldersName, run.Name)
	gateWaitExit(t, holder)
	gateWaitLockFree(t, holder)
	f.run.gate = run.Argv
	switch candidate {
	case "moved":
		stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "changed"})
	case "dirty":
		stepGitTestWrite(t, dir, stepDoneOwned, "dirty")
	}
	row := f.commit(t, store.StepGate{ID: stepLoopID, Grant: "grant-1", Holder: holder, Round: 1})
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 3, Output: `{"status":"DONE"}`}, Found: true})
	_, done := f.start(t)
	if candidate == "retained" {
		waitRunEnd(t, done)
		if row := f.row(t); row.End != stepLoopEndDone || row.CheckedHead() != checked {
			t.Fatalf("lost retained candidate: %s, %+v", row.End, row.Checks)
		}
	} else {
		waitUntil(t, engineOf(f.run), "the stale gate send-back", func() bool {
			return len(f.sessions.continuedTexts()) == 1
		})
		name, detail := stepLoopGateName, "different HEAD"
		if candidate == "dirty" {
			name, detail = stepGitCleanName, "working tree has changes"
		}
		check := stepDoneCheck(t, f.row(t).Checks, name)
		if check.OK || !strings.Contains(check.Detail, detail) {
			t.Fatalf("stale gate receipt: %+v", check)
		}
	}
	requests := pools.requested()
	if len(requests) != 2 || requests[1].GrantID != "grant-1" || !pools.ended("grant-1") {
		t.Fatalf("want the original request and one completed reclaim, got %+v", requests)
	}
	if data, err := os.ReadFile(counter); err != nil || strings.TrimSpace(string(data)) != "1" {
		t.Fatalf("want one gate launch, got %q, %v", data, err)
	}
}
