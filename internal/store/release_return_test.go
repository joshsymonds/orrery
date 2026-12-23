package store

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

const (
	returnReviewer = "acceptance"
	returnReason   = "F1 the greeting ignores the agreed locale"
	returnPlanPath = "plan"
	returnRed      = "red-receipt"
)

func returnAt() time.Time { return epicCreated().Add(time.Hour) }

// returnCase is a directly assigned Change whose integrated candidate an
// independent reviewer refused before any publication.
type returnCase struct {
	s                 *Store
	base, candidate   string
	release, engineer NodeRun
	reviewer          string
}

func (c *returnCase) call(t *testing.T) (bool, error) {
	t.Helper()
	return c.s.ReturnCandidate(
		t.Context(), graphFirstID, c.release, c.engineer, c.candidate, c.reviewer, returnReason, returnAt(),
	)
}

func (c *returnCase) flow(t *testing.T) EpicFlow {
	t.Helper()
	flow, err := c.s.EpicFlow(t.Context(), graphFirstID)
	if err != nil {
		t.Fatal(err)
	}
	return flow
}

func returnOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// refusedCandidate builds, accepts, integrates and refuses the first
// assignment through the store's own transitions.
func refusedCandidate(t *testing.T) *returnCase {
	t.Helper()
	return refusedSubmission(t, false)
}

func refusedSubmission(t *testing.T, merged bool) *returnCase {
	t.Helper()
	s := graphStore(t)
	request := graphProposal()
	assignChange(t, request.Proposed.Changes[0], nil)
	beginAssigned(t, s, decideGraph(t, s, request).GetPlan())
	c := &returnCase{
		s: s, base: request.Proposed.Changes[0].Base, candidate: strings.Repeat("c", 40), reviewer: returnReviewer,
	}
	ctx, id, at := t.Context(), graphFirstID, epicCreated()

	built := NodeRun{ID: "first-build", Node: "build", Path: returnPlanPath + "/build/T1", Kind: "build", Task: 1}
	returnOK(t, s.StartNodes(ctx, id, []NodeRun{built}, nil, at))
	proofExec(t, s, `INSERT INTO evidence_runs (id,epic,item,revision,phase,source,state,spec,created)
 VALUES ($1,$2,'T1',$3,'red','captured','ended','{}',1)`, returnRed, id, c.base)
	accepted := TaskBuild{
		Stage: "review", Base: c.base, Attempt: 1, RedRun: returnRed, GreenRun: "", Revision: c.candidate,
		Refs: "refs", Decisions: 2, Guard: "kept",
	}
	returnOK(t, s.SetTaskBuild(ctx, id, 1, TaskBuild{}, accepted))
	proofExec(t, s, `INSERT INTO epic_task_reviews (epic,task,generation,attempt,position,gate,step,verdict)
 VALUES ($1,1,0,1,0,'quality','task-review','holds')`, id)
	returnOK(t, s.AcceptTask(ctx, id, 1, accepted, "reviewed"))

	batch := NodeRun{ID: "batch", Node: "integrate", Path: returnPlanPath + "/integrate", Kind: integrateKind}
	returnOK(t, s.StartNodes(ctx, id, []NodeRun{batch}, nil, at))
	returnOK(t, s.ClaimBatch(ctx, id, batch.Path, 0, c.candidate, "refs",
		`{"composed":[{"task":1,"commit":"`+c.candidate+`"}]}`, []int64{1}))
	returnOK(t, s.EndBatch(ctx, id, BatchEnd{
		Path: batch.Path, Outcome: nodePassedOutcome, Over: c.candidate,
	}, nil, at))
	returnOK(t, s.EndNodes(ctx, id, []NodeEnd{{Path: built.Path, Outcome: nodePassedOutcome}}, at))
	returnOK(t, s.EndEpic(ctx, id, PhaseClean, "", nil, at))

	release := NodeRun{ID: "release", Node: "release", Path: "release", Kind: releaseKind, Attempt: 1}
	returnOK(t, s.StartNodes(ctx, id, []NodeRun{release}, nil, at))
	returnOK(t, s.StartRelease(ctx, id, at))
	tip := c.candidate
	var commits []string
	if merged {
		c.candidate = strings.Repeat("d", 40)
		commits = []string{c.candidate}
	}
	returnOK(t, s.PrepareNode(ctx, id, "release", 1, c.candidate, ""))
	returnOK(t, s.RecordRelease(ctx, id, ReleaseRun{
		Part:     ReleasePartCandidate,
		Attempt:  1,
		Evidence: "0 origin main",
		Commits:  commits,
		Start:    tip,
		Head:     c.candidate,
		Passed:   true,
		At:       at,
	}))
	returnOK(t, s.RecordRelease(ctx, id, ReleaseRun{
		Part: ReleasePartReview, Position: 1, Attempt: 1, Step: returnReviewer, Head: c.candidate,
		End: "gate_failed", Reason: returnReason, At: at,
	}))
	runs, err := s.NodeRuns(ctx, id)
	returnOK(t, err)
	c.release = runs[slices.IndexFunc(runs, func(run NodeRun) bool { return run.Kind == releaseKind })]
	c.engineer = NodeRun{
		ID: "correction", Node: "fix", Path: "release/A1/fix", Kind: EngineerRun,
	}
	return c
}

// The refusal goes straight back to the Engineer as the same work record.
func TestReturnCandidateReopensTheAssignment(t *testing.T) {
	t.Parallel()
	c := refusedCandidate(t)
	before := c.flow(t)
	returned, err := c.call(t)
	if err != nil || !returned {
		t.Fatalf("return = %v, %v", returned, err)
	}
	after := c.flow(t)

	if after.Epic.Phase != "correcting" || !after.Epic.PhaseAt.Equal(returnAt()) ||
		after.Epic.Base != c.base || after.Epic.StoredBase != c.candidate {
		t.Errorf("change = %q since %v, base %s, stored %s",
			after.Epic.Phase, after.Epic.PhaseAt, after.Epic.Base, after.Epic.StoredBase)
	}
	if after.Pending != 0 || len(after.Epic.Turns) != 0 || after.Actions != 0 || after.Epic.OpenQuestions != 0 {
		t.Errorf("the correction asked for planning: %d triggers, turns %+v, %d actions, %d questions",
			after.Pending, after.Epic.Turns, after.Actions, after.Epic.OpenQuestions)
	}

	// Every fact about the original work survives. Only the attempt moves on.
	was, now := before.Epic.Tasks[0], after.Epic.Tasks[0]
	want := ClimbedBuild(was.Build, 2, returnReason)
	if len(after.Epic.Tasks) != 1 || now.Status != taskOpen || now.Batch != "" || now.Build != want {
		t.Errorf("task = %s in %q with %+v, want open with %+v", now.Status, now.Batch, now.Build, want)
	}
	if now.Build.Base != c.base || now.Build.RedRun != returnRed || now.Red == nil != (was.Red == nil) ||
		now.Generation != was.Generation || now.Writer != was.Writer || now.WriterReason != was.WriterReason {
		t.Errorf("the original attempt was not retained: %+v", now)
	}
	if !reflect.DeepEqual(now.Files, was.Files) || !reflect.DeepEqual(now.Requirements, was.Requirements) ||
		!reflect.DeepEqual(now.Evidence, was.Evidence) || !reflect.DeepEqual(now.Reviews, was.Reviews) ||
		len(now.Reviews) != 1 || !reflect.DeepEqual(now.Versions, was.Versions) {
		t.Errorf("scope or reviews changed: %+v, was %+v", now, was)
	}
	if len(now.Rungs) != 2 {
		t.Fatalf("rungs = %+v, want the refused try and its correction", now.Rungs)
	}
	if got := now.Rungs[0]; got.Rung != 1 || got.Outcome != RungFailed || got.Reason != returnReason {
		t.Errorf("refused try = %+v", got)
	}
	if got := now.Rungs[1]; got.Rung != 2 || got.Kind != RungAttempt || got.MovedBy != MovedByFinding ||
		got.Step != returnReviewer || got.Cause != returnReason || got.Outcome != "" {
		t.Errorf("correction try = %+v", got)
	}

	// The release keeps its refusal and stays at its attempt for the resume.
	added := slices.DeleteFunc(slices.Clone(after.Releases), func(run ReleaseRun) bool {
		return slices.ContainsFunc(before.Releases, func(old ReleaseRun) bool { return reflect.DeepEqual(old, run) })
	})
	wantReplan := ReleaseRun{
		Part: ReleasePartReplan, Attempt: 1, Step: replanStepName, Head: c.candidate, Evidence: returnReviewer,
		Reason: returnReason, At: returnAt(),
	}
	if len(added) != 1 || !reflect.DeepEqual(added[0], wantReplan) || len(after.Releases) != len(before.Releases)+1 {
		t.Errorf("release history added %+v, want %+v", added, wantReplan)
	}
	i := slices.IndexFunc(after.Runs, func(run NodeRun) bool { return run.Path == c.engineer.Path })
	if i < 0 || after.Runs[i].State != NodeRunning || after.Runs[i].ID != c.engineer.ID ||
		len(after.Runs) != len(before.Runs)+1 {
		t.Fatalf("engineer run = %+v", after.Runs)
	}
	for _, run := range before.Runs {
		if !slices.ContainsFunc(after.Runs, func(kept NodeRun) bool { return reflect.DeepEqual(kept, run) }) {
			t.Errorf("node run %s changed", run.Path)
		}
	}
	if building, listErr := c.s.BuildEpics(t.Context()); listErr != nil || !slices.Contains(building, graphFirstID) {
		t.Errorf("building = %v, %v", building, listErr)
	}

	// A replay changes nothing, and resuming is insufficient without fresh integration.
	returned, err = c.call(t)
	if err != nil || returned || !reflect.DeepEqual(c.flow(t), after) {
		t.Fatalf("replay = %v, %v", returned, err)
	}
	fixed := now.Build
	fixed.Stage = "review"
	returnOK(t, c.s.SetTaskBuild(t.Context(), graphFirstID, 1, now.Build, fixed))
	returnOK(t, c.s.AcceptTask(t.Context(), graphFirstID, 1, fixed, "reviewed"))
	returnOK(t, c.s.EndNodes(t.Context(), graphFirstID, []NodeEnd{{Path: c.engineer.Path}}, returnAt()))
	returnOK(t, c.s.ResumeReplannedRelease(t.Context(), graphFirstID, c.release.Path, 1, returnAt()))
	returnOK(t, c.s.StartRelease(t.Context(), graphFirstID, returnAt()))
	c.release.Attempt, c.engineer.Path, c.engineer.ID = 2, "release/A2/fix", "second"
	resumed := c.flow(t)
	returned, err = c.call(t)
	if err != nil || returned || !reflect.DeepEqual(c.flow(t), resumed) {
		t.Fatalf("second refusal = %v, %v", returned, err)
	}
}

// Anything that moved, holds or competes leaves the store exactly as it was,
// so the controller can take the standard stop.
func TestReturnCandidateDeclinesWithoutWriting(t *testing.T) {
	t.Parallel()
	owner := Maker{By: MakerOwner}
	exec := func(statement string) func(*testing.T, *returnCase) {
		return func(t *testing.T, c *returnCase) {
			t.Helper()
			proofExec(t, c.s, statement, graphFirstID)
		}
	}
	record := func(run ReleaseRun) func(*testing.T, *returnCase) {
		return func(t *testing.T, c *returnCase) {
			t.Helper()
			if run.Head == "" {
				run.Head = c.candidate
			}
			run.At = epicCreated()
			returnOK(t, c.s.RecordRelease(t.Context(), graphFirstID, run))
		}
	}
	for name, change := range map[string]func(*testing.T, *returnCase){
		"another candidate": func(_ *testing.T, c *returnCase) { c.candidate = strings.Repeat("d", 40) },
		"another attempt":   func(_ *testing.T, c *returnCase) { c.release.Attempt++ },
		"another node":      func(_ *testing.T, c *returnCase) { c.release.ID = "older" },
		"release stopped": func(t *testing.T, c *returnCase) {
			t.Helper()
			returnOK(t, c.s.StopRelease(t.Context(), graphFirstID, c.release.Path, 1, "stopped", epicCreated()))
		},
		"owner stop": func(t *testing.T, c *returnCase) {
			t.Helper()
			_, err := c.s.StopEpic(t.Context(), graphFirstID, owner, epicCreated())
			returnOK(t, err)
		},
		"owner pause": func(t *testing.T, c *returnCase) {
			t.Helper()
			returnOK(t, c.s.PauseEpic(t.Context(), graphFirstID, owner, epicCreated()))
		},
		"limit pause": exec(`UPDATE epics SET paused=1,pause_source='limit' WHERE id=$1`),
		"parked":      exec(`UPDATE epics SET parked='waiting' WHERE id=$1`),
		"pending instruction": func(t *testing.T, c *returnCase) {
			t.Helper()
			returnOK(t, c.s.KickEpic(t.Context(), graphFirstID, "Look first", owner, epicCreated()))
		},
		"running turn": exec(`INSERT INTO epic_turns (epic,seq,state,seen,started) VALUES ($1,1,'running',0,1)`),
		"pending action": exec(`INSERT INTO planner_actions (epic,turn,position,kind,reason,state)
 VALUES ($1,1,0,'send_back','redo','pending')`),
		"open question": exec(`INSERT INTO epic_questions (epic,seq,turn,text) VALUES ($1,1,1,'Which?')`),
		"standing wait": exec(`INSERT INTO epic_waits
 (epic,seq,words,until,decision,start,check_every,max_wait,next_check,deadline,state)
 VALUES ($1,1,'peer','[]','d',1,1,1,1,1,'standing')`),
		"evidence amendment": exec(`INSERT INTO epic_amendments
 (epic,seq,requirement,amender,prior_item,item,reason,base,state,red_run,created)
 VALUES ($1,1,'R3','owner','{}','{}','clarify','b','checking','r',1)`),
		"requested merge": exec(`INSERT INTO epic_main_takes (epic,seq,path,created) VALUES ($1,1,'M1/take_main',1)`),
		"open step": exec(`INSERT INTO steps (id,agent,prompt,output_schema,workspace,revision,worktree,done_value,
 read_only,owned,gate,gate_limit,started,checks,result,status,end_value,reason,ended,epic)
 VALUES ('busy','a','','','','','','done',TRUE,'[]','[]',0,1,'[]','','','','',0,$1)`),
		"running check": exec(`INSERT INTO epic_node_checks
 (id,epic,path,revision,argv,limit_seconds,needs,state,created) VALUES ('busy',$1,'x','r','[]',1,'[]','running',1)`),
		"running evidence": exec(`INSERT INTO evidence_runs (id,epic,item,revision,phase,source,state,spec,created)
 VALUES ('busy',$1,'R3','r','green','captured','judging','{}',1)`),
		"other node": exec(`INSERT INTO epic_node_runs (epic,path,id,node,kind,state)
 VALUES ($1,'other','other','other','agent','running')`),
		"failed publication": record(ReleaseRun{Part: ReleasePartStep, Position: 1, Attempt: 1, Step: "push"}),
		"unrecorded publication": func(t *testing.T, c *returnCase) {
			t.Helper()
			proofExec(t, c.s, `INSERT INTO epic_node_checks
 (id,epic,path,revision,argv,limit_seconds,needs,state,created) VALUES ($1,$2,'release','r','[]',1,'[]','ended',1)`,
				ReleaseStepWorkID(c.release, nil, 1), graphFirstID)
		},
		"after release": record(ReleaseRun{Part: ReleasePartAfterRelease, Position: 1, Attempt: 1, Step: "R3"}),
		"selected shipment": record(ReleaseRun{
			Part: ReleasePartShipping, Position: 1, Attempt: 1, Evidence: `{"id":"g","state":"selected"}`,
		}),
		"landed": exec(`UPDATE epics SET landing=1 WHERE id=$1`),
		"tagged": exec(`UPDATE epics SET release_tag='v1' WHERE id=$1`),
		"reviewer approved since": record(ReleaseRun{
			Part: ReleasePartReview, Position: 2, Attempt: 1, Step: returnReviewer, End: judgeEndDone, Passed: true,
		}),
		"already returned":    record(ReleaseRun{Part: ReleasePartReplan, Attempt: 1, Step: replanStepName}),
		"withdrawn candidate": record(ReleaseRun{Part: ReleasePartVerify, Attempt: 1, Reason: "main moved"}),
		"replaced candidate": record(ReleaseRun{
			Part: ReleasePartCandidate, Position: 1, Attempt: 1, Head: strings.Repeat("e", 40), Passed: true,
		}),
		"moved integration":     exec(`UPDATE epics SET stored_base='newer' WHERE id=$1`),
		"unverified candidate":  exec(`UPDATE epics SET candidate='newer' WHERE id=$1`),
		"moved original base":   exec(`UPDATE epics SET base='newer' WHERE id=$1`),
		"task already reopened": exec(`UPDATE epic_tasks SET status='open' WHERE epic=$1`),
		"planned task":          exec(`UPDATE epic_tasks SET turn=1 WHERE epic=$1`),
		"unintegrated task":     exec(`UPDATE epic_tasks SET batch='' WHERE epic=$1`),
		"second task": exec(`INSERT INTO epic_tasks (epic,seq,turn,title,deliverable,evidence)
 SELECT epic,2,1,title,deliverable,evidence FROM epic_tasks WHERE epic=$1`),
		"used engineer path": func(_ *testing.T, c *returnCase) { c.engineer.Path = returnPlanPath + "/build/T1" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := refusedCandidate(t)
			change(t, c)
			before := c.flow(t)
			returned, err := c.call(t)
			if err != nil || returned {
				t.Fatalf("return = %v, %v; want a decline", returned, err)
			}
			if after := c.flow(t); !reflect.DeepEqual(after, before) {
				t.Errorf("a declined return wrote %+v, was %+v", after, before)
			}
		})
	}
}

// A return the caller cannot have meant is an error. A write that fails after
// the task reopened leaves nothing behind.
func TestReturnCandidateErrorsWithoutWriting(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*returnCase){
		"no reviewer":           func(c *returnCase) { c.reviewer = "" },
		"not the Engineer":      func(c *returnCase) { c.engineer.Kind = "plan" },
		"another task":          func(c *returnCase) { c.engineer.Task = 2 },
		"engineer id collision": func(c *returnCase) { c.engineer.ID = c.release.ID },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := refusedCandidate(t)
			change(c)
			before := c.flow(t)
			if returned, err := c.call(t); err == nil || returned {
				t.Fatalf("return = %v, %v; want an error", returned, err)
			}
			if after := c.flow(t); !reflect.DeepEqual(after, before) {
				t.Errorf("a failed return wrote %+v, was %+v", after, before)
			}
		})
	}
}

// Two controllers that saw the same refusal commission one correction.
func TestReturnCandidateOnce(t *testing.T) {
	t.Parallel()
	c := refusedCandidate(t)
	type result struct {
		returned bool
		err      error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			returned, err := c.s.ReturnCandidate(
				t.Context(), graphFirstID, c.release, c.engineer, c.candidate, c.reviewer, returnReason, returnAt(),
			)
			results <- result{returned, err}
		}()
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.returned == second.returned {
		t.Fatalf("returns = %+v, %+v; want exactly one", first, second)
	}
}

func TestReturnCandidateAfterEarlierCorrection(t *testing.T) {
	t.Parallel()
	c := refusedCandidate(t)
	for _, run := range []ReleaseRun{
		{Part: ReleasePartReplan, Attempt: 0, Step: replanStepName},
		{Part: ReleasePartShipping, Attempt: 1, Evidence: `{"id":"solo","state":"selected","members":["` + graphFirstID + `"]}`},
	} {
		run.At = returnAt()
		returnOK(t, c.s.RecordRelease(t.Context(), graphFirstID, run))
	}
	if returned, err := c.call(t); err != nil || !returned {
		t.Fatalf("new submission must permit independent correction, got %v, %v", returned, err)
	}
	shipping, err := LastShipping(c.flow(t).Releases)
	returnOK(t, err)
	if shipping.ID != "" {
		t.Fatal("refused candidate still selected")
	}
}

func TestReturnCandidateFromSelectedMerge(t *testing.T) {
	t.Parallel()
	c := refusedSubmission(t, true)
	integrated := c.flow(t).Epic.StoredBase
	if returned, err := c.call(t); !returned || err != nil {
		t.Fatalf("the selected merge could not return: %v, %v", returned, err)
	}
	after := c.flow(t)
	if after.Epic.StoredBase != integrated || integrated == c.candidate || after.Epic.Tasks[0].Build.Base != c.base {
		t.Fatal("the target's changes entered the assignment")
	}
}

func TestCanReturnSubmission(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		shipping string
		want     bool
	}{
		{`{"state":"selected","members":["own"]}`, true},
		{`{"state":"selected","members":["own","peer"]}`, false},
		{`{"state":"selected","members":["peer"]}`, false},
	} {
		runs := []ReleaseRun{{Part: ReleasePartShipping, Evidence: tc.shipping, Attempt: 1}}
		if got, err := CanReturnSubmission("own", runs); err != nil || got != tc.want {
			t.Errorf("selection %s: got %t, %v", tc.shipping, got, err)
		}
	}
}

// A new generation owes fresh checks against the original base, with the
// planner's reason alongside the outstanding review, even on a second reopen.
func TestSendBackDuringCandidateCorrection(t *testing.T) {
	t.Parallel()
	c := refusedCandidate(t)
	if returned, err := c.call(t); err != nil || !returned {
		t.Fatalf("return: %t %v", returned, err)
	}
	for generation := int64(1); generation <= 2; generation++ {
		action := PlannerAction{
			Epic:     graphFirstID,
			Turn:     generation,
			Position: 1,
			Task:     1,
			Kind:     ActionSendBack,
			Reason:   "Correct the untranslated greeting.",
		}
		ctx := t.Context()
		err := c.s.writeDB(ctx, func(db sqlcgen.DBTX) error {
			_, sendErr := sendBack(ctx, sqlcgen.New(db), action, returnAt())
			return sendErr
		})
		returnOK(t, err)
		flow := c.flow(t)
		task := flow.Epic.Tasks[0]
		if task.Generation != generation || task.Build.Base != c.base || flow.Epic.StoredBase != c.candidate ||
			task.Build.Failure != action.Reason || task.Build.Stage != "red" ||
			len(task.Rungs) != 1 || task.Rungs[0].MovedBy != MovedBySendBack ||
			task.Rungs[0].Step != returnReviewer || task.Rungs[0].Assertion != returnReason {
			t.Errorf(
				"reopen %d lost comparison, decision or finding: build %+v rungs %+v",
				generation,
				task.Build,
				task.Rungs,
			)
		}
	}
}

// The reviewer may stop publication without requesting an immediate return.
// A later planner action still needs the original before measurement.
func TestSendBackAfterStoppedCommission(t *testing.T) {
	t.Parallel()
	c := refusedCandidate(t)
	ctx := t.Context()
	returnOK(t, c.s.StopRelease(ctx, graphFirstID, c.release.Path, 1, returnReason, returnAt()))
	action := PlannerAction{
		Epic: graphFirstID, Turn: 1, Position: 1, Task: 1, Kind: ActionSendBack,
		Reason: "Fix the greeting and check the original measurement.",
	}
	returnOK(t, c.s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		_, err := sendBack(ctx, sqlcgen.New(db), action, returnAt())
		return err
	}))
	epic := c.flow(t).Epic
	task := epic.Tasks[0]
	if task.Build.Base != c.base || epic.StoredBase != c.candidate || task.Build.Stage != "red" ||
		task.Build.Failure != action.Reason || task.Build.RedRun != "" || task.SubmissionFinding() != "" {
		t.Errorf(
			"phase %s, retained %s, want fresh comparison on %s, got %+v",
			epic.Phase,
			epic.StoredBase,
			c.base,
			task.Build,
		)
	}
}

// An explicit take_main changes which edits belong to this Change.
// A new generation needs a measurement at that origin, not at either
// the previous baseline or the tip containing the Engineer's changes.
func TestCommissionReopensAfterTakingMain(t *testing.T) {
	t.Parallel()
	c := refusedCandidate(t)
	if returned, err := c.call(t); err != nil || !returned {
		t.Fatalf("return: %t %v", returned, err)
	}
	ctx := t.Context()
	returnOK(t, c.s.TakeMain(ctx, graphFirstID, "Take the updated CLI.", Maker{By: MakerOwner}, returnAt()))
	path := TakeMainPath(1)
	run := NodeRun{Path: path, ID: "take-main", Node: TakeMainKind, Kind: TakeMainKind}
	returnOK(t, c.s.StartNodes(ctx, graphFirstID, []NodeRun{run}, nil, returnAt()))
	end := TakeMainEnd{
		Path: path, Outcome: nodePassedOutcome, From: c.candidate,
		Origin: strings.Repeat("e", 40), Merge: strings.Repeat("f", 40),
	}
	returnOK(t, c.s.EndTakeMain(ctx, graphFirstID, end, returnAt()))
	action := PlannerAction{
		Epic: graphFirstID, Turn: 1, Position: 1, Task: 1, Kind: ActionSendBack,
		Reason: "Fix the greeting on the updated CLI.",
	}
	returnOK(t, c.s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		_, err := sendBack(ctx, sqlcgen.New(db), action, returnAt())
		return err
	}))
	epic := c.flow(t).Epic
	task := epic.Tasks[0]
	if epic.Base != end.Origin || epic.StoredBase != end.Merge || task.Build.Base != epic.Base ||
		task.Build.Stage != "red" || task.Build.RedRun != "" || task.SubmissionFinding() != returnReason {
		t.Errorf("origin %s, merge %s, comparison %+v", epic.Base, epic.StoredBase, task.Build)
	}
}
