//go:build proofreplay

package integration_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/stepmcp"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

func TestProofJudgment(t *testing.T) {
	r := &traceReplay{
		evidenceKillRig: newEvidenceKillRig(t),
		at:              newClockDriver(t).Now(),
		want:            map[string]*proof.Record{},
	}
	r.prepare(t)
	r.db = traceDB(t, r.f.dbPath)
	r.mutate(t)
	storedBase := r.producer.scope.Candidate
	stepReadoptWrite(t, filepath.Join(r.producer.dir, "resolution"), "retain independent shutdown report\n")
	stepReadoptGit(t, r.producer.dir, "add", "resolution")
	stepReadoptGit(t, r.producer.dir, "commit", "-qm", "resolve report")
	r.producer.scope.Candidate = stepReadoptGit(t, r.producer.dir, "rev-parse", "HEAD")
	pgtest.Exec(t, r.db, "UPDATE epics SET stored_base=$1 WHERE id=$2", storedBase, traceProducer)
	s := traceStore(t, r.f.dbPath)
	defer func() { traceCheck(t, s.Close()) }()
	c := traceConsumer(r.producer, "stop", "green", 0)
	prior := r.judgmentRecords(t, s, c)
	traceCheck(
		t,
		s.RecordIntegrateRound(
			t.Context(),
			traceProducer,
			store.IntegrateRound{
				Path:        "batch",
				Task:        1,
				Attempt:     1,
				Round:       1,
				Head:        c.Scope.Candidate,
				Verdict:     "merged",
				Explanation: "retain shutdown report",
			},
			r.at,
		),
	)
	stop := r.startReaders(t)
	defer stop()
	client := judgmentClient{r.transports[1]}
	t.Run("late_dependency", func(t *testing.T) {
		deps := client.pages(t, "dependencies", 1)
		if len(deps) < 3 || deps[2].GetDependency().Identity != "v2" {
			t.Fatal(deps)
		}
		comparisons := client.pages(t, "comparisons", 1)
		original, stored := comparisons[0].GetOriginalBase(), comparisons[1].GetStoredBase()
		if original.Base != c.Scope.Base || stored.Base != storedBase ||
			original.Head.Candidate != c.Scope.Candidate ||
			!strings.Contains(original.GetDiff(), "version=99") ||
			strings.Contains(
				stored.GetDiff(),
				"version=99",
			) || !strings.Contains(stored.GetDiff(), "retain independent") || !strings.Contains(stored.Head.Resolution, "retain shutdown report") {
			t.Fatal(comparisons)
		}
		gate := client.pages(t, "gates", 5)[0].GetGate()
		if gate.Version != r.producer.pin.SHA256 || string(gate.Declaration.OriginalToml) != shutdownDeclaration {
			t.Fatal(gate)
		}
		t.Logf(
			"original=%s stored=%s candidate=%s pinned=%s late=%v",
			original.Base,
			stored.Base,
			original.Head.Candidate,
			gate.Version,
			deps[2].GetDependency(),
		)
	})
	t.Run("opposite_choices", func(t *testing.T) {
		coverage := client.pages(t, "coverage", 1)
		if len(coverage) != 2 ||
			!slices.Equal(coverage[1].GetCoverage().Members, []string{"sibling", "context", "manual heading"}) ||
			len(coverage[1].GetCoverage().Gaps) > 0 {
			t.Fatal(coverage)
		}
		t.Log("shared and unique coverage", coverage[0].GetCoverage(), coverage[1].GetCoverage())
		for _, run := range []bool{false, true} {
			reason := "Focused covers sibling and context with identical inputs and reports. Omit the expensive redundant batch."
			if run {
				reason = "The late toolchain lock changed. Rerun the batch because the previous report cannot cover the new binary."
			}
			v := kinds.SettleVerification(
				kinds.VerifyEnd{
					Done: true,
					Return: fmt.Sprintf(
						`{"gates":[{"gate":"batch","run":%t,"reason":%q}],"requirements":[]}`,
						run,
						reason,
					),
				},
				[]kinds.DoneGate{{Name: "batch"}, {Name: "focused"}},
				kinds.VerifyScope{},
			)
			if v.Skips("batch") == run || v.Skips("focused") || v.Gates[0].Reason != reason {
				t.Fatal(v)
			}
			id, manifest := "overlap", "focused-manifest"
			if run {
				id, manifest = "changed", "suite-manifest"
			}
			answer := &proof.SelectionReturn{
				Decision: &v1.ProofRecord_SelectionDecision{
					Dispositions: []*v1.ProofRecord_Disposition{
						{
							ObligationId: "stop-claim",
							Action:       "run",
							Reason:       reason,
							Coverage:     coverage[0].GetCoverage(),
						},
					},
				},
				Batches: []*v1.ProofRecord_Execution{
					{ManifestId: manifest, Consumers: []*v1.ProofRecord_Consumer{c}, Generation: 1},
				},
			}
			prior = r.selectRecorded(t, s, client, c, prior, id, controlledSelection{t, answer})
			t.Log(v.Gates)
		}
	})
	for _, name := range []string{"skip_without_credit", "omitted_choice", "mandatory_capture", "after_release"} {
		t.Run(name, func(t *testing.T) { judgmentBatch(t, name) })
	}
	t.Run("unavailable_and_recovery", func(t *testing.T) {
		missing := r.selectRecorded(t, s, client, c, prior, "missing", proof.Unavailable{})
		choice := &v1.ProofRecord_Disposition{
			ObligationId: "stop-claim",
			Action:       "run",
			Reason:       "Retry with explicit shutdown report because the first execution lost it",
		}
		answer := &proof.SelectionReturn{
			Decision: &v1.ProofRecord_SelectionDecision{Dispositions: []*v1.ProofRecord_Disposition{choice}},
			Batches: []*v1.ProofRecord_Execution{
				{ManifestId: "suite-manifest", Consumers: []*v1.ProofRecord_Consumer{c}, Generation: 1},
			},
		}
		answer.Recovery = []*v1.ProofRecord_Recovery{
			{
				AttemptId:      "batch-1-attempt",
				Generation:     2,
				Consumers:      []*v1.ProofRecord_Consumer{c},
				ObservationIds: []string{"batch-1-obs"},
				Interruption:   "Need an independent report after retry",
			},
		}
		prior = r.selectRecorded(t, s, client, c, missing, "retry", controlledSelection{t, answer})
		record, err := client.ReadProofs(
			t.Context(),
			proof.Access{},
			&v1.ProofsGetRequest{
				Version:  1,
				Root:     &v1.ProofsGetRequest_Change{Change: traceProducer},
				Selector: &v1.ProofsGetRequest_RecordId{RecordId: "retry-recover-batch-1-attempt"},
			},
		)
		traceCheck(t, err)
		if !proto.Equal(record.Records[0].GetRequest().GetRecovery(), answer.Recovery[0]) {
			t.Fatal(record)
		}
		t.Log("recovery", record.Records[0].GetRequest().GetRecovery())
	})
	t.Run("owner_priorities", func(t *testing.T) {
		t.Run("planner", func(t *testing.T) {
			prompt, err := planner.Prompt(
				store.ChangeRow{ID: traceProducer},
				1,
				nil,
				nil,
				nil,
				planner.Held{},
				store.ParkHistory{},
			)
			traceCheck(t, err)
			checkChangeGuide(t, prompt, "You decide and record", "change_get")
		})
		t.Run("verification", func(t *testing.T) {
			prompt, err := interpret.ReplayVerifyPrompt(traceProducer, c.Scope.Base, c.Scope.Candidate)
			traceCheck(t, err)
			checkChangeGuide(
				t,
				prompt,
				"We should only test deltas that we believe might have shifted.",
				"Reuse prior results where their inputs and assertions still hold.",
				"least costly set of gates",
				"Run both only when each addresses a plausible gap",
				"A skip records no pass",
				c.Scope.Base,
				c.Scope.Candidate,
			)
		})
		t.Run("evidence_judge", func(t *testing.T) {
			run := store.EvidenceRun{
				Phase:  "hidden-phase",
				Source: "hidden-source",
				Spec:   evidence.Item{Capture: []string{"check"}},
			}
			prompt, err := enginehost.ReplayEvidencePrompt(run)
			traceCheck(t, err)
			if strings.Contains(prompt, run.Phase) || strings.Contains(prompt, run.Source) {
				t.Fatal("blind verdict leaked phase or source")
			}
			checkGuidance(
				t,
				prompt,
				"model judgment",
				"parallel work after interfaces",
				"small prompts",
				"materiality decisions",
				"base failure",
				"candidate success",
				"by Change",
				"blind verdict use only the listed evidence",
				`Command: ["check"]`,
			)
		})
		t.Run("Director_design_guide", func(t *testing.T) {
			guide, err := stepmcp.ReplayDesignGuide(t.Context())
			traceCheck(t, err)
			checkGuidance(
				t,
				guide,
				"model judgment",
				"parallel work after interfaces",
				"small prompts",
				"proof_get with design",
				"plan_get",
				"meaningfully changed or threatened",
				"red, green",
				"least costly sufficient evidence",
				"independent controls and fresh runs",
			)
		})
		t.Run("selection_input", func(t *testing.T) {
			d := &v1.ProofRecord_Disposition{
				ObligationId: "stop-claim",
				Action:       "run",
				Reason:       "Run the suite for its independent shutdown control after changed inputs",
			}
			answer := &proof.SelectionReturn{
				Decision: &v1.ProofRecord_SelectionDecision{Dispositions: []*v1.ProofRecord_Disposition{d}},
				Batches: []*v1.ProofRecord_Execution{
					{ManifestId: "suite-manifest", Consumers: []*v1.ProofRecord_Consumer{c}, Generation: 1},
				},
			}
			r.selectRecorded(t, s, client, c, prior, "priority-choice", controlledSelection{t, answer})
		})
		t.Run("reproduction", func(t *testing.T) {
			prompt, err := enginehost.ReproJudgePrompt(
				enginehost.ReproJudgeInput{
					Base:   c.Scope.Base,
					Commit: c.Scope.Candidate,
					Repro:  store.NodeCheck{Epic: traceProducer},
				},
			)
			traceCheck(t, err)
			for _, fact := range []string{"2026-12-11", "2026-12-12", "2026-12-13", "red, green and combined regression safety", "proof_get", traceProducer, c.Scope.Base, c.Scope.Candidate} {
				if !strings.Contains(prompt, fact) {
					t.Fatal(fact)
				}
			}
			checkChangeGuide(t, prompt, "Read only what is below", "Decide whether this reproduction contradicts red")
		})
	})
	t.Run("fresh_control", func(t *testing.T) {
		ob := r.want["stop-claim"].GetObligation()
		for _, fresh := range []bool{true, false} {
			record := &proof.Record{
				Id: "control",
				Payload: &v1.ProofRecord_Obligation_{
					Obligation: &v1.ProofRecord_Obligation{Consumer: ob.Consumer, Fresh: fresh},
				},
			}
			floor := kinds.SelectionFloor{}
			if !fresh {
				floor.Independent = []string{"control"}
			}
			skip := &v1.ProofRecord_Disposition{ObligationId: record.Id, Action: "skip", Reason: "same names in batch"}
			result := kinds.SettleProofSelection(
				[]*proof.Record{record},
				floor,
				&proof.SelectionReturn{
					Decision: &v1.ProofRecord_SelectionDecision{Dispositions: []*v1.ProofRecord_Disposition{skip}},
				},
			)
			if result.Dispositions[0].Action != "run" {
				t.Fatal(result)
			}
			t.Logf(
				"near-identical control fresh=%t independent=%v preserved %v",
				fresh,
				floor.Independent,
				result.Dispositions,
			)
		}
	})
	t.Run("cost_and_coverage", func(t *testing.T) {
		coverage := client.pages(t, "coverage", 1)[0].GetCoverage()
		if !slices.Equal(coverage.Members, []string{"sibling", "context"}) ||
			!slices.Equal(coverage.Gaps, []string{"manual heading"}) {
			t.Fatal(coverage)
		}
		history := client.pages(t, "history", 1)
		var total int64
		for i := 0; i < 2; i++ {
			check, err := s.NodeCheck(t.Context(), fmt.Sprintf("batch-%d", i))
			traceCheck(t, err)
			h := history[i+1].GetHistory()
			if h.ObservationId != check.ID+"-obs" || h.Cost.GetCpuMicros() != check.Cost.CPUUsec || check.Exit != 1-i ||
				i == 0 && !strings.Contains(h.Failure, "missing shutdown report") {
				t.Fatal(check, h)
			}
			total += h.Cost.GetCpuMicros()
			t.Log(check.ID, history[i+1].Reason, h)
		}
		if total != 18000001 {
			t.Fatal(total)
		}
		t.Log("failed and retry CPU micros", total, "coverage", coverage, "unique heading remains due")
	})
	t.Run("unavailable_history", func(t *testing.T) {
		e := client.pages(t, "history", 4)[0]
		run, err := s.EvidenceRun(t.Context(), "aa01")
		traceCheck(t, err)
		if e.GetHistory().Cost != nil || !strings.Contains(e.Reason, run.ID) ||
			!strings.Contains(e.Reason, "unavailable") {
			t.Fatal(e)
		}
		t.Log(e.Reason)
	})
	t.Run("invalidated_evidence", func(t *testing.T) {
		e := client.pages(t, "invalidation", 1)[0]
		if !slices.Contains(e.RelatedKeys, "batch-0-attempt") || e.GetInvalidation().RecordId != "batch-1-attempt" {
			t.Fatal(e)
		}
		t.Log(e.GetInvalidation(), e.RelatedKeys)
	})
}

func judgmentBatch(t *testing.T, name string) {
	req := store.ChangeRequirement{
		ID: "R1",
		Item: evidence.Item{
			Kind:         evidence.KindTest,
			Conclusion:   "shutdown",
			AfterRelease: name == "after_release",
			Tests:        []string{"stop_test.go"},
			Capture:      []string{"check"},
		},
	}
	rows := kinds.Rows{Epic: store.ChangeRow{Requirements: []store.ChangeRequirement{req}}}
	run := store.NodeRun{
		ID:          "batch",
		Attempt:     1,
		Revision:    "candidate",
		RefsChecked: true,
		Result:      `{"composed":[{"task":1}]}`,
	}
	scope := kinds.VerifyScopeOf(run, rows, 0)
	if name == "mandatory_capture" {
		scope.Floor = []string{"R1"}
		rows.Epic.Tasks = []store.ChangeTask{{Seq: 1, Requirements: []string{"R1"}}}
	}
	reply := `{"gates":[],"requirements":[],"reproductions":[{"requirement":"R1","run":false,"reason":"unchanged test and base"}]}`
	if name == "omitted_choice" {
		reply = `{"gates":[],"requirements":[]}`
	}
	if name == "after_release" {
		reply = strings.Replace(reply, "false", "true", 1)
	}
	for _, done := range []bool{true, false} {
		v := kinds.SettleVerification(kinds.VerifyEnd{Step: "v", Done: done, Return: reply}, nil, scope)
		run.Result = fmt.Sprintf(`{"composed":[{"task":1}],"verification":%s}`, traceJSON(t, v))
		act := (kinds.Integrate{}).Decide(kinds.Node{Run: run}, rows)
		t.Logf("done=%t choice=%+v action=%+v", done, v, act)
		switch {
		case name == "after_release":
			if len(scope.Tests) != 0 || act.Kind != kinds.ActAdvance {
				t.Fatal(act)
			}
		case name == "mandatory_capture" && done:
			if act.Kind != kinds.ActCapture || !slices.Contains(act.Items, "R1") {
				t.Fatal(act)
			}
		case name == "skip_without_credit" && done:
			if act.Kind != kinds.ActAdvance || len(act.IDs) != 0 ||
				!strings.Contains(act.Output, "skipped reproduction R1") {
				t.Fatal(act)
			}
		case name != "mandatory_capture":
			if act.Kind != kinds.ActRepro || len(act.IDs) != 1 {
				t.Fatal(act)
			}
		}
	}
}
