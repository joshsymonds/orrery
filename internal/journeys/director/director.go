// Package director is the scripted Director of the delivery journey. It works a real session's tools the way a working
// Director does: it records the owner's request as a Design, proposes one agreement for the tiny greeting project,
// saves a one-Change Plan, and after the Change ships judges the combined result from a fresh read of the delivery.
// It never begins the Plan: the owner does. Errors name the step that failed and never repeat a prompt or a reply.
package director

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Prompt is the owner's request that starts the delivery.
const Prompt = "Make the greeting print hello instead of before."
const planAction = "plan"
const judgeAction = "judge"

// The synthetic ids of the Design, its agreement and the one Change of its Plan.
const (
	DesignID   = "greeting-hello"
	ContractID = "greeting-5e11a2b/say-hello"
	ChangeID   = "greeting-5e11a2b/print-hello"
)

// Call runs argv in the Director's session with input on its standard input and returns its standard output.
type Call func(input []byte, argv ...string) ([]byte, error)

const (
	orreryBin = "/bin/orrery"
	// agreementFile is the private session file the agreement is written to for contract_propose.
	agreementFile = "/work/greeting-agreement.json"
	requirement   = "R1"
	title         = "Greeting says hello"
	branch        = "main"
	proofLimit    = 60
	proofJudge    = "verifier"
)

// Propose records the owner's request, made at when, as a Design on host, proposes the agreement for the greeting
// repository at repo and saves its first Plan of one Change.
func Propose(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, specification)
}

// AudiencePrompt asks for the additional behavior the parallel writers implement.
const AudiencePrompt = Prompt + " Also add an audience table with formal (Good day) and brief (Hi) entries."

// ProposeAudiences adds the task interface and its two clients to both scopes.
func ProposeAudiences(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		c.Intent += " The owner also wants formal and brief greetings in an audience table."
		c.Approach += " Define audiences in audience.go, then add formal (Good day) and brief (Hi) entries with formal_test.go and brief_test.go. Run all three tests at integration."
		c.Exclusions = []string{
			"Only edit greeting.go, greeting_test.go, audience.go, formal_test.go and brief_test.go. Preserve TestGreeting.",
		}
		return c
	})
}

func propose(
	ctx context.Context,
	call Call,
	repo, host string,
	when time.Time,
	describe func(string, string) *enginev1.EpicContract,
) error {
	agreement := describe(ContractID, repo)
	if _, err := tool(ctx, call, "design_create", designCreateArgs{
		ID: DesignID, Title: agreement.GetTitle(), Host: host,
		Idea:     agreement.Intent,
		Messages: []string{when.UTC().Format(time.RFC3339)},
	}); err != nil {
		return err
	}
	body, err := protojson.Marshal(agreement)
	if err != nil {
		return fmt.Errorf("director: encode agreement: %w", err)
	}
	if _, err = run(ctx, call, "tee", body, "tee", agreementFile); err != nil {
		return err
	}
	if _, err = tool(ctx, call, "contract_propose", contractProposeArgs{
		ID: ContractID, Path: agreementFile, Design: DesignID,
		Words: agreement.Intent,
	}); err != nil {
		return err
	}
	current, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	proposed, err := plan(repo, host, describe(ChangeID, repo))
	if err != nil {
		return err
	}
	_, err = tool(ctx, call, "plan_decide", planDecideArgs{
		Contract: ContractID, Version: current.version, Plan: current.plan, PendingSeq: current.pendingSeq,
		Action: planAction, Proposed: proposed,
		Reason: agreement.Approach,
	})
	return err
}

// Judge reads the current delivery and, when applicable proof at the delivered revision shows R1 holds and none shows
// it fails, records that the combined result fulfills the agreement. Otherwise it records nothing and returns an error.
func Judge(ctx context.Context, call Call) error {
	current, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	if current.state != store.PhaseVerifying || current.snapshot == "" {
		return errors.New("director: the delivery is not verifying a shipped snapshot")
	}
	if current.requirements != 1 {
		return fmt.Errorf("director: delivery has %d Requirements, want only %s", current.requirements, requirement)
	}
	runs, err := passingRuns(ctx, call)
	if err != nil {
		return err
	}
	_, err = tool(ctx, call, "plan_decide", planDecideArgs{
		Contract: ContractID, Version: current.version, Plan: current.plan, PendingSeq: current.pendingSeq,
		Action: judgeAction, Snapshot: current.snapshot,
		Reason: "The released greeting fulfills the agreement: TestGreeting holds at the delivered revision.",
		Verdicts: []verdict{{
			Requirement: requirement, Verdict: evidence.VerdictHolds, Runs: runs,
			Reason: "TestGreeting passed at the delivered revision in each cited applicable run.",
		}},
	})
	return err
}

// passingRuns reads R1's proof and returns the applicable runs that hold. It refuses when none holds or any applicable
// run fails, whatever an inapplicable run or a participant claimed.
func passingRuns(ctx context.Context, call Call) ([]string, error) {
	text, err := readPart(ctx, call, planGetArgs{Contract: ContractID, Part: "requirement", Key: requirement})
	if err != nil {
		return nil, err
	}
	var part struct {
		Delivery json.RawMessage `json:"delivery"`
	}
	var claim orreryv1.DeliveryRequirement
	if json.Unmarshal([]byte(text), &part) != nil || protojson.Unmarshal(part.Delivery, &claim) != nil ||
		claim.GetId() != requirement {
		return nil, fmt.Errorf("director: plan_get did not return the proof of %s", requirement)
	}
	runs := make([]string, 0, len(claim.GetEvidence()))
	for _, proof := range claim.GetEvidence() {
		if !proof.GetApplicable() {
			continue
		}
		switch proof.GetVerdict() {
		case evidence.VerdictFails:
			return nil, fmt.Errorf("director: applicable proof shows %s fails when delivered", requirement)
		case evidence.VerdictHolds:
			if !slices.Contains(runs, proof.GetRun()) {
				runs = append(runs, proof.GetRun())
			}
		}
	}
	if len(runs) == 0 {
		return nil, fmt.Errorf("director: no applicable proof shows %s holds when delivered", requirement)
	}
	return runs, nil
}

func namedTestCapture(name string) []string {
	return []string{envCommand, "go", "test", "-count=1", "-v", testRunFlag, "^" + name + "$", "."}
}

// greeting is the agreement under id, and the Change's execution specification under its id: the same title,
// claim, proof, gate and release, so the Change proves exactly what was agreed.
func greeting(id, repo string) *enginev1.EpicContract {
	c := &enginev1.EpicContract{
		Id: id, Repository: repo, Title: title, Care: "limited",
		Intent: "The owner asked that the greeting program print hello. main.go prints greeting(), " +
			"which returns before.",
		Requirements: []*enginev1.EpicRequirement{{
			Id: requirement, Text: "Running the program prints hello: greeting() returns hello.",
			Item: &enginev1.EvidenceItem{
				Kind:       string(evidence.KindTest),
				Tests:      []string{greetingTestPath},
				Judge:      proofJudge,
				Capture:    namedTestCapture("TestGreeting"),
				Limit:      proofLimit,
				Conclusion: "TestGreeting passes: greeting returns hello",
			},
		}},
		Approach:   "Change the text greeting() returns in greeting.go from before to hello. " + greetingChecks,
		Exclusions: []string{"Only edit greeting.go and greeting_test.go. Preserve TestGreeting."},
		DoneGates:  []string{greetingGate},
		// Inherit both release steps and the postcondition from the pinned private project.
	}
	return c
}

const greetingTestPath = "greeting_test.go"

const greetingChecks = "main.go already prints " +
	"greeting(), and the existing TestGreeting in greeting_test.go fails until it returns hello. Append an Example of main to the test file." +
	" Capture the failing test before editing and the passing test afterward. Require one independent verifier to inspect the diff, both captures, scope, security, integration, engineering quality and publication risk before shipping. Judge the published result separately."

// The smoke comparison commissions the integrated verifier alone.
func specification(id, repo string) *enginev1.EpicContract {
	c := greeting(id, repo)
	for _, name := range []string{"floor", "conformance", "integration", "security", "release"} {
		c.Reviewers = append(c.Reviewers, &enginev1.EpicReviewer{Name: name, Enabled: new(false)})
	}
	return c
}

// plan is the first Plan: one Change from main to main on host, with its specification, that owns each Requirement the
// specification names.
func plan(repo, host string, change *enginev1.EpicContract) (json.RawMessage, error) {
	spec, err := protojson.Marshal(change)
	if err != nil {
		return nil, fmt.Errorf("director: encode Change specification: %w", err)
	}
	reason := "First safe use: once released, the program prints hello; a revert on main undoes it."
	switch change.Intent {
	case QueryPrompt:
		reason = "First safe use follows a verified indexed lookup against the same history."
	case CLIPrompt, QueuedPrompt:
		reason = "A single CLI fix ships after review and verification of the signed, pinned build on the private destinations."
	}
	owns := make([]string, 0, len(change.GetRequirements()))
	for _, r := range change.GetRequirements() {
		owns = append(owns, r.GetId())
	}
	proposed, err := protojson.Marshal(&orreryv1.DeliveryPlan{
		Reason: "The request is one independently verifiable result, so a single Change ships it.",
		Changes: []*orreryv1.DeliveryChange{{
			Id: ChangeID, Title: change.GetTitle(), Repository: repo, Host: host, Base: branch, Target: branch,
			Owns: owns, Specification: string(spec),
			Reason: reason,
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("director: encode Plan: %w", err)
	}
	return proposed, nil
}

// The arguments of each tool, as its accepted input schema names them.
type (
	designCreateArgs struct {
		ID       string   `json:"id"`
		Title    string   `json:"title"`
		Host     string   `json:"host,omitempty"`
		Idea     string   `json:"idea"`
		Messages []string `json:"messages,omitempty"`
	}
	contractProposeArgs struct {
		ID     string `json:"id"`
		Path   string `json:"path"`
		Words  string `json:"words"`
		Design string `json:"design,omitempty"`
	}
	planGetArgs struct {
		Contract string `json:"contract"`
		Part     string `json:"part,omitempty"`
		Key      string `json:"key,omitempty"`
		Offset   *int   `json:"offset,omitempty"`
	}
	planDecideArgs struct {
		Contract   string          `json:"contract"`
		Version    int64           `json:"version"`
		Plan       int64           `json:"plan"`
		PendingSeq int64           `json:"pendingSeq,omitempty"`
		Action     string          `json:"action"`
		Reason     string          `json:"reason"`
		Proposed   json.RawMessage `json:"proposed,omitempty"`
		Snapshot   string          `json:"snapshot,omitempty"`
		Verdicts   []verdict       `json:"verdicts,omitempty"`
	}
	verdict struct {
		Requirement string   `json:"requirement"`
		Verdict     string   `json:"verdict"`
		Reason      string   `json:"reason"`
		Runs        []string `json:"runs,omitempty"`
	}
)

// summaryLines is how many lines plan_get's summary has.
const summaryLines = 3

// summary holds the keys of plan_get's summary a decision copies and a judgment checks.
type summary struct {
	state, snapshot           string
	version, plan, pendingSeq int64
	requirements              int
}

// readSummary reads the current delivery's summary: two lines of key=value fields, the free-text judgment last, then
// a line that counts the Requirements.
func readSummary(ctx context.Context, call Call) (summary, error) {
	out, err := tool(ctx, call, "plan_get", planGetArgs{Contract: ContractID})
	if err != nil {
		return summary{}, err
	}
	malformed := errors.New("director: plan_get returned no delivery summary")
	lines := strings.SplitN(strings.TrimSpace(string(out)), "\n", summaryLines)
	if len(lines) != summaryLines {
		return summary{}, malformed
	}
	values := map[string]string{}
	for _, field := range strings.Fields(lines[0] + " " + lines[1]) {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		if key == "judgment" {
			break
		}
		values[key] = value
	}
	var s summary
	numbers := map[string]*int64{"version": &s.version, "plan": &s.plan, "pendingSeq": &s.pendingSeq}
	for key, into := range numbers {
		if *into, err = strconv.ParseInt(values[key], 10, 64); err != nil {
			return summary{}, malformed
		}
	}
	if _, err = fmt.Sscanf(lines[2], "%d Requirements", &s.requirements); err != nil ||
		values["contract"] != ContractID {
		return summary{}, malformed
	}
	s.state, s.snapshot = values["state"], values["snapshot"]
	return s, nil
}

// continued matches the last line of a page that does not reach the end of its part, naming the next offset.
var continued = regexp.MustCompile(`\n… cut at rune \d+ of \d+; offset (\d+) continues$`)

// readPart reads every page of a plan_get part, following each offset that continues it.
func readPart(ctx context.Context, call Call, args planGetArgs) (string, error) {
	var text strings.Builder
	offset := 0
	for {
		out, err := tool(ctx, call, "plan_get", args)
		if err != nil {
			return "", err
		}
		page := strings.TrimSuffix(string(out), "\n")
		match := continued.FindStringSubmatchIndex(page)
		if match == nil {
			text.WriteString(page)
			return text.String(), nil
		}
		text.WriteString(page[:match[0]])
		next, err := strconv.Atoi(page[match[2]:match[3]])
		if err != nil || next <= offset {
			return "", fmt.Errorf("director: plan_get part %s does not continue past offset %d", args.Part, offset)
		}
		offset = next
		args.Offset = &next
	}
}

// tool runs /bin/orrery tool name with args as its JSON input.
func tool(ctx context.Context, call Call, name string, args any) ([]byte, error) {
	input, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("director: encode %s input: %w", name, err)
	}
	return run(ctx, call, name, input, orreryBin, "tool", name)
}

// run calls argv unless ctx is done. A failure names step and the context's error only: the call's own error carries
// the session's reply and is left out.
func run(ctx context.Context, call Call, step string, input []byte, argv ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("director: %s: %w", step, err)
	}
	out, err := call(input, argv...)
	if err == nil {
		return out, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("director: %s: %w", step, ctxErr)
	}
	return nil, fmt.Errorf("director: %s failed", step)
}

// JudgeQueued reads the release record through the Director's own tools.
// The fifth step can succeed with worker-b offline, leaving the running build unknown.
func JudgeQueued(ctx context.Context, call Call, head string) error {
	now, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	claim, err := readClaim(ctx, call, requirement)
	if err != nil {
		return err
	}
	if now.state != store.PhaseVerifying || now.snapshot == "" || claim.GetOwner() != ChangeID ||
		claim.GetClaim() != QueuedPrompt ||
		len(holding(claim)) == 0 {
		return errors.New("missing accepted worker requirement or released proof")
	}
	page, err := tool(ctx, call, "change_get", map[string]string{"id": ChangeID, "part": "releases"})
	if err != nil {
		return err
	}
	var runs []struct {
		Position int64  `json:"position"`
		Head     string `json:"head"`
		Evidence string `json:"evidence"`
		Passed   bool   `json:"passed"`
	}
	const workers = 5
	if json.Unmarshal(page, &runs) != nil || len(runs) != workers {
		return errors.New("missing deployment record")
	}
	last := runs[len(runs)-1]
	reason := "worker-b has " + head + " queued and does not run it"
	if last.Position != workers || last.Head != head || !last.Passed ||
		!slices.Contains(strings.Split(last.Evidence, "\n"), reason) {
		return errors.New("no queue receipt for the candidate")
	}
	_, err = tool(
		ctx,
		call,
		"plan_decide",
		judgment(now, reason, verdict{Requirement: requirement, Verdict: evidence.VerdictUndetermined, Reason: reason}),
	)
	return err
}
