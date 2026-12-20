package stepmcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/contracttext"
)

// stagePassage is one passage of the contract stage's rules, with the phrases that show the passage is stated.
type stagePassage struct {
	name    string
	phrases []string
}

// listedToolNames returns the names tools/list lists on p. It fails the test when the reply is an error.
func listedToolNames(t *testing.T, p *peer) []string {
	t.Helper()
	reply := p.call("tools/list", map[string]any{})
	if reply.Error != nil {
		t.Fatalf("tools/list: JSON-RPC error %d: %s", reply.Error.Code, reply.Error.Message)
	}
	var listed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(reply.Result, &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	names := make([]string, 0, len(listed.Tools))
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	return names
}

// TestStageGuideInstructionsNameTheStageAndItsTools checks that the initialize reply's instructions name the contract
// stage and each of its eleven tools, and that tools/list lists each of those tools.
func TestStageGuideInstructionsNameTheStageAndItsTools(t *testing.T) {
	t.Parallel()
	server, err := NewServer(nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	p, _ := servePipes(t, server)

	// stageToolNames are the contract stage's eleven tools: the ones the instructions name, each of which tools/list lists.
	stageToolNames := []string{
		"design_guide", "design_research", "design_reproduce", "design_stage", "design_ask", "design_answer",
		"design_steelman", "design_dispose", "contract_draft", "plan_get", "plan_decide",
	}

	reply := p.call("initialize", map[string]any{
		"protocolVersion": "2025-11-25",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "test", "version": "1"},
	})
	if reply.Error != nil {
		t.Fatalf("initialize: JSON-RPC error %d: %s", reply.Error.Code, reply.Error.Message)
	}
	var result struct {
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(reply.Result, &result); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	p.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})

	if !strings.Contains(result.Instructions, "contract stage") {
		t.Errorf("instructions do not name the contract stage")
	}
	listed := listedToolNames(t, p)
	for _, name := range stageToolNames {
		if !strings.Contains(result.Instructions, name) {
			t.Errorf("instructions do not name %s", name)
		}
		if !slices.Contains(listed, name) {
			t.Errorf("tools/list does not list %s", name)
		}
	}
}

// TestStageGuideDesignGuideStatesTheRules checks that design_guide's text states the research, the stage's reads by
// part with the owner's words on small context, the questions with their recommendations, the steelman's passes and
// their refusal, how to choose outcomes and build tasks in parallel within a contract,
// that an edge is only for behavior the later contract needs, the check of a draft against the principles its repository
// states, the approach, choice, delegation
// and row tools, the working conversation and Continue, the accept refusals with the tools that settle them, the
// dispositions, accepting past what is open and the contract's sections in their order, and that it says the engine
// writes the Quality Bar and shows the bar's text verbatim.
func TestStageGuideDesignGuideStatesTheRules(t *testing.T) {
	t.Parallel()
	server, err := NewServer(nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	p, _ := servePipes(t, server)
	initialize(p)

	outcome := p.tool("design_guide", "{}")
	if outcome.isError {
		t.Fatalf("design_guide: tool error %q", outcome.text)
	}
	guide := outcome.text
	for _, obsolete := range []string{"design_order", "contract_accept", "change_create", "contracts run as epics", "plan_decide begin"} {
		if strings.Contains(guide, obsolete) {
			t.Errorf("design_guide still directs the session to %q", obsolete)
		}
	}

	for _, passage := range []stagePassage{
		{name: "research", phrases: []string{
			"design_research asks one question",
			"design_reproduce runs a command",
			"design_stage reads a design's stage, by part",
		}},
		{name: "the stage by part", phrases: []string{
			`"Keeping prompts and context sizes small, with querying tools if the model wants to dig in further"`,
			"With no part it gives a one-screen summary",
			"open narrows steps to the running steps, ledger to the open items and questions to the unanswered questions",
			"part report with step reads one step's report as text",
			"part step with step reads the step's record, and for a steelman pass its whole return",
			"part item with item reads one ledger item whole",
			"ends with a line that names the offset that continues it",
		}},
		{name: "questions with recommendations", phrases: []string{
			"design_ask stores a question",
			"a recommendation that is one of the options",
			"owner_serve",
			"owner_conversation",
			"conversation: the conversation decides for the owner",
			"the maker gives its reason and the delegation it rests on when there is one",
			"accept: true answers with the question's recommendation",
		}},
		{name: "steelman passes", phrases: []string{
			"design_steelman runs one steelman pass",
			"design_steelman runs one steelman pass on one contract or draft of a design, named by contract",
			"Discovery and closure are decided per contract",
			"Passes have no budget: each call runs a pass",
			"With no counted discovery, or with fresh, the pass is the discovery pass",
			"with its open decisions; then its decisions already answered, each with its answer and who gave it",
			"The delta is required: what the revision changed since the last pass",
			"A BLOCKED return, or a step that ends with no return, does not count",
			"A closure freezes the items that joined before it",
			"A closure's frozen ledger holds the items that name its contract or none, and freezes only those",
			"Ids do not change once their pass returns",
			"No pass starts while another pass of the same contract is still running; design_stage shows it",
		}},
		{name: "steelman without a pass", phrases: []string{
			"design_dispose settles each open item as revised_after_closure or accepted_as_risk",
			"names every repository the design's contracts and drafts are based in",
		}},
		{name: "Director delivery decisions", phrases: []string{
			"one Design, one agreement", "one Plan", "plan_get", "plan_decide", "ownerBody", "pendingSeq",
			"plan set to acceptedPlan and no version", `{"id":"repo/ui"}`,
			"2026-12-12", "meaningfully changed or threatened", "wildly out of scope", "cumulative",
			"exact claim", "judge", "snapshot", "holds", "fails", "undetermined",
		}},
		{name: "contract boundaries and task parallelism", phrases: []string{
			"one coherent, independently deliverable and verifiable outcome of any size",
			"Keep the owner's summary short and picture-first",
			"Challenge gratuitous fragmentation",
			"On the first Plan and every replan",
			"evidence needed before use",
			"afterRelease defers the check",
			"No line, task or file count decides the boundary",
			"Internal parallelism is not a reason to split a contract",
			"shared interfaces and structures first, then tasks in parallel except for actual dependencies",
			"identify the interfaces the Changes share",
			"after edges {change, reason}",
		}},
		{name: "edges only for needed behavior", phrases: []string{
			"wait only on behavior the later Change actually needs",
			"No waits for convenience, file overlap, merge conflicts or real data",
			"Independent Changes start together",
			"Remove a needless edge by replacing the Plan",
			"a wait without a behavioral reason is a finding",
		}},
		{name: "draft and execution boundaries", phrases: []string{
			"Propose the agreement, then save the Plan before asking the owner to begin",
			"A draft never starts work",
			"a held Change waits for its predecessors to ship",
			"The Director or Orchestrator changes an unshipped Requirement's proof with plan_decide revise",
			"Keep shipped history; give corrective work a fresh id",
		}},
		{name: "the repository's stated principles", phrases: []string{
			"Before you propose a contract, read the principles its repository states for itself: its CLAUDE.md, " +
				"AGENTS.md or CONTRIBUTING.md, whichever states what every change to the repository is judged against",
			"Check the draft against each one",
			"change the draft, or put the departure to the owner as a decision of the contract, a D row",
			"A steelman pass reads the contract's decisions, open and answered, each answered one with its answer " +
				"and who gave it",
			"a departure with no decision recorded for it is a finding",
		}},
		{name: "approaches and choices", phrases: []string{
			"design_approach stores an approach",
			"design_choose stores the approach the owner chose",
			"design_delegate stores the owner's delegation",
			"A later decision with maker conversation gives the delegation it rests on when there is one",
		}},
		{name: "rows", phrases: []string{
			"contract_row writes one row of a contract",
			"the row is written into the draft",
			"go into its working copy",
			"contract_keep keeps an addition",
			"contract_strike strikes an addition",
			"contract_propose_working proposes what the rows built",
		}},
		{name: "working conversation and Continue", phrases: []string{
			"A design has one working conversation at a time",
			"Continue starts that session",
			"makes the new session the working conversation",
			"the session it replaced is refused",
		}},
		{name: "revise of a contract that is not proposed", phrases: []string{
			"proposed again by contract_reopen",
			"contract_set_aside removes an unstarted proposal from consideration",
			"After Begin, use plan_decide instead of editing the staged contract",
		}},
		{name: "accept refusals", phrases: []string{
			"The refusal lists everything open together, each with the tool that settles it",
			"no counted discovery",
			"no counted discovery pass read it",
			"a pass stored before passes counted per contract counts for every contract it read",
			"design_steelman runs the discovery pass",
			"design_dispose stores its disposition",
			"design_answer answers it",
		}},
		{name: "accepting past what is open", phrases: []string{
			"Only the owner can authorize the exact agreement version and Plan revision",
			"The owner accepts past what is open by naming the ids in accepting",
			"Never supply accepting through plan_decide",
			"ownerWords set to the full delivered owner message",
			"Never repeat an accepted Begin",
			"Only the owner names them",
			"Each named item is recorded accepted_as_risk",
			"A refused accept, for any reason, records nothing",
			"design_stage and the contract's record show what was accepted open",
		}},
		{name: "the Quality Bar", phrases: []string{
			"You do not write it: the engine writes its line into every contract's checks, verbatim",
			"### The line the engine writes into every contract's checks",
		}},
		{name: "dispositions", phrases: []string{
			"- adopted;",
			"- rejected, with a reason;",
			"- deferred, with a boundary the item is deferred to;",
			"- open.",
			"The ledger freezes at closure",
			"- revised_after_closure, with a reason",
			"- accepted_as_risk, with a reason",
		}},
	} {
		for _, phrase := range passage.phrases {
			if !strings.Contains(guide, phrase) {
				t.Errorf("%s: design_guide does not state %q", passage.name, phrase)
			}
		}
	}

	if !strings.Contains(guide, "Quality Bar: "+contracttext.QualityBar) {
		t.Errorf("design_guide does not show the Quality Bar every epic is held to, verbatim")
	}

	// stageGuideSections are the contract's sections in the order contracttext.Render lays them out, each named by its
	// heading in the guide.
	stageGuideSections := []string{
		"The title and its Approved line.",
		"What you asked for.",
		"What could go wrong, and how much we care",
		"Things you did not ask for",
		"What will be true when done",
		"What I'm assuming",
		"What we won't do",
		"How, and why not the other ways",
		"What leaves this machine or can't be undone",
		"Decisions I need from you",
		"Checks the machines run",
	}

	last := -1
	for _, section := range stageGuideSections {
		at := strings.Index(guide, section)
		switch {
		case at < 0:
			t.Errorf("contract sections: design_guide does not name %q", section)
		case at < last:
			t.Errorf("contract sections: %q comes before the section that precedes it", section)
		default:
			last = at
		}
	}
}

// Read the example through the same strict contract file decoder as draft,
// proposal and revision. An invented field would make the guide unusable.
func TestBlueprintGuideExample(t *testing.T) {
	t.Parallel()
	_, example, ok := strings.Cut(stageGuide, "### Blueprint file example")
	if !ok {
		t.Fatal("missing Blueprint JSON example")
	}
	_, example, ok = strings.Cut(example, "```json\n")
	if !ok {
		t.Fatal("missing Blueprint JSON block")
	}
	example, _, ok = strings.Cut(example, "\n```")
	if !ok {
		t.Fatal("unterminated Blueprint example")
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(example), &body); err != nil {
		t.Fatal(err)
	}
	agreement, _, err := readContractFile(writeContractFile(t, body, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(agreement.GetBlueprints()) != 1 {
		t.Fatal("expected one complete Blueprint")
	}
	bp := agreement.GetBlueprints()[0]
	if bp.GetRevision() == 0 || len(bp.GetReferences()) == 0 || len(bp.GetClarifications()) == 0 {
		t.Fatalf("incomplete example: %v", bp)
	}
	var binding, simulated, open, owner bool
	for _, sc := range bp.GetScenarios() {
		if sc.GetOpen() != "" {
			open = len(sc.GetRequirements()) == 0
			continue
		}
		if sc.GetStimulus() == "" || sc.GetExpected() == "" || len(sc.GetRequirements()) == 0 {
			t.Fatalf("incomplete scenario %v", sc)
		}
		binding = true
		simulated = simulated || sc.GetSimulated() != ""
		owner = owner || sc.GetOwnerJudgment()
	}
	if !binding || !open || !simulated || !owner {
		t.Fatalf("missing example scenario: %v", bp)
	}
	for _, phrase := range []string{"illustrative", "ownerBlueprint", "step_start", "pinned commit", "ownerJudgment",
		"blueprint check-package", "blueprint extract", `"part":"reference","key":"meter","reference":0`} {
		if !strings.Contains(stageGuide, phrase) {
			t.Errorf("missing %q from design_guide", phrase)
		}
	}
}
