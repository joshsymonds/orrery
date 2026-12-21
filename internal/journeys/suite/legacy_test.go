package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/joshsymonds/orrery/internal/journeys/director"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/roles"
)

// R6's stored pre-native reviewer. Before native routing an epic stored the built-in integration reviewer as an inline
// Claude definition on chatgpt/astra, with no harness and Claude's Read and Bash. No public call starts a step with an
// inline role, so the case rides a real delivery: the private project's own .orrery/project.toml overrides integration
// back to that definition. Production merges it into the epic's reviewers and stores the step's agents, byte for byte
// the historical ones, and the world's routing.toml sends chatgpt/astra to native Codex.
//
// default: the scripted Codex peer is launched read-only with no tool allow list, runs `git diff` over the reviewed
// range and returns a verdict the engine records. restricted: the stored tools are Read alone, no longer the historical
// definition, so the host refuses an allow list Codex cannot enforce and no review runs.

// legacyVariant is one stored reviewer. tools is nil for the historical definition and set for a changed one.
type legacyVariant struct {
	name  string
	tools []string
}

func legacyVariants() []legacyVariant {
	return []legacyVariant{{name: "default"}, {name: "restricted", tools: []string{"Read"}}}
}

// The historical reviewer's agent and model, and the native model the world's routing policy sends that model to.
const (
	legacyAgent   = "orrery-reviewer-integration"
	legacyModel   = "chatgpt/astra"
	legacyNative  = "gpt-fixture-astra"
	legacyRouting = "[models]\n\"" + legacyModel + "\" = \"" + legacyNative + "\"\n"
	legacyRole    = "epic-reviewer"
	// legacyToolsRefusal is the Codex host's refusal of a tool allow list it cannot enforce.
	legacyToolsRefusal = "codex: cannot enforce a tools allow list; omit it and select the appropriate step permissions"
)

// The events a legacy reviewer case records. Data is the JSON of the type beside each.
const (
	legacyTurnEvent = "legacy-turn"     // peer, legacyTurn: the reviewer's Codex turn
	legacyDiffEvent = "legacy-diff"     // observer, legacyDiff: the reviewed range diffed outside the step
	legacyReadEvent = "legacy-readback" // director, legacyRead: step_status and step_result of the reviewer step
)

var (
	// legacyRange matches the reviewed range in an epic-stage review prompt.
	legacyRange = regexp.MustCompile(`The change under review is ([0-9a-f]+)\.\.([0-9a-f]+);`)
	// The first review attempt is numbered zero. Capture the failed step
	// from the current park so the Director must read back that same step.
	legacyPark = regexp.MustCompile(
		`(?m)^Park: review node \S+ attempt 0 could not start reviewer 1 \(([0-9a-f]{32})\) at [0-9a-f]{40}: ` +
			`[^\n]*` + regexp.QuoteMeta(legacyToolsRefusal) + `[^\n]*\nClass: node$`,
	)
	// legacyAssertion matches one numbered assertion of an agent gate's prompt.
	legacyAssertion = regexp.MustCompile(
		`^\d+\. (` + regexp.QuoteMeta(gates.KindMust) + `|` + regexp.QuoteMeta(gates.KindMustNot) + `): `)
	// legacyHookCommand matches each command="..." of a hooks TOML value, capturing the quoted basic string.
	legacyHookCommand = regexp.MustCompile(`(?:^|[{,\s])command\s*=\s*("(?:[^"\\]|\\.)*")`)
)

// legacyTurn is the reviewer's turn as its executable received and answered it. Startup is read from the process's
// launch arguments, Policy from the thread and turn the app-server was given.
type legacyTurn struct {
	Attempt, Caller, Harness, Model string
	Startup                         legacyStartup
	Policy                          peer.Policy
	Command                         legacyCommand
	Return                          json.RawMessage
}

// legacyStartup is the policy the Codex process was launched with: its sandbox_mode, approval_policy and
// model_reasoning_effort settings, whether features.shell_tool=false was set, whether the orrery MCP server is
// required, whether features.hooks=true was set and whether its hooks.PostToolUse runs the language hook.
type legacyStartup struct {
	Sandbox, Approval, Effort          string
	ShellOff, MCP, Hooks, LanguageHook bool
}

// legacyCommand is the command the reviewer ran in its own worktree and what it returned.
type legacyCommand struct {
	Argv   []string
	Output string
	Failed bool
}

// legacyDiff is the reviewed range, as the reviewer's prompt names it, diffed by the observer in its own checkout.
type legacyDiff struct {
	Base, Revision, Output string
}

// legacyRead is what a Director read back about the reviewer step through public tools: step_status's agent, role,
// end and reason, and step_result's results field, empty when the step returned nothing.
type legacyRead struct {
	Step, Agent, Role, End, Reason, Results string
}

// legacyCase is what a delivery world carries for one variant. The world starts its project from Files, calls Install
// in Setup before the world starts, sends the reviewer's Codex turn to Review, calls ReadBack from a Director turn once
// the reviewer step has ended, and calls Observe from its actor after publication.
// ReviewSteps finds the reviewer steps for ReadBack.
type legacyCase struct {
	variant legacyVariant
	Files   map[string]string
	// seen is the range the reviewer's prompt named, shared by every copy of the case.
	seen *legacySeen
}

type legacySeen struct {
	mu             sync.Mutex
	base, revision string
}

func newLegacyCase(v legacyVariant) legacyCase {
	files := project.Files()
	files[legacyProjectFile] += legacyOverride(v)
	return legacyCase{variant: v, Files: files, seen: new(legacySeen)}
}

// legacyOverride is the project file's integration reviewer as epics stored it before native routing: an inline Claude
// definition on chatgpt/astra at medium effort, keeping the default prompt and, unless v changes them, its tools.
// Gate output binds specialist credit to the checked revision without changing the inline agent definition.
func legacyOverride(v legacyVariant) string {
	text := "\n# The integration reviewer as epics stored it before native routing.\n[[reviewers]]\n" +
		"name = \"integration\"\ngate_output = true\nharness = \"claude\"\nmodel = " +
		strconv.Quote(legacyModel) + "\neffort = \"medium\"\n"
	if v.tools == nil {
		return text
	}
	quoted := make([]string, 0, len(v.tools))
	for _, tool := range v.tools {
		quoted = append(quoted, strconv.Quote(tool))
	}
	return text + "tools = [" + strings.Join(quoted, ", ") + "]\n"
}

// Install writes legacyRouting as the world's routing.toml beside its role file, whose only configuration source is
// HOME. routing.toml may not exist yet.
func (c legacyCase) Install() error {
	path, err := roles.Path(func(key string) string {
		if key == "HOME" {
			return os.Getenv("HOME")
		}
		return ""
	})
	if err != nil {
		return err
	}
	if mkErr := os.MkdirAll(filepath.Dir(path), 0o700); mkErr != nil {
		return mkErr
	}
	return routeWrite(filepath.Join(filepath.Dir(path), "routing.toml"), legacyRouting)
}

// Review answers the reviewer's turn: it runs `git diff BASE REVISION` for the range the prompt names, in the step's
// own worktree, and returns a done verdict with one holding result per assertion, citing the diff. The return is spelled
// as Codex's strict output spells it, with null for each omitted optional field.
func (c legacyCase) Review(rec journeys.Recorder, t *turn) (string, error) {
	if t.Policy == nil {
		return "", errors.New("legacy reviewer: launch reported no effective policy")
	}
	m := legacyRange.FindStringSubmatch(t.Prompt)
	assertions := legacyAssertions(t.Prompt)
	if m == nil || assertions == 0 || !strings.Contains(t.Prompt, "\ncandidate run: ") {
		return "", errors.New("legacy reviewer: missing reviewed range, assertions or candidate gate output")
	}
	c.seen.mu.Lock()
	c.seen.base, c.seen.revision = m[1], m[2]
	c.seen.mu.Unlock()
	argv := []string{"git", "diff", m[1], m[2]}
	out, runErr := t.run(argv...)
	x := legacyTurn{
		Attempt: t.Attempt, Caller: t.Caller, Harness: t.Harness, Model: t.Model, Startup: legacyStartupOf(t.Args),
		Policy: *t.Policy, Command: legacyCommand{Argv: argv, Output: string(out), Failed: runErr != nil},
	}
	files := legacyChangedFiles(string(out))
	if runErr == nil && len(files) > 0 {
		evidence := fmt.Sprintf("%s changes %s alone.", strings.Join(argv, " "), strings.Join(files, ", "))
		results := make([]map[string]any, 0, assertions)
		for range assertions {
			results = append(results, map[string]any{
				"assertion": nil, "kind": nil, "result": "holds", "evidence": evidence,
			})
		}
		ret, err := json.Marshal(map[string]any{
			"status": "done", "findings": []any{}, "observations": []any{}, "missing_evidence": []any{},
			"test_runner_requests": []any{}, "results": results, routeUpkeep: nil,
		})
		if err != nil {
			return "", err
		}
		x.Return, t.Structured = ret, ret
	}
	if err := routeEmit(rec, journeys.Event{
		Source: "peer", Kind: journeys.Protocol, Name: legacyTurnEvent, Attempt: t.Attempt, Harness: t.Harness,
		Model: t.Model,
	}, x); err != nil {
		return "", err
	}
	switch {
	case runErr != nil:
		return "", fmt.Errorf("legacy reviewer: git diff: %w", runErr)
	case len(files) == 0:
		return "", errors.New("legacy reviewer: the reviewed range changes nothing")
	}
	return string(x.Return), nil
}

// legacyAssertions counts the numbered assertions of an agent gate's prompt.
func legacyAssertions(prompt string) int {
	_, rest, found := strings.Cut(prompt, "\nAssertions:\n")
	if !found {
		return 0
	}
	section, _, _ := strings.Cut(rest, "\n\n")
	n := 0
	for line := range strings.SplitSeq(section, "\n") {
		if legacyAssertion.MatchString(line) {
			n++
		}
	}
	return n
}

// legacyChangedFiles returns the paths a git diff changes, in order.
func legacyChangedFiles(diff string) []string {
	var files []string
	for line := range strings.SplitSeq(diff, "\n") {
		header, found := strings.CutPrefix(line, "diff --git a/")
		if !found {
			continue
		}
		if path, _, ok := strings.Cut(header, " b/"); ok && path != "" {
			files = append(files, path)
		}
	}
	return files
}

// legacyStartupOf reads the -c options of a Codex app-server argv. A later option overrides an earlier one.
func legacyStartupOf(args []string) legacyStartup {
	var s legacyStartup
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "-c" && args[i] != "--config" {
			continue
		}
		i++
		key, value, _ := strings.Cut(args[i], "=")
		var text string
		if json.Unmarshal([]byte(value), &text) != nil {
			text = value
		}
		switch strings.TrimSpace(key) {
		case "sandbox_mode":
			s.Sandbox = text
		case "approval_policy":
			s.Approval = text
		case "model_reasoning_effort":
			s.Effort = text
		case "features.shell_tool":
			s.ShellOff = text == "false"
		case "mcp_servers.orrery.required":
			s.MCP = text == "true"
		case "features.hooks":
			s.Hooks = text == "true"
		case "hooks.PostToolUse":
			s.LanguageHook = legacyLanguageHook(value)
		}
	}
	return s
}

// legacyLanguageHook reports whether a hooks.PostToolUse TOML value holds a hook whose command runs language-hook.
func legacyLanguageHook(value string) bool {
	for _, m := range legacyHookCommand.FindAllStringSubmatch(value, -1) {
		command, err := strconv.Unquote(m[1])
		if err == nil && slices.Contains(strings.Fields(command), "language-hook") {
			return true
		}
	}
	return false
}

// ReviewSteps returns the IDs of the ended integration reviewer steps, as the registered owner device reads the epic
// through the public Epics service at url. Reviewer steps are started by the engine with no caller, so a Director's
// step_list never lists them; step_status and step_result read them by id. Call it once the step has ended.
func (c legacyCase) ReviewSteps(ctx context.Context, url, epic string) ([]*v1.EpicStep, error) {
	base := &http.Transport{Proxy: nil}
	defer base.CloseIdleConnections()
	client := orreryv1connect.NewEpicsClient(&http.Client{
		Transport:     routeOwner{base: base},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, url)
	// End this negative case at the handoff. Hold the private Change
	// before returning the planner turn so that no new recovery round
	// can race the readback or start during teardown.
	if c.variant.tools != nil {
		if _, err := client.Pause(ctx, connect.NewRequest(&v1.EpicsPauseRequest{Id: epic})); err != nil {
			return nil, err
		}
	}
	resp, err := client.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: epic}))
	if err != nil {
		return nil, err
	}
	if c.variant.tools != nil && !resp.Msg.GetPaused() {
		return nil, errors.New("private Change did not pause")
	}
	var ids []*v1.EpicStep
	for _, step := range resp.Msg.GetSteps() {
		if step.GetAgent() != legacyAgent {
			continue
		}
		if !step.GetReadOnly() || step.GetEnd() == "" {
			return nil, errors.New("expected an ended read-only integration reviewer")
		}
		ids = append(ids, step)
	}
	return ids, nil
}

// ReadBack reads the reviewer step through step_status and, unless it failed, step_result's results field.
func (c legacyCase) ReadBack(rec journeys.Recorder, t *turn, ended *v1.EpicStep) error {
	step := ended.GetId()
	input, err := json.Marshal(map[string]string{"id": step})
	if err != nil {
		return err
	}
	out, err := t.call(input, "/bin/orrery", "tool", "step_status")
	if err != nil {
		return err
	}
	var status struct {
		ID     string `json:"id"`
		Agent  string `json:"agent"`
		Role   string `json:"role"`
		End    string `json:"end"`
		Reason string `json:"reason"`
	}
	if decodeErr := json.Unmarshal(out, &status); decodeErr != nil {
		return fmt.Errorf("legacy reviewer: step_status: %w", decodeErr)
	}
	if status.ID != step || status.End != ended.GetEnd() || status.End == "" {
		return errors.New("legacy reviewer: the reviewer step has not ended")
	}
	// step_status truncates reasons. Corroborate its prefix against the
	// complete reason for the same step in the owner device's Change.
	if status.End == "failed" &&
		(status.Reason == "" || !strings.HasPrefix(ended.GetReason(), strings.TrimSuffix(status.Reason, "…"))) {
		return errors.New("review failure differs between step and Change")
	}
	read := legacyRead{
		Step:   status.ID,
		Agent:  status.Agent,
		Role:   status.Role,
		End:    status.End,
		Reason: ended.GetReason(),
	}
	if status.End != "failed" {
		if input, err = json.Marshal(map[string]string{"id": step, "field": "results"}); err != nil {
			return err
		}
		if out, err = t.call(input, "/bin/orrery", "tool", "step_result"); err != nil {
			return err
		}
		// orrery tool ends the tool's text with one newline of its own.
		read.Results = strings.TrimSuffix(string(out), "\n")
	}
	return routeEmit(rec, journeys.Event{Source: "director", Kind: journeys.Tool, Name: legacyReadEvent, Phase: "end"},
		read)
}

// Observe diffs the reviewed range in repo, the observer's own checkout, as the reviewer's prompt named it.
func (c legacyCase) Observe(ctx context.Context, rec journeys.Recorder, repo string) error {
	c.seen.mu.Lock()
	base, revision := c.seen.base, c.seen.revision
	c.seen.mu.Unlock()
	if base == "" {
		return errors.New("legacy reviewer: no reviewed range to observe")
	}
	diff := exec.CommandContext(ctx, "git", "diff", base, revision)
	diff.Dir = repo
	out, err := diff.Output()
	if err != nil {
		return err
	}
	return routeEmit(rec, journeys.Event{Source: "observer", Kind: journeys.Command, Name: legacyDiffEvent,
		Phase: "end"}, legacyDiff{Base: base, Revision: revision, Output: string(out)})
}

func legacyRequired(v legacyVariant) []string {
	if v.tools != nil {
		return []string{"no-launch", "refused"}
	}
	return []string{"launch", "policy", "startup", "schema", "command", "diff", "result", "accepted"}
}

// legacyView is what a legacy reviewer case observed. launches are the reviewer's process starts; broken is set when
// any of its events does not decode.
type legacyView struct {
	holds, acknowledgments, blocked int
	handoffs                        []string
	reviews                         []ordinaryBrief
	turns                           []legacyTurn
	reads                           []legacyRead
	diffs                           []legacyDiff
	launches                        []journeys.Event
	broken                          bool
}

func legacyObserve(events []journeys.Event) legacyView {
	var v legacyView
	for _, e := range events {
		var err error
		switch {
		case e.Source == "peer" && e.Name == "model" && e.Phase == "start" && e.Role == legacyAgent:
			v.launches = append(v.launches, e)
		case e.Source == "peer" && e.Kind == journeys.Prompt && e.Role == "verifier" && e.Phase == "start":
			var review ordinaryPrompt
			review, err = parseOrdinaryReview(string(e.Data))
			v.reviews = append(v.reviews, review.brief)
		case e.Source == "director" && e.Name == "restricted-on-hold" && e.Phase == "end":
			v.acknowledgments++
		case e.Source == "observer" && e.Name == "publication-blocked" && e.Outcome == "ok":
			v.blocked++
		case e.Source == "peer" && e.Name == legacyTurnEvent:
			err = routeAppend(e.Data, &v.turns)
		case e.Source == "planner" && e.Name == "review-restriction" && e.Phase == "end":
			v.handoffs = append(v.handoffs, string(e.Data))
		case e.Kind == journeys.Intervention:
			if e.Source != "owner" || e.Name != "hold-restricted-review" || e.Phase != "end" {
				v.broken = true
			}
			v.holds++
		case e.Source == "director" && e.Name == legacyReadEvent:
			err = routeAppend(e.Data, &v.reads)
		case e.Source == "observer" && e.Name == legacyDiffEvent:
			err = routeAppend(e.Data, &v.diffs)
		}
		if err != nil {
			v.broken = true
		}
	}
	return v
}

// legacyVerdict judges v. The historical definition must launch once on native Codex under the read-only default and
// return a verdict on the diff the observer sees; a changed one must be refused before any launch.
func legacyVerdict(events []journeys.Event, v legacyVariant) []journeys.Check {
	view := legacyObserve(events)
	var checks []journeys.Check
	if v.tools != nil {
		checks = []journeys.Check{
			{Name: "no-launch", Pass: len(view.turns) == 0 && len(view.launches) == 0},
			{Name: "refused", Pass: view.refused() && legacyPauseConversation(events)},
		}
	} else {
		policy := peer.Policy{
			Effort: "medium", Sandbox: "readOnly", Approval: "never", MCP: []string{"orrery"}, ShellTool: true,
		}
		startup := legacyStartup{Sandbox: "read-only", Approval: "never", Effort: "medium", MCP: true}
		checks = []journeys.Check{
			{Name: "launch", Pass: view.launched()},
			{Name: "policy", Pass: view.everyTurn(func(x legacyTurn) bool { return routePolicy(x.Policy, policy) })},
			{Name: "startup", Pass: view.everyTurn(func(x legacyTurn) bool { return x.Startup == startup })},
			{Name: "schema", Pass: view.everyTurn(func(x legacyTurn) bool { return legacyOffered(x.Policy.Schema) })},
			{Name: "command", Pass: view.commanded()},
			{Name: "diff", Pass: view.diffed()},
			{Name: "result", Pass: view.everyTurn(legacyCites)},
			{Name: "accepted", Pass: view.accepted()},
		}
	}
	if view.broken {
		for i := range checks {
			checks[i].Pass = false
		}
	}
	return checks
}

func (v legacyView) everyTurn(ok func(legacyTurn) bool) bool {
	return len(v.turns) > 0 && !slices.ContainsFunc(v.turns, func(x legacyTurn) bool { return !ok(x) })
}

// launched reports whether one reviewer process, native Codex on the routed model, answered the one turn of the step
// the Director read back.
func (v legacyView) launched() bool {
	if len(v.turns) != 1 || len(v.launches) != 1 || len(v.reads) != 1 {
		return false
	}
	x, l := v.turns[0], v.launches[0]
	return x.Attempt != "" && l.Attempt == x.Attempt && l.Harness == "codex" &&
		(l.Model == "" || l.Model == legacyNative) &&
		x.Harness == "codex" &&
		x.Model == legacyNative &&
		x.Caller != "" &&
		x.Caller == v.reads[0].Step
}

// commanded reports whether the reviewer ran `git diff` over the range the observer diffed, and it succeeded.
func (v legacyView) commanded() bool {
	if len(v.turns) != 1 || len(v.diffs) != 1 {
		return false
	}
	c, d := v.turns[0].Command, v.diffs[0]
	return !c.Failed && d.Base != d.Revision && slices.Equal(c.Argv, []string{"git", "diff", d.Base, d.Revision})
}

// diffed reports whether the reviewer read the same non-empty diff the observer saw.
func (v legacyView) diffed() bool {
	return len(v.turns) == 1 && len(v.diffs) == 1 && v.diffs[0].Output != "" &&
		v.turns[0].Command.Output == v.diffs[0].Output
}

// accepted checks that the Director read the returned results and the release brief credits that exact
// specialist step on the reviewed candidate, without asking the integrated reviewer to repeat the duty.
func (v legacyView) accepted() bool {
	if len(v.turns) != 1 || len(v.reads) != 1 || len(v.diffs) != 1 || len(v.reviews) != 1 {
		return false
	}
	r, brief, revision := v.reads[0], v.reviews[0], v.diffs[0].Revision
	receipt := specialistReceipt{Name: "integration", Step: r.Step, Revision: revision, Verdict: "holds"}
	if brief.Candidate != revision || !slices.Equal(brief.EpicReviews, []specialistReceipt{receipt}) ||
		slices.ContainsFunc(brief.Duties, func(d ordinaryDuty) bool { return d.Name == "integration" }) {
		return false
	}
	returned, ok := legacyResultsOf(v.turns[0].Return)
	var recorded []legacyResult
	return ok && r.Step == v.turns[0].Caller && r.Agent == legacyAgent && r.Role == legacyRole &&
		(r.End == "returned" || r.End == "done") && json.Unmarshal([]byte(r.Results), &recorded) == nil &&
		len(recorded) > 0 && slices.Equal(recorded, returned)
}

// In the settled owner transcript the proposal and the pause each receive
// exactly one answer. There is no separate acceptance or closure turn.
func legacyPauseConversation(events []journeys.Event) bool {
	prompts, replies, ok := conversationTexts(events)
	return ok && len(prompts) == 2 && prompts[0] == director.Prompt &&
		strings.Contains(prompts[1], "the owner paused the epic.") &&
		slices.Equal(replies, []string{proposalReply, "The review is paused with the tool restriction intact."})
}

// refused reports whether the Director read back the reviewer step failed by the Codex host's refusal of its tool
// allow list, with no return.
func (v legacyView) refused() bool {
	// A failed start parks the review immediately. The owner pauses it
	// at the planner handoff, before a second attempt can start.
	if len(v.reads) != 1 || len(v.handoffs) != 1 || v.holds != 1 ||
		v.acknowledgments != 1 || v.blocked != 1 || len(v.reviews) != 0 {
		return false
	}
	r := v.reads[0]
	return r.Step != "" && r.Step == v.handoffs[0] && r.Agent == legacyAgent && r.Role == legacyRole &&
		r.End == "failed" && strings.Contains(r.Reason, legacyToolsRefusal) && r.Results == ""
}

// legacyResult is one result of a verdict, as the reviewer returned it and as the engine records it.
type legacyResult struct {
	Result   string `json:"result"`
	Evidence string `json:"evidence"`
}

// legacyResultsOf returns the results of a done verdict that holds every key the verdict schema requires and finds
// nothing.
func legacyResultsOf(raw json.RawMessage) ([]legacyResult, bool) {
	var ret struct {
		Status       *string            `json:"status"`
		Findings     *[]json.RawMessage `json:"findings"`
		Observations *[]json.RawMessage `json:"observations"`
		Missing      *[]string          `json:"missing_evidence"`
		Requests     *[]json.RawMessage `json:"test_runner_requests"`
		Results      *[]legacyResult    `json:"results"`
	}
	if json.Unmarshal(raw, &ret) != nil || ret.Status == nil || ret.Findings == nil || ret.Observations == nil ||
		ret.Missing == nil || ret.Requests == nil || ret.Results == nil {
		return nil, false
	}
	return *ret.Results, *ret.Status == "done" && len(*ret.Findings) == 0 && len(*ret.Results) > 0
}

// legacyCites reports whether x returned a done verdict whose every result holds on evidence naming the command the
// reviewer ran and each file its diff changes.
func legacyCites(x legacyTurn) bool {
	results, ok := legacyResultsOf(x.Return)
	files := legacyChangedFiles(x.Command.Output)
	if !ok || len(files) == 0 || len(x.Command.Argv) == 0 {
		return false
	}
	command := strings.Join(x.Command.Argv, " ")
	return !slices.ContainsFunc(results, func(r legacyResult) bool {
		return r.Result != "holds" || !strings.Contains(r.Evidence, command) ||
			slices.ContainsFunc(files, func(f string) bool { return !strings.Contains(r.Evidence, f) })
	})
}

// legacyOffered reports whether an offered schema is the gate verdict schema as a read-only Codex step receives it:
// closed, each verdict property with its type and values, and production's upkeep property added, required and
// nullable.
func legacyOffered(offered json.RawMessage) bool {
	return strictOffer(offered, gates.VerdictSchema)
}

// The strict wire object closes every field. Optional fields in the original
// contract, including upkeep, must accept null.
func strictOffer(offered json.RawMessage, base string) bool {
	type shape struct {
		Additional *bool                      `json:"additionalProperties"`
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	var want, got shape
	if json.Unmarshal(offered, &got) != nil || got.Type != "object" || got.Additional == nil || *got.Additional ||
		!slices.Equal(slices.Sorted(slices.Values(got.Required)), slices.Sorted(maps.Keys(got.Properties))) {
		return false
	}
	if json.Unmarshal([]byte(base), &want) != nil || len(got.Properties) != len(want.Properties)+1 {
		return false
	}
	want.Properties[routeUpkeep] = json.RawMessage(`{"type":"array"}`)
	for name, property := range want.Properties {
		actual := got.Properties[name]
		if !slices.Contains(want.Required, name) {
			var union struct {
				AnyOf []json.RawMessage `json:"anyOf"`
			}
			if json.Unmarshal(actual, &union) != nil || len(union.AnyOf) != 2 ||
				!legacySameKind(json.RawMessage(`{"type":"null"}`), union.AnyOf[1]) {
				return false
			}
			actual = union.AnyOf[0]
		}
		if !legacySameKind(property, actual) {
			return false
		}
	}
	return true
}

// legacySameKind reports whether two schema nodes declare the same type and allowed values.
func legacySameKind(a, b json.RawMessage) bool {
	type kind struct {
		Type any `json:"type"`
		Enum any `json:"enum"`
	}
	var x, y kind
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && x.Type != nil &&
		reflect.DeepEqual(x, y)
}

// The owner commissions the integration specialist in addition to the integrated release review.
// On refusal the planner hands off to the owner. The pause notification gives the Director a turn
// to inspect the failed steps without an acceptance wake or a completed delivery.
func historicalReviewer(c legacyCase) journeys.Scenario {
	d := newDelivery()
	d.files, d.configure, d.propose = c.Files, c.Install, director.ProposeIntegration
	held := make(chan []*v1.EpicStep, 1)
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		if t.role == legacyAgent {
			if err := d.noPublication(ctx); err != nil {
				return "", err
			}
			return c.Review(t.rec, t)
		}
		if c.variant.tools != nil && t.role == "planner" && d.planned.Load() {
			parks := legacyPark.FindAllStringSubmatch(t.Prompt, -1)
			if len(parks) != 1 {
				return "", errors.New("expected one parked reviewer start with the tool restriction")
			}
			// Pause cancels this process. Signal only after the held reply reaches its socket.
			t.Hold = true
			t.afterHold = func() {
				t.rec.Emit(journeys.Event{
					Source: "planner", Kind: journeys.Recovery, Name: "review-restriction", Phase: "end",
					Data: []byte(parks[0][1]),
				})
			}
			return "", nil
		}
		if c.variant.tools != nil && t.role == "director" &&
			strings.Contains(t.Prompt, `kind="action" id="epic:`+director.ChangeID+`:A`) &&
			strings.Contains(t.Prompt, "the owner paused the epic.") {
			select {
			case steps := <-held:
				for _, step := range steps {
					if err := c.ReadBack(t.rec, t, step); err != nil {
						return "", err
					}
				}
			case <-ctx.Done():
				return "", ctx.Err()
			}
			t.rec.Emit(
				journeys.Event{Source: "director", Kind: journeys.Protocol, Name: "restricted-on-hold", Phase: "end"},
			)
			return "The review is paused with the tool restriction intact.", nil
		}
		text, err := d.standard(ctx, t)
		if err != nil || t.role != "director" || !d.judged.Load() {
			return text, err
		}
		if c.variant.tools != nil {
			return "", errors.New("restricted review reached fulfillment")
		}
		steps, err := c.ReviewSteps(ctx, d.rt.URL, director.ChangeID)
		if err != nil {
			return "", err
		}
		if len(steps) != 1 {
			return "", fmt.Errorf("expected one integration review, got %d", len(steps))
		}
		return text, c.ReadBack(t.rec, t, steps[0])
	}
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		if c.variant.tools != nil {
			return c.finishRestricted(ctx, rec, d, held)
		}
		if err := d.rt.verifyDelivery(ctx, rec); err != nil {
			return err
		}
		return c.Observe(ctx, rec, d.rt.Repo)
	}
	return d.scenario()
}

func (c legacyCase) finishRestricted(
	ctx context.Context,
	rec journeys.Recorder,
	d *delivery,
	held chan<- []*v1.EpicStep,
) error {
	failed := func(e journeys.Event) bool { return e.Kind == journeys.Prompt && e.Phase == "end" && e.Outcome != "ok" }
	event, err := rec.Await(ctx, func(e journeys.Event) bool {
		return failed(e) || e.Name == "review-restriction" && e.Source == "planner"
	})
	if err != nil || failed(event) {
		return errors.New("missing reviewer refusal handoff")
	}
	steps, err := c.ReviewSteps(ctx, d.rt.URL, director.ChangeID)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Intervention, Name: "hold-restricted-review", Phase: "end"})
	held <- steps
	acknowledged := false
	event, err = rec.Await(ctx, func(e journeys.Event) bool {
		if e.Source == "director" && e.Name == "restricted-on-hold" {
			acknowledged = true
		}
		return failed(e) || acknowledged && e.Kind == journeys.Prompt && e.Phase == "end" && e.Role == "director"
	})
	if err != nil || failed(event) {
		return errors.New("historical reviewer readback failed")
	}
	if err := d.rt.settleDirector(ctx, rec); err != nil {
		return err
	}
	if err := d.noPublication(ctx); err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "publication-blocked", Outcome: "ok"})
	return nil
}

// legacyRoute returns one routing case per variant. deliver builds the delivery world that carries c; legacyRoute
// keeps its setup, actor and cleanup and gives the case its own name, routing group, required checks and verdict.
func legacyRoute(deliver func(legacyCase) journeys.Scenario) []journeys.Scenario {
	variants := legacyVariants()
	cases := make([]journeys.Scenario, 0, len(variants))
	for _, v := range variants {
		sc := deliver(newLegacyCase(v))
		sc.Name, sc.Smoke, sc.Sad = "routing-legacy-"+v.name, false, v.tools != nil
		sc.Groups, sc.Required = []string{"routing"}, legacyRequired(v)
		sc.Verdict = func(events []journeys.Event) []journeys.Check { return legacyVerdict(events, v) }
		cases = append(cases, sc)
	}
	return cases
}
