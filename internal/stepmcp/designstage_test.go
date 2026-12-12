package stepmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// stageTestDesign is the id of the design the design_stage tests read.
const stageTestDesign = "tide-alerts"

// stageFake is a Stage client that answers GetStage with its stage and records the design of each call. A fake with no
// stage answers not_found. design_stage calls no other Stage method, so the embedded client, which is nil, serves none.
type stageFake struct {
	enginev1connect.StageClient

	stage *v1.DesignStage

	mu      sync.Mutex
	designs []string
}

// GetStage records the design it is asked for and answers with the fake's stage.
func (f *stageFake) GetStage(
	_ context.Context, req *connect.Request[v1.GetStageRequest],
) (*connect.Response[v1.GetStageResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.designs = append(f.designs, req.Msg.GetDesign())
	if f.stage == nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("design: no design "+req.Msg.GetDesign()))
	}
	return connect.NewResponse(&v1.GetStageResponse{Stage: f.stage}), nil
}

// calls returns the number of GetStage calls the fake received.
func (f *stageFake) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.designs)
}

// stagePeer serves an MCP server whose stage tools read stage, and returns its peer with the fake behind it.
func stagePeer(t *testing.T, stage *v1.DesignStage) (*peer, *stageFake) {
	t.Helper()
	fake := &stageFake{stage: stage}
	return newPeerWithEvidence(t, nil, nil, nil, WithStage(fake)), fake
}

// readStage calls design_stage on p with arguments and returns its text. It fails the test on a tool error.
func readStage(t *testing.T, p *peer, arguments string) string {
	t.Helper()
	outcome := p.tool("design_stage", arguments)
	if outcome.isError {
		t.Fatalf("design_stage %s returned an error: %s", arguments, outcome.text)
	}
	return outcome.text
}

// stagePart is the arguments of a design_stage call that reads the test design's part, with rest as its other keys.
func stagePart(part, rest string) string {
	args := `{"design":"` + stageTestDesign + `","part":"` + part + `"`
	if rest != "" {
		args += "," + rest
	}
	return args + "}"
}

// The steps of the small stage: one research step with a report, one reproduction that failed with none, a counted
// discovery and a counted closure of tide-core, a BLOCKED discovery of tide-alerts, and a discovery still running.
const (
	stageResearchStep  = "step-research"
	stageReproduceStep = "step-reproduce"
	stageDiscoveryStep = "step-discovery"
	stageBlockedStep   = "step-blocked"
	stageClosureStep   = "step-closure"
	stageRunningStep   = "step-running"
)

// stageResearchReport is the research step's report: two lines, then enough text that a small page cuts it.
func stageResearchReport() string {
	return "The poller publishes the table.\nIt reads the gauge first.\n" + strings.Repeat("report ", 40)
}

// stageLongImpact is the impact of the small stage's open item: a first line past the item text cap, then a second
// line, so its ledger line cuts it and part item gives it whole.
func stageLongImpact() string {
	return strings.Repeat("i", itemTextCap+30) + "\nThe second line says what follows."
}

// smallStage returns the stage of a design with two contracts, a few steps of every kind, three ledger items, three
// questions, two approaches with a choice, two log lines and one delegation.
func smallStage() *v1.DesignStage {
	return &v1.DesignStage{
		Design: stageTestDesign,
		Steps: []*v1.StageStep{
			{
				Step: stageResearchStep, Kind: "research", Subject: "How is a table published?\nAnd by what?",
				Repository: "/synthetic/tidepool", Revision: "abc1234", Created: 100, Status: "done",
				Report: stageResearchReport(), Ended: 110, Reason: "returned",
			},
			{
				Step: stageReproduceStep, Kind: "reproduce", Subject: "go test ./tables -run Stale", Created: 111,
				Status: "failed", Ended: 120, Reason: "the runner timed out",
			},
			{
				Step: stageDiscoveryStep, Kind: stageKindDiscovery, Subject: "tide-core", Created: 121, Status: "done",
				Report: `{"verdict":"REVISE"}`, Verdict: "REVISE", Counted: true, Ended: 130, Reason: "returned",
				Reads: []*v1.StageStepRead{{Contract: "tide-core", Version: 1}},
				Steelman: &v1.StageSteelmanReturn{
					Status: "done", Pass: stageKindDiscovery, Verdict: "REVISE",
					StrongestCase: "The poller is simple.", StrongestAlternative: "A queue.",
					Findings: []*v1.StageSteelmanFinding{
						{
							Id:       "S1",
							Contract: "tide-core",
							Impact:   "The poller drops a reading.",
							Change:   "Name the retry.",
						},
						{Id: "S2", Contract: "R2", Impact: stageLongImpact(), Change: "Decision: two days or three."},
					},
				},
			},
			{
				Step: stageBlockedStep, Kind: stageKindDiscovery, Subject: "tide-alerts", Created: 131,
				Status: "blocked", Report: `{"verdict":"BLOCKED"}`, Verdict: "BLOCKED", Ended: 135,
			},
			{
				Step: stageClosureStep, Kind: stageKindClosure, Subject: "tide-core", Delta: "R1 names the retry.",
				Created: 136, Status: "done", Report: `{"verdict":"STILL_OPEN"}`, Verdict: "STILL_OPEN",
				Counted: true, Ended: 140,
				Steelman: &v1.StageSteelmanReturn{
					Status: "done", Pass: stageKindClosure, Verdict: "STILL_OPEN",
					Ledger: []*v1.StageSteelmanWord{
						{Id: "S1", Word: "satisfied", Note: "R1 names it."},
						{Id: "S2", Word: stageWordNotSatisfied, Note: "No decision is recorded."},
					},
					Concerns: []*v1.StageSteelmanConcern{{Id: "C1", Text: "The retry has no bound."}},
				},
			},
			{
				Step: stageRunningStep, Kind: stageKindDiscovery, Subject: "tide-alerts", Created: 141,
				Status: "running", Doing: "reading tables/publish.go",
			},
		},
		Questions: []*v1.StageQuestion{
			{
				Id: 1, Contract: "tide-core", Text: "Keep the poller?", Options: []string{"Keep", "Drop"},
				Recommendation: "Keep", Asked: 100, Answer: "Keep", Accepted: true, Answered: 150,
				Maker: &v1.StageMaker{Kind: "owner_serve"},
			},
			{
				Id: 2, Contract: "tide-alerts", Text: "Two days or three?\nThe office is closed on the third.",
				Options: []string{"Two", "Three"}, Recommendation: "Two", Asked: 151, Finding: "S2",
			},
			{Id: 3, Text: "Drop the queue?", Options: []string{"Drop"}, Recommendation: "Drop", ClosedByAccept: true},
		},
		Ledger: []*v1.StageLedgerItem{
			{
				Id: "S1", Contract: "tide-core", Origin: stageKindDiscovery, Impact: "The poller drops a reading.",
				Evidence: "tables/publish.go: publish", Change: "Name the retry.", Disposition: "adopted",
				ClosureWord: "satisfied", ClosureNote: "R1 names it.", Maker: &v1.StageMaker{Kind: "owner_serve"},
			},
			{
				Id: "S2", Contract: "R2", Origin: stageKindDiscovery, Impact: stageLongImpact(),
				Evidence: strings.Repeat("evidence ", 60), Change: "Decision: two days or three.",
				Disposition: stageDispositionOpen, Question: 2,
			},
			{
				Id: "C1", Origin: stageKindClosure, Impact: "The retry has no bound.",
				Disposition: "accepted_as_risk", Frozen: true,
			},
		},
		ContractPasses: []*v1.StageContractPasses{
			{Contract: "tide-core", Discoveries: []string{stageDiscoveryStep}, Closures: []string{stageClosureStep}},
			{Contract: "tide-alerts"},
		},
		Approaches: []*v1.StageApproach{
			{Seq: 1, Name: "Poll the gauge", Shape: "A ticker reads the gauge.", Cost: "Small."},
			{Seq: 2, Name: "Queue the readings", Shape: "The gauge pushes.", Recommended: true, Reason: "No loss."},
		},
		Choice: &v1.StageChoice{Approach: 2, Words: "Go with the queue.", Maker: &v1.StageMaker{Kind: "owner_serve"}},
		Log: []*v1.StageLogLine{
			{Seq: 1, At: 100, What: "asked", Ids: []string{"Q1"}, Words: "Keep the poller?"},
			{Seq: 2, At: 150, What: "answered", Ids: []string{"Q1", "tide-core"}, Words: "Keep\nAs it is."},
		},
		Delegations: []*v1.StageDelegation{{
			Seq: 1, Kinds: []string{"disposition", "answer"}, Message: "Decide the small ones.\nAsk me the rest.",
			Decisions: []*v1.StageDecision{{Kind: "disposition", Ref: "S1", Text: "adopted", Reason: "It is small."}},
		}},
	}
}

// largeStage returns the stage of a design whose GetStage reply is over a megabyte: 150 steps, the research ones with
// 20 kB reports and the passes with a dozen findings or words each, three of them still running; 40 contracts with
// their counted passes; 240 ledger items, 90 of them open; 40 questions, 25 of them unanswered; and a long log.
func largeStage() *v1.DesignStage {
	stage := &v1.DesignStage{Design: stageTestDesign}
	contracts := make([]*v1.StageContractPasses, 0, 40)
	for i := range 40 {
		contracts = append(contracts, &v1.StageContractPasses{Contract: fmt.Sprintf("tide-contract-%02d", i)})
	}
	for i := range 150 {
		step := &v1.StageStep{
			Step: fmt.Sprintf("step-%03d", i), Kind: "research", Created: int64(1000 + i), Status: "done",
			Subject: fmt.Sprintf("Question %d: %s", i, strings.Repeat("how does the gauge poller back off ", 8)),
			Report:  strings.Repeat("The scout read the poller and found it backs off. ", 400),
			Ended:   int64(1001 + i), Reason: "returned",
		}
		entry := contracts[i%len(contracts)]
		switch {
		case i >= 147:
			step.Kind, step.Subject, step.Status = stageKindDiscovery, entry.GetContract(), "running"
			step.Report, step.Ended, step.Reason = "", 0, ""
		case i%5 == 0:
			step.Kind, step.Subject = stageKindDiscovery, entry.GetContract()
			step.Verdict, step.Counted = "REVISE", true
			step.Steelman = &v1.StageSteelmanReturn{Pass: stageKindDiscovery, Verdict: "REVISE"}
			for finding := range 12 {
				step.Steelman.Findings = append(step.Steelman.Findings, &v1.StageSteelmanFinding{
					Id: fmt.Sprintf("S%d", finding+1), Impact: strings.Repeat("impact ", 60),
					Evidence: strings.Repeat("evidence ", 160), Change: strings.Repeat("change ", 40),
				})
			}
			entry.Discoveries = append(entry.Discoveries, step.GetStep())
		case i%7 == 0:
			step.Kind, step.Subject = stageKindClosure, entry.GetContract()
			step.Verdict, step.Counted = "STILL_OPEN", true
			step.Steelman = &v1.StageSteelmanReturn{Pass: stageKindClosure, Verdict: "STILL_OPEN"}
			for word := range 12 {
				step.Steelman.Ledger = append(step.Steelman.Ledger, &v1.StageSteelmanWord{
					Id: fmt.Sprintf("S%d", word+1), Word: stageWordNotSatisfied, Note: strings.Repeat("note ", 80),
				})
			}
			entry.Closures = append(entry.Closures, step.GetStep())
		}
		stage.Steps = append(stage.Steps, step)
	}
	stage.ContractPasses = contracts
	for i := range 240 {
		item := &v1.StageLedgerItem{
			Id: fmt.Sprintf(
				"S%d",
				i+1,
			),
			Contract:    contracts[i%len(contracts)].GetContract(),
			Origin:      stageKindDiscovery,
			Impact:      strings.Repeat("the poller drops a reading ", 20),
			Evidence:    strings.Repeat("evidence ", 160),
			Change:      strings.Repeat("change ", 40),
			Disposition: "adopted",
		}
		if i < 90 {
			item.Disposition = stageDispositionOpen
		}
		stage.Ledger = append(stage.Ledger, item)
	}
	for i := range 40 {
		question := &v1.StageQuestion{
			Id: int64(i + 1), Contract: contracts[i%len(contracts)].GetContract(),
			Text: strings.Repeat("should the poller keep its reading ", 12), Options: []string{"Keep", "Drop"},
		}
		if i >= 25 {
			question.Answer, question.Answered = "Keep", int64(2000+i)
		}
		stage.Questions = append(stage.Questions, question)
	}
	for i := range 300 {
		stage.Log = append(stage.Log, &v1.StageLogLine{
			Seq: int64(i + 1), What: "answered", Words: strings.Repeat("the owner's words ", 20),
		})
	}
	return stage
}

// TestDesignStageSummaryOfALargeDesignIsSmall checks that design_stage with no part answers a design whose stage is
// over a megabyte with a summary of at most stageSummaryBytesCap bytes, which names the running steps first, counts
// what each list leaves out with the read that lists it, and ends with the parts and the hint. It also checks that the
// default page of every list part and of the largest step, report and item stays small.
func TestDesignStageSummaryOfALargeDesignIsSmall(t *testing.T) {
	t.Parallel()
	stage := largeStage()
	whole, err := protojson.Marshal(&v1.GetStageResponse{Stage: stage})
	if err != nil {
		t.Fatalf("marshal the stage: %v", err)
	}
	if len(whole) < 1_000_000 {
		t.Fatalf("the large stage is %d bytes, want over a megabyte", len(whole))
	}
	p, _ := stagePeer(t, stage)

	summary := readStage(t, p, `{"design":"`+stageTestDesign+`"}`)
	if len(summary) > stageSummaryBytesCap {
		t.Fatalf("summary is %d bytes of a %d-byte stage, want at most %d:\n%s",
			len(summary), len(whole), stageSummaryBytesCap, summary)
	}
	t.Logf("summary is %d bytes of a %d-byte stage", len(summary), len(whole))
	lines := strings.Split(summary, "\n")
	wantHead := []string{
		"design " + stageTestDesign,
		"ledger frozen: no",
		"steps: 150 (closure 16, discovery 33, research 101), running 3",
		"  step-149 discovery running: tide-contract-29",
		"  step-148 discovery running: tide-contract-28",
		"  step-147 discovery running: tide-contract-27",
	}
	if got := lines[:len(wantHead)]; !slices.Equal(got, wantHead) {
		t.Fatalf("summary starts\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantHead, "\n"))
	}
	if !strings.HasPrefix(lines[len(wantHead)], "  step-146 research done report 20000 bytes: Question 146: ") {
		t.Errorf("the newest ended step's line = %q, want step-146 with its report's size", lines[len(wantHead)])
	}
	for _, want := range []string{
		"contracts: 40",
		"open items: 90 of 240",
		"unanswered questions: 25 of 40",
		"parts:",
		fmt.Sprintf("  passes: %d items, ", len(stagePassItems(stage))),
		"  ledger: 240 items, ",
		"  log: 300 items, ",
		"  choice: 0 items, 0 bytes",
	} {
		if !slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, want) }) {
			t.Errorf("summary has no line starting %q:\n%s", want, summary)
		}
	}
	for _, rest := range []string{
		"part steps lists every step",
		"part passes lists every counted pass",
		"part ledger with open lists them",
		"part questions with open lists them",
	} {
		if !slices.ContainsFunc(lines, func(line string) bool {
			return strings.HasPrefix(line, "  and ") && strings.HasSuffix(line, " more: "+rest)
		}) {
			t.Errorf("summary has no line counting what %q lists:\n%s", rest, summary)
		}
	}
	if last := lines[len(lines)-1]; last != stageSummaryHint {
		t.Errorf("summary's last line = %q, want the hint", last)
	}

	// A list part's default page is 50 lines, each an id, a few fields and at most itemTextCap runes of text.
	for _, part := range []string{
		stagePartSteps, stagePartPasses, stagePartLedger, stagePartQuestions, stagePartApproaches, stagePartLog,
		stagePartDelegations,
	} {
		if page := readStage(t, p, stagePart(part, "")); len(page) > 16_000 {
			t.Errorf("part %s is %d bytes by default, want at most 16000", part, len(page))
		}
	}
	// A one-item part's default page is at most textLimitDefault runes and the line that names the next offset.
	for _, args := range []string{
		stagePart(stagePartStep, `"step":"step-145"`),
		stagePart(stagePartReport, `"step":"step-146"`),
		stagePart(stagePartItem, `"item":"S7"`),
	} {
		if page := readStage(t, p, args); utf8.RuneCountInString(page) > textLimitDefault+100 {
			t.Errorf("design_stage %s is %d runes by default, want at most %d and the cut line",
				args, utf8.RuneCountInString(page), textLimitDefault)
		}
	}
}

// TestDesignStageSummaryListsWhatIsLiveAndOpen checks the whole summary of a small stage: the steps with the running
// one first and then the newest, each with its verdict, whether it counted and its report's size; each contract's
// counted passes; the open item and the unanswered question, each as its id and one cut line; each part's items and
// bytes; and the hint.
func TestDesignStageSummaryListsWhatIsLiveAndOpen(t *testing.T) {
	t.Parallel()
	stage := smallStage()
	p, fake := stagePeer(t, stage)

	bytesOf := func(count int, err error) int {
		t.Helper()
		if err != nil {
			t.Fatalf("compactBytes: %v", err)
		}
		return count
	}
	choice, err := choiceText(stage.GetChoice())
	if err != nil {
		t.Fatalf("choiceText: %v", err)
	}
	passes := strings.Join(stagePassItems(stage), "\n")
	checkPage(t, readStage(t, p, `{"design":"`+stageTestDesign+`"}`),
		"design "+stageTestDesign,
		"ledger frozen: no",
		"steps: 6 (closure 1, discovery 3, reproduce 1, research 1), running 1",
		"  step-running discovery running: tide-alerts",
		"  step-closure closure done STILL_OPEN counted report 24 bytes: tide-core",
		"  step-blocked discovery blocked BLOCKED uncounted report 21 bytes: tide-alerts",
		"  step-discovery discovery done REVISE counted report 20 bytes: tide-core",
		"  step-reproduce reproduce failed: go test ./tables -run Stale",
		fmt.Sprintf("  step-research research done report %d bytes: How is a table published?",
			len(stageResearchReport())),
		"contracts: 2",
		"  tide-core: discoveries 1 (newest step-discovery REVISE, findings 2); "+
			"closures 1 (newest step-closure STILL_OPEN, words 2, not satisfied 1, concerns 1)",
		"  tide-alerts: discoveries 0; closures 0",
		"open items: 1 of 3",
		"  S2 open discovery R2: "+strings.Repeat("i", itemTextCap)+"…",
		"unanswered questions: 1 of 3",
		"  Q2 unanswered tide-alerts for S2: Two days or three?",
		"parts:",
		fmt.Sprintf("  steps: 6 items, %d bytes", bytesOf(compactBytes(stage.GetSteps()))),
		fmt.Sprintf("  passes: 3 items, %d bytes", len(passes)),
		fmt.Sprintf("  ledger: 3 items, %d bytes", bytesOf(compactBytes(stage.GetLedger()))),
		fmt.Sprintf("  questions: 3 items, %d bytes", bytesOf(compactBytes(stage.GetQuestions()))),
		fmt.Sprintf("  approaches: 2 items, %d bytes", bytesOf(compactBytes(stage.GetApproaches()))),
		fmt.Sprintf("  log: 2 items, %d bytes", bytesOf(compactBytes(stage.GetLog()))),
		fmt.Sprintf("  delegations: 1 items, %d bytes", bytesOf(compactBytes(stage.GetDelegations()))),
		fmt.Sprintf("  choice: 1 items, %d bytes", len(choice)),
		stageSummaryHint,
	)
	if got := fake.calls(); got != 1 {
		t.Errorf("design_stage made %d GetStage calls, want 1", got)
	}
}

// TestDesignStageSummaryOfAStageWithNothing checks that a design with no steps, contracts, items or questions reads
// as its counts, each 0, with no list lines.
func TestDesignStageSummaryOfAStageWithNothing(t *testing.T) {
	t.Parallel()
	p, _ := stagePeer(t, &v1.DesignStage{Design: stageTestDesign, Frozen: true})

	checkPage(t, readStage(t, p, `{"design":"`+stageTestDesign+`"}`),
		"design "+stageTestDesign,
		"ledger frozen: yes",
		"steps: 0",
		"contracts: 0",
		"open items: 0 of 0",
		"unanswered questions: 0 of 0",
		"parts:",
		"  steps: 0 items, 0 bytes",
		"  passes: 0 items, 0 bytes",
		"  ledger: 0 items, 0 bytes",
		"  questions: 0 items, 0 bytes",
		"  approaches: 0 items, 0 bytes",
		"  log: 0 items, 0 bytes",
		"  delegations: 0 items, 0 bytes",
		"  choice: 0 items, 0 bytes",
		stageSummaryHint,
	)
}

// TestDesignStageListPartsGiveOneLinePerItem checks each list part of a small stage, and what open narrows steps,
// ledger and questions to: one line per item, with its id, its fields and the first line of its text.
func TestDesignStageListPartsGiveOneLinePerItem(t *testing.T) {
	t.Parallel()
	p, _ := stagePeer(t, smallStage())
	research := fmt.Sprintf("step-research research done report %d bytes: How is a table published?",
		len(stageResearchReport()))
	openItem := "S2 open discovery R2: " + strings.Repeat("i", itemTextCap) + "…"

	for _, part := range []struct {
		name, args string
		want       []string
	}{
		{
			name: "steps", args: stagePart(stagePartSteps, ""),
			want: []string{
				"steps: 6 of 6 from offset 0",
				research,
				"step-reproduce reproduce failed: go test ./tables -run Stale",
				"step-discovery discovery done REVISE counted report 20 bytes: tide-core",
				"step-blocked discovery blocked BLOCKED uncounted report 21 bytes: tide-alerts",
				"step-closure closure done STILL_OPEN counted report 24 bytes: tide-core",
				"step-running discovery running: tide-alerts",
			},
		},
		{
			name: "running steps", args: stagePart(stagePartSteps, `"open":true`),
			want: []string{
				"running steps: 1 of 1 from offset 0",
				"step-running discovery running: tide-alerts",
			},
		},
		{
			name: "passes", args: stagePart(stagePartPasses, ""),
			want: []string{
				"passes: 3 of 3 from offset 0",
				"tide-core step-discovery discovery REVISE: findings 2",
				"tide-core step-closure closure STILL_OPEN: words 2, not satisfied 1, concerns 1",
				"tide-alerts: no counted pass",
			},
		},
		{
			name: "ledger", args: stagePart(stagePartLedger, ""),
			want: []string{
				"ledger: 3 of 3 from offset 0",
				"S1 adopted discovery tide-core satisfied: The poller drops a reading.",
				openItem,
				"C1 accepted_as_risk closure accepted open: The retry has no bound.",
			},
		},
		{
			name: "open items", args: stagePart(stagePartLedger, `"open":true`),
			want: []string{"open items: 1 of 1 from offset 0", openItem},
		},
		{
			name: "questions", args: stagePart(stagePartQuestions, ""),
			want: []string{
				"questions: 3 of 3 from offset 0",
				"Q1 answered tide-core: Keep the poller?",
				"Q2 unanswered tide-alerts for S2: Two days or three?",
				"Q3 closed_by_accept: Drop the queue?",
			},
		},
		{
			name: "unanswered questions", args: stagePart(stagePartQuestions, `"open":true`),
			want: []string{
				"unanswered questions: 1 of 1 from offset 0",
				"Q2 unanswered tide-alerts for S2: Two days or three?",
			},
		},
		{
			name: "approaches", args: stagePart(stagePartApproaches, ""),
			want: []string{
				"approaches: 2 of 2 from offset 0",
				"1: Poll the gauge",
				"2 recommended chosen: Queue the readings",
			},
		},
		{
			name: "log", args: stagePart(stagePartLog, ""),
			want: []string{
				"log: 2 of 2 from offset 0",
				"1 asked Q1: Keep the poller?",
				"2 answered Q1,tide-core: Keep",
			},
		},
		{
			name: "delegations", args: stagePart(stagePartDelegations, ""),
			want: []string{
				"delegations: 1 of 1 from offset 0",
				"1 disposition,answer decisions 1: Decide the small ones.",
			},
		},
	} {
		got := readStage(t, p, part.args)
		if !slices.Equal(strings.Split(got, "\n"), part.want) {
			t.Errorf("%s: design_stage %s =\n%s\nwant\n%s", part.name, part.args, got, strings.Join(part.want, "\n"))
		}
	}
}

// TestDesignStagePagesAListPart checks that offset and limit page a list part by items, that a page with items left
// names the offset that continues, and that open's list is paged as the whole list is.
func TestDesignStagePagesAListPart(t *testing.T) {
	t.Parallel()
	p, _ := stagePeer(t, largeStage())

	page := strings.Split(readStage(t, p, stagePart(stagePartLedger, "")), "\n")
	if len(page) != listLimitDefault+2 || page[0] != "ledger: 50 of 240 from offset 0" ||
		page[len(page)-1] != "offset 50 continues" {
		t.Fatalf("part ledger's default page has %d lines, first %q and last %q, want 50 items and offset 50",
			len(page), page[0], page[len(page)-1])
	}
	page = strings.Split(readStage(t, p, stagePart(stagePartLedger, `"offset":238,"limit":5`)), "\n")
	if len(page) != 3 || page[0] != "ledger: 2 of 240 from offset 238" ||
		!strings.HasPrefix(page[1], "S239 adopted ") || !strings.HasPrefix(page[2], "S240 adopted ") {
		t.Fatalf("part ledger from 238 =\n%s\nwant its last two items", strings.Join(page, "\n"))
	}
	page = strings.Split(readStage(t, p, stagePart(stagePartLedger, `"open":true,"offset":88,"limit":1`)), "\n")
	if len(page) != 3 || page[0] != "open items: 1 of 90 from offset 88" ||
		!strings.HasPrefix(page[1], "S89 open ") || page[2] != "offset 89 continues" {
		t.Fatalf(
			"part ledger with open from 88 =\n%s\nwant S89 and the offset that continues",
			strings.Join(page, "\n"),
		)
	}
	checkPage(t, readStage(t, p, stagePart(stagePartSteps, `"open":true`)),
		"running steps: 3 of 3 from offset 0",
		"step-147 discovery running: tide-contract-27",
		"step-148 discovery running: tide-contract-28",
		"step-149 discovery running: tide-contract-29",
	)
}

// TestDesignStageReadsOneStepsRecord checks that part step returns a step's record as protobuf JSON without its
// report, and that a steelman pass's record holds its typed return whole.
func TestDesignStageReadsOneStepsRecord(t *testing.T) {
	t.Parallel()
	stage := smallStage()
	p, _ := stagePeer(t, stage)

	for _, step := range stage.GetSteps() {
		want, ok := proto.Clone(step).(*v1.StageStep)
		if !ok {
			t.Fatalf("clone of step %s is not a StageStep", step.GetStep())
		}
		want.Report = ""
		var got v1.StageStep
		unmarshalResult(t, readStage(t, p, stagePart(stagePartStep, `"step":"`+step.GetStep()+`"`)), &got)
		if !proto.Equal(&got, want) {
			t.Errorf("part step %s = %s, want %s", step.GetStep(), marshalProto(t, &got), marshalProto(t, want))
		}
	}

	var pass v1.StageStep
	unmarshalResult(t, readStage(t, p, stagePart(stagePartStep, `"step":"`+stageDiscoveryStep+`"`)), &pass)
	if findings := pass.GetSteelman().
		GetFindings(); len(findings) != 2 ||
		findings[1].GetImpact() != stageLongImpact() {
		t.Errorf("part step of the discovery pass holds findings %v, want both whole", findings)
	}
}

// TestDesignStageReadsAStepsReportPaged checks that part report returns a step's report as its raw text, that offset
// and limit page it by runes with a last line naming the offset that continues, that the pages join to the whole
// report, and that a step with no report reads as none.
func TestDesignStageReadsAStepsReportPaged(t *testing.T) {
	t.Parallel()
	p, _ := stagePeer(t, smallStage())
	report := stageResearchReport()
	step := `"step":"` + stageResearchStep + `"`

	if got := readStage(t, p, stagePart(stagePartReport, step)); got != report {
		t.Fatalf("part report = %q, want the report whole", got)
	}
	total := utf8.RuneCountInString(report)
	first := readStage(t, p, stagePart(stagePartReport, step+`,"limit":100`))
	wantFirst := report[:100] + fmt.Sprintf("\n… cut at rune 100 of %d; offset 100 continues", total)
	if first != wantFirst {
		t.Fatalf("part report with limit 100 = %q, want %q", first, wantFirst)
	}
	if rest := readStage(t, p, stagePart(stagePartReport, step+`,"offset":100`)); report[:100]+rest != report {
		t.Fatalf("part report from offset 100 = %q, want the rest of the report", rest)
	}
	if got := readStage(t, p, stagePart(stagePartReport, `"step":"`+stageReproduceStep+`"`)); got != "report: none" {
		t.Fatalf("part report of a step with no report = %q, want report: none", got)
	}
}

// TestDesignStageReadsOneItemWhole checks that item, question, approach, line, delegation and choice each return their
// one record whole as protobuf JSON, with the text a list line cuts, and that an item's read is paged by runes.
func TestDesignStageReadsOneItemWhole(t *testing.T) {
	t.Parallel()
	stage := smallStage()
	p, _ := stagePeer(t, stage)

	var item v1.StageLedgerItem
	unmarshalResult(t, readStage(t, p, stagePart(stagePartItem, `"item":"S2"`)), &item)
	if !proto.Equal(&item, stage.GetLedger()[1]) {
		t.Errorf("part item S2 = %s, want %s", marshalProto(t, &item), marshalProto(t, stage.GetLedger()[1]))
	}
	var question v1.StageQuestion
	unmarshalResult(t, readStage(t, p, stagePart(stagePartQuestion, `"question":2`)), &question)
	if !proto.Equal(&question, stage.GetQuestions()[1]) {
		t.Errorf("part question 2 = %s, want %s", marshalProto(t, &question), marshalProto(t, stage.GetQuestions()[1]))
	}
	var approach v1.StageApproach
	unmarshalResult(t, readStage(t, p, stagePart(stagePartApproach, `"seq":2`)), &approach)
	if !proto.Equal(&approach, stage.GetApproaches()[1]) {
		t.Errorf("part approach 2 = %s, want %s", marshalProto(t, &approach), marshalProto(t, stage.GetApproaches()[1]))
	}
	var line v1.StageLogLine
	unmarshalResult(t, readStage(t, p, stagePart(stagePartLine, `"seq":2`)), &line)
	if !proto.Equal(&line, stage.GetLog()[1]) {
		t.Errorf("part line 2 = %s, want %s", marshalProto(t, &line), marshalProto(t, stage.GetLog()[1]))
	}
	var delegation v1.StageDelegation
	unmarshalResult(t, readStage(t, p, stagePart(stagePartDelegation, `"seq":1`)), &delegation)
	if !proto.Equal(&delegation, stage.GetDelegations()[0]) {
		t.Errorf("part delegation 1 = %s, want %s",
			marshalProto(t, &delegation), marshalProto(t, stage.GetDelegations()[0]))
	}
	var choice v1.StageChoice
	unmarshalResult(t, readStage(t, p, stagePart(stagePartChoice, "")), &choice)
	if !proto.Equal(&choice, stage.GetChoice()) {
		t.Errorf("part choice = %s, want %s", marshalProto(t, &choice), marshalProto(t, stage.GetChoice()))
	}

	whole := readStage(t, p, stagePart(stagePartItem, `"item":"S2"`))
	first := readStage(t, p, stagePart(stagePartItem, `"item":"S2","limit":200`))
	cut := fmt.Sprintf("\n… cut at rune 200 of %d; offset 200 continues", utf8.RuneCountInString(whole))
	if !strings.HasSuffix(first, cut) {
		t.Fatalf("part item with limit 200 = %q, want it to end %q", first, cut)
	}
	rest := readStage(t, p, stagePart(stagePartItem, `"item":"S2","offset":200`))
	if strings.TrimSuffix(first, cut)+rest != whole {
		t.Fatalf("part item's pages do not join to the item whole: %q then %q", first, rest)
	}
}

// TestDesignStageChoiceOfADesignWithNone checks that part choice of a design with no chosen approach reads as none.
func TestDesignStageChoiceOfADesignWithNone(t *testing.T) {
	t.Parallel()
	p, _ := stagePeer(t, &v1.DesignStage{Design: stageTestDesign})

	if got := readStage(t, p, stagePart(stagePartChoice, "")); got != "choice: none" {
		t.Fatalf("part choice = %q, want choice: none", got)
	}
}

// TestDesignStageRefusesArgumentsBeforeItReads checks each refusal of design_stage's arguments, and that a refused
// call reads no stage.
func TestDesignStageRefusesArgumentsBeforeItReads(t *testing.T) {
	t.Parallel()
	p, fake := stagePeer(t, smallStage())

	for _, refusal := range []struct {
		name, args, want string
	}{
		{name: "no design", args: `{"design":""}`, want: "design is required"},
		{
			name: "unknown part", args: stagePart("reports", ""),
			want: `part: unknown part "reports", want one of ` + stagePartNames,
		},
		{name: "unknown key", args: `{"design":"` + stageTestDesign + `","pass":"x"}`, want: `unknown field "pass"`},
		{
			name: "step with no part", args: `{"design":"` + stageTestDesign + `","step":"step-research"}`,
			want: "step needs part step or report",
		},
		{
			name: "step with part steps", args: stagePart(stagePartSteps, `"step":"step-research"`),
			want: "step needs part step or report, not part steps",
		},
		{
			name: "item with part ledger", args: stagePart(stagePartLedger, `"item":"S1"`),
			want: "item needs part item, not part ledger",
		},
		{
			name: "question with part questions", args: stagePart(stagePartQuestions, `"question":1`),
			want: "question needs part question, not part questions",
		},
		{
			name: "seq with part log", args: stagePart(stagePartLog, `"seq":1`),
			want: "seq needs part approach, line or delegation, not part log",
		},
		{
			name: "open with part passes", args: stagePart(stagePartPasses, `"open":true`),
			want: "open needs part steps, ledger or questions, not part passes",
		},
		{
			name: "open with no part", args: `{"design":"` + stageTestDesign + `","open":true}`,
			want: "open needs part steps, ledger or questions",
		},
		{
			name: "part step with no step", args: stagePart(stagePartStep, ""),
			want: "part step needs step, a step's id as part steps lists it",
		},
		{
			name: "part report with no step", args: stagePart(stagePartReport, ""),
			want: "part report needs step, a step's id as part steps lists it",
		},
		{name: "part item with no item", args: stagePart(stagePartItem, ""), want: "part item needs item, such as S2"},
		{
			name: "part question with no question", args: stagePart(stagePartQuestion, ""),
			want: "part question needs question, such as 3",
		},
		{name: "part line with no seq", args: stagePart(stagePartLine, ""), want: "part line needs seq, such as 2"},
		{
			name: "negative question", args: stagePart(stagePartQuestion, `"question":-1`),
			want: "question -1 is not a positive integer",
		},
		{
			name: "negative seq", args: stagePart(stagePartApproach, `"seq":-2`),
			want: "seq -2 is not a positive integer",
		},
		{name: "offset with no part", args: `{"design":"` + stageTestDesign + `","offset":1}`, want: "offset needs a part"},
		{name: "limit with no part", args: `{"design":"` + stageTestDesign + `","limit":1}`, want: "limit needs a part"},
		{
			name: "negative offset", args: stagePart(stagePartSteps, `"offset":-1`),
			want: "offset must not be negative",
		},
		{name: "negative limit", args: stagePart(stagePartSteps, `"limit":-1`), want: "limit must not be negative"},
	} {
		outcome := p.tool("design_stage", refusal.args)
		if !outcome.isError || !strings.Contains(outcome.text, refusal.want) {
			t.Errorf("%s: design_stage %s = %q (error %v), want a tool error holding %q",
				refusal.name, refusal.args, outcome.text, outcome.isError, refusal.want)
		}
	}
	if got := fake.calls(); got != 0 {
		t.Errorf("refused calls made %d GetStage calls, want none", got)
	}
}

// TestDesignStageNamesAnItemTheStageLacks checks that a one-item part whose item the stage does not hold is a tool
// error that names the item and the design, read after the stage is.
func TestDesignStageNamesAnItemTheStageLacks(t *testing.T) {
	t.Parallel()
	p, fake := stagePeer(t, smallStage())

	lacking := []struct {
		args, want string
	}{
		{stagePart(stagePartStep, `"step":"step-none"`), "step: no step step-none in design " + stageTestDesign},
		{stagePart(stagePartReport, `"step":"step-none"`), "step: no step step-none in design " + stageTestDesign},
		{stagePart(stagePartItem, `"item":"S9"`), "item: no ledger item S9 in design " + stageTestDesign},
		{stagePart(stagePartQuestion, `"question":9`), "question: no question 9 in design " + stageTestDesign},
		{stagePart(stagePartApproach, `"seq":9`), "seq: no approach 9 in design " + stageTestDesign},
		{stagePart(stagePartLine, `"seq":9`), "seq: no log line 9 in design " + stageTestDesign},
		{stagePart(stagePartDelegation, `"seq":9`), "seq: no delegation 9 in design " + stageTestDesign},
	}
	for _, lack := range lacking {
		outcome := p.tool("design_stage", lack.args)
		if !outcome.isError || outcome.text != lack.want {
			t.Errorf("design_stage %s = %q (error %v), want the tool error %q",
				lack.args, outcome.text, outcome.isError, lack.want)
		}
	}
	if got := fake.calls(); got != len(lacking) {
		t.Errorf("the calls made %d GetStage calls, want %d", got, len(lacking))
	}
}

// TestDesignStageAnswersADaemonRefusalAndNoConnection checks that a GetStage refusal is a tool error with the Connect
// error's text, and that design_stage with no Stage client answers that the stage tools have no connection.
func TestDesignStageAnswersADaemonRefusalAndNoConnection(t *testing.T) {
	t.Parallel()
	p, _ := stagePeer(t, nil)
	outcome := p.tool("design_stage", `{"design":"tide-none"}`)
	if !outcome.isError || outcome.text != "not_found: design: no design tide-none" {
		t.Errorf("design_stage of no design = %q (error %v), want the not_found refusal", outcome.text, outcome.isError)
	}

	unconnected := newPeerWithEvidence(t, nil, nil, nil)
	outcome = unconnected.tool("design_stage", `{"design":"`+stageTestDesign+`"}`)
	if !outcome.isError || outcome.text != stageUnavailableText {
		t.Errorf("design_stage with no Stage client = %q (error %v), want %q",
			outcome.text, outcome.isError, stageUnavailableText)
	}
}

// TestDesignStageSchemaNamesItsParts checks that design_stage's input schema lists design, part, step, item,
// question, seq, open, offset and limit, and requires design alone.
func TestDesignStageSchemaNamesItsParts(t *testing.T) {
	t.Parallel()
	tools, err := stageTools(nil)
	if err != nil {
		t.Fatalf("stageTools: %v", err)
	}
	i := slices.IndexFunc(tools, func(tool Tool) bool { return tool.Name == "design_stage" })
	if i < 0 {
		t.Fatal("stage tools hold no design_stage")
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(tools[i].InputSchema, &schema); err != nil {
		t.Fatalf("decode design_stage's schema: %v", err)
	}
	want := []string{"design", "item", "limit", "offset", "open", "part", "question", "seq", "step"}
	got := make([]string, 0, len(schema.Properties))
	for key := range schema.Properties {
		got = append(got, key)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("design_stage's schema names %v, want %v", got, want)
	}
	if !slices.Equal(schema.Required, []string{"design"}) {
		t.Errorf("design_stage's schema requires %v, want design alone", schema.Required)
	}
}
