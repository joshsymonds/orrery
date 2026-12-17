package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepRoleMarker opens each start's record in the file the recording claude writes.
const stepRoleMarker = "#spawn"

// stepRoleSchema is the schema of the respawn tests' steps. A respawn offers the schema the row stores, which must be an
// object with a string status, as every step's is.
const stepRoleSchema = `{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`

// errStepRoleFollowRefused is the error the keeper of the remote step test gives each follow, so the step's launch is
// the last thing it does on the host.
var errStepRoleFollowRefused = errors.New("step role test: follow refused")

// stepRoleObserver is the observer of a StepRole test's step. Each turn's end is sent on returns and each exit on exits,
// so a test waits on the step's signals and never on a clock.
type stepRoleObserver struct {
	returns chan session.TurnEnded
	exits   chan string
}

func newStepRoleObserver() *stepRoleObserver {
	return &stepRoleObserver{returns: make(chan session.TurnEnded, 8), exits: make(chan string, 8)}
}

func (o *stepRoleObserver) Event(session.Event)         {}
func (o *stepRoleObserver) Done(session.TurnEnded) bool { return false }
func (o *stepRoleObserver) Return(turn session.TurnEnded) {
	o.returns <- turn
}
func (o *stepRoleObserver) Exited(reason string) { o.exits <- reason }

// awaitReturn waits for the next turn end of the step, and fails the test at once when the step exits first.
func (o *stepRoleObserver) awaitReturn(t *testing.T) {
	t.Helper()
	select {
	case <-o.returns:
	case reason := <-o.exits:
		t.Fatalf("step exited before its turn ended: %s", reason)
	}
}

// stepRoleKeeper is the keeper of the remote step test. It records each launch Work the host is sent, answers it as
// launched, and refuses the follow that the launch then opens, so the step ends failed after its launch.
type stepRoleKeeper struct {
	fleethost.Keeper
	mu    sync.Mutex
	works []*fleetv1.Work
}

func (k *stepRoleKeeper) CallHost(_ context.Context, _ string, work *fleetv1.Work) (*fleetv1.Result, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.works = append(k.works, work)
	return &fleetv1.Result{Ok: true}, nil
}

func (k *stepRoleKeeper) Follow(context.Context, string, *fleetv1.Work) (string, error) {
	return "", errStepRoleFollowRefused
}

// argvRecordingClaude writes in dir a claude that appends each start's argument vector to a record file, then runs the fake
// claude. It returns the path of the claude and of the record file.
func argvRecordingClaude(t *testing.T, dir string) (string, string) {
	t.Helper()
	record := filepath.Join(dir, "argv.record")
	script := "#!/bin/sh\n" +
		"{ printf '" + stepRoleMarker + "\\n'; for arg in \"$@\"; do printf '%s\\n' \"$arg\"; done; } >> '" + record + "'\n" +
		"exec '" + fakeClaudePath(t) + "' \"$@\"\n"
	claude := filepath.Join(dir, "claude")
	if err := os.WriteFile(claude, []byte(script), 0o755); err != nil {
		t.Fatalf("write recording claude: %v", err)
	}
	return claude, record
}

// spawnArgvs returns the argument vector of each claude start in the record file, in start order.
func spawnArgvs(t *testing.T, record string) [][]string {
	t.Helper()
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("read claude starts: %v", err)
	}
	blocks := strings.Split(string(data), stepRoleMarker+"\n")[1:]
	starts := make([][]string, 0, len(blocks))
	for _, block := range blocks {
		starts = append(starts, strings.Split(strings.TrimSuffix(block, "\n"), "\n"))
	}
	return starts
}

// argValue returns the argument that follows flag in args.
func argValue(t *testing.T, args []string, flag string) string {
	t.Helper()
	i := slices.Index(args, flag)
	if i < 0 || i+1 >= len(args) {
		t.Fatalf("args %q carry no value for %s", args, flag)
	}
	return args[i+1]
}

// decodeAgents decodes an --agents argument into its definitions.
func decodeAgents(t *testing.T, raw string) map[string]any {
	t.Helper()
	var defs map[string]any
	if err := json.Unmarshal([]byte(raw), &defs); err != nil {
		t.Fatalf("--agents %q is not JSON: %v", raw, err)
	}
	return defs
}

// reviewerRole is the role the StepRole tests write: its model, effort, prompt and tools.
func reviewerRole(prompt string) roles.Role {
	return roles.Role{
		Name: "reviewer", Harness: roles.HarnessClaude, Model: "claude-haiku-5-5", Effort: "low", Prompt: prompt,
		Allow: []string{"Read", "Grep"}, Deny: []string{"Bash"},
	}
}

// reviewerDefinition is the --agents definition reviewerRole renders to, with prompt.
func reviewerDefinition(prompt string) map[string]any {
	return reviewerDefinitionTools(prompt, "Read", "Grep")
}

// reviewerDefinitionTools is the --agents definition of the reviewer with prompt and the tools given.
func reviewerDefinitionTools(prompt string, tools ...string) map[string]any {
	listed := make([]any, 0, len(tools))
	for _, tool := range tools {
		listed = append(listed, tool)
	}
	return map[string]any{"reviewer": map[string]any{
		"description": "orrery role reviewer", "prompt": prompt, "model": "claude-haiku-5-5", "effort": "low",
		"tools": listed, "disallowedTools": []any{"Bash"},
	}}
}

// checkNoAgentFolderRead fails the test when files read anything under an agent folder or the managed folder.
func checkNoAgentFolderRead(t *testing.T, files *hostexectest.Recorder) {
	t.Helper()
	for _, call := range files.Calls() {
		agentFolder := strings.Contains(call.Path, filepath.Join(".claude", "agents"))
		if agentFolder || strings.HasPrefix(call.Path, "/etc/claude-code") {
			t.Fatalf("step read %s %s, want no agent folder read", call.Op, call.Path)
		}
	}
}

// stepRoleRig is a controller for the StepRole tests. Its HOME holds no agent folder, so only the role file resolves a
// step's agent, and its claude records each start's argument vector.
type stepRoleRig struct {
	m      *Manager
	home   string
	dir    string
	record string
	files  *hostexectest.Recorder
}

// newStepRoleRig returns a manager on the controller whose other hosts are hosts, with a clock and idle timers that
// never fire.
func newStepRoleRig(t *testing.T, hosts map[string]holderhost.Host) stepRoleRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude, record := argvRecordingClaude(t, t.TempDir())
	st, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: st})
	startRun(t, writer)
	home := t.TempDir()
	m := newHostedManager(t, Config{
		Shell: sh, Claude: claude, Environ: []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		},
		Hosts: hosts, Writer: writer, Now: fixedClock, AfterFunc: stepHostNoTimer, Notifier: &fakeSink{}, Store: st,
	})
	t.Cleanup(m.Close)
	return stepRoleRig{
		m: m, home: home, dir: t.TempDir(), record: record,
		files: hostexectest.NewRecorder(hostexec.NewLocal()),
	}
}

// writeRoles writes the role file of the rig's HOME with rs.
func (r stepRoleRig) writeRoles(t *testing.T, rs ...roles.Role) {
	t.Helper()
	rolestest.Write(t, filepath.Join(r.home, ".config"), rs...)
}

// stepOf returns the step id of the rig's directory that runs the reviewer, with inline agents and schema, and observer.
// Its steps row is stored with the start, as a step's is.
func (r stepRoleRig) stepOf(id, agents, schema string, observer StepObserver) StepSession {
	add := store.StepAdd{
		ID: id, Agent: "reviewer", Agents: agents, Prompt: "hi", Schema: schema, Workspace: r.dir, DoneValue: "done",
	}
	return StepSession{
		ID: id, Dir: r.dir, Prompt: "hi", Agent: "reviewer", Agents: agents, Schema: schema, Files: r.files,
		Observer: observer, Ops: []store.EngineOp{add},
	}
}

// respawn stops the step id after its turn and continues it, so claude is started again, and waits for the next turn end.
func (r stepRoleRig) respawn(t *testing.T, id string, observer *stepRoleObserver) {
	t.Helper()
	if err := r.m.Release(t.Context(), id); err != nil {
		t.Fatalf("Release of step %s: %v", id, err)
	}
	if err := r.m.Continue(t.Context(), id, StepPrompt{Text: "again"}); err != nil {
		t.Fatalf("Continue of step %s: %v", id, err)
	}
	observer.awaitReturn(t)
}

func TestStepRoleCodexRunsWithItsOwnPolicy(t *testing.T) {
	t.Parallel()
	r := newStepRoleRig(t, nil)
	role := reviewerRole("Examine the proof.")
	role.Harness, role.Model, role.Effort = roles.HarnessCodex, "example-review", "high"
	r.writeRoles(t, role, roles.Role{Name: directorRole, Harness: roles.HarnessClaude, Model: "director-model"})
	step := r.stepOf(stepA, "", stepRoleSchema, nil)
	step.ReadOnly = true
	sp, err := r.m.stepSpawn(step)
	if err != nil {
		t.Fatal(err)
	}
	if sp.harness != role.Harness || sp.model != role.Model || sp.effort != role.Effort ||
		sp.agent != role.Name || sp.agents != "" || sp.appendSystemPrompt != role.Prompt ||
		!reflect.DeepEqual(sp.tools, role.Allow) || !reflect.DeepEqual(sp.disallowedTools, role.Deny) ||
		!sp.readOnly || !sp.step || sp.schema != step.Schema {
		t.Fatalf("spawn = %+v, want native step with role %+v and schema %s", sp, role, step.Schema)
	}
	role.Harness, role.Model = roles.HarnessClaude, "chatgpt/astra"
	r.writeRoles(t, role, roles.Role{Name: directorRole, Harness: roles.HarnessCodex, Model: "director-model"})
	sp, err = r.m.stepSpawn(step)
	if err != nil || sp.harness != roles.HarnessClaude || !strings.Contains(sp.agents, role.Model) {
		t.Fatalf("spawn after reassignment = %+v, %v; want the current Claude role", sp, err)
	}
}

func TestStepRoleCodexReviewerLaunch(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"inline", "named"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			host := &selectionHost{}
			r := newStepRoleRig(t, map[string]holderhost.Host{"b": host})
			rev := reviewers.Reviewer{
				Name:    "quality",
				Harness: roles.HarnessCodex,
				Model:   "example-review",
				Effort:  "high",
				Prompt:  "Review.",
			}
			role := rev.Role()
			if mode == "named" {
				r.writeRoles(t, role)
				rev = reviewers.Reviewer{Name: rev.Name, Agent: role.Name}
			}
			agents, err := rev.Agents()
			if err != nil {
				t.Fatal(err)
			}
			step := StepSession{
				ID: stepA, Host: "b", Dir: r.dir, Files: r.files, ReadOnly: true,
				Agent: rev.Gate().Agent, Agents: agents, Prompt: "Check the proof.", Schema: stepRoleSchema,
			}
			err = r.m.StartStep(t.Context(), step)
			if err == nil || !strings.Contains(err.Error(), "end of launch probe") {
				t.Fatalf("StartStep = %v, want the host probe's refusal", err)
			}
			got := host.spec
			if got.Harness != role.Harness || got.Model != role.Model || got.Effort != role.Effort ||
				got.AppendSystemPrompt != strings.TrimSpace(
					role.Prompt+" "+commandHint,
				) || got.Agent != role.Name || got.Agents != "" ||
				!got.Step || !got.ReadOnly || got.Schema != step.Schema || got.Tools != nil {
				t.Errorf("launch = %+v; want read-only native role %+v", got, role)
			}
			row, err := r.m.store.EngineSession(t.Context(), stepA)
			if err != nil || row.Harness != role.Harness || row.Model != role.Model || row.Effort != role.Effort {
				t.Fatalf("launch record = %+v, %v; want role %+v", row, err, role)
			}
		})
	}
}

func TestStepRoleInlineHarness(t *testing.T) {
	t.Parallel()
	m := new(Manager)
	step := StepSession{Agent: "reviewer", ReadOnly: true, Schema: stepRoleSchema, Agents: `{"reviewer":{
		"harness":"codex","model":"example-review","effort":"medium","prompt":"Review.",
		"tools":[],"disallowedTools":["Bash"]}}`}
	sp, err := m.stepSpawn(step)
	if err != nil || sp.harness != roles.HarnessCodex || sp.model != "example-review" || sp.effort != "medium" ||
		sp.agent != step.Agent || sp.agents != "" || sp.appendSystemPrompt != "Review." ||
		sp.tools == nil || len(sp.tools) != 0 || !slices.Equal(sp.disallowedTools, []string{"Bash"}) ||
		!sp.readOnly || sp.schema != step.Schema {
		t.Fatalf("inline spawn = %+v, %v; want native role with no tools", sp, err)
	}
	for _, fields := range []string{
		`"harness":"mystery"`, `"harness":true`, `"harness":""`, `"harness":null`,
		`"harness":"codex","tools":"Read"`, `"harness":"codex","tools":null`,
	} {
		step.Agents = `{"reviewer":{` + fields + `}}`
		if _, err := m.stepSpawn(step); !errors.Is(err, ErrBadAgents) {
			t.Errorf("inline role with %s returned %v, want ErrBadAgents", fields, err)
		}
	}
}

func TestStepRoleFileRoleLaunchesWithItsDefinition(t *testing.T) {
	t.Parallel()
	r := newStepRoleRig(t, nil)
	r.writeRoles(t, reviewerRole("Check the step's work."))
	observer := newStepRoleObserver()
	if err := r.m.StartStep(t.Context(), r.stepOf(stepA, "", "", observer)); err != nil {
		t.Fatalf("StartStep: %v", err)
	}
	observer.awaitReturn(t)

	row, err := r.m.store.EngineSession(t.Context(), stepA)
	if err != nil || row.Harness != roles.HarnessClaude || row.Model != "claude-haiku-5-5" || row.Effort != "low" {
		t.Fatalf("step launch identity = %q/%q/%q, %v", row.Harness, row.Model, row.Effort, err)
	}
	starts := spawnArgvs(t, r.record)
	if len(starts) != 1 {
		t.Fatalf("claude starts = %d, want one", len(starts))
	}
	args := starts[0]
	got := decodeAgents(t, argValue(t, args, "--agents"))
	if !reflect.DeepEqual(got, reviewerDefinition("Check the step's work.")) {
		t.Fatalf("--agents = %v, want the role's definition", got)
	}
	agentsAt, agentAt := slices.Index(args, "--agents"), slices.Index(args, "--agent")
	if agentAt < 0 || agentsAt > agentAt || argValue(t, args, "--agent") != "reviewer" ||
		agentAt+2 >= len(args) || args[agentAt+2] != "--strict-mcp-config" {
		t.Fatalf("args = %q, want --agents then --agent reviewer --strict-mcp-config", args)
	}
	if slices.Contains(args, "--model") {
		t.Fatalf("args = %q, want no --model", args)
	}
	checkNoAgentFolderRead(t, r.files)
}

func TestOrchestratorPlanToolsSurviveRestrictedRoleAndPlannerFallback(t *testing.T) {
	t.Parallel()
	for _, agent := range []string{"orchestrator", "planner"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			rig := newStepRoleRig(t, nil)
			allowed := []string{"Read", "mcp__orrery__change_get", "mcp__orrery__plan_get", "mcp__orrery__plan_decide"}
			rig.writeRoles(
				t,
				roles.Role{Name: agent, Harness: roles.HarnessClaude, Allow: allowed, Deny: []string{"Bash", "Write"}},
			)
			spawn, err := rig.m.stepSpawn(
				StepSession{ID: stepA, Role: "orchestrator", Agent: agent, Schema: stepSchema},
			)
			if err != nil {
				t.Fatal(err)
			}
			var defs map[string]struct {
				Tools  []string `json:"tools"`
				Denied []string `json:"disallowedTools"`
			}
			if err = json.Unmarshal([]byte(spawn.agents), &defs); err != nil {
				t.Fatal(err)
			}
			want := slices.Concat(allowed, []string{"StructuredOutput"})
			if !spawn.step || !slices.Equal(defs[agent].Tools, want) ||
				!slices.Equal(defs[agent].Denied, []string{"Bash", "Write"}) {
				t.Fatalf("restricted role lost Plan tools or repository restrictions: %v", defs)
			}
		})
	}
}

func TestStepRoleSchemaAllowListGetsStructuredOutput(t *testing.T) {
	t.Parallel()
	r := newStepRoleRig(t, nil)
	r.writeRoles(t, reviewerRole("Check the step's work."))
	observer := newStepRoleObserver()
	if err := r.m.StartStep(t.Context(), r.stepOf(stepA, "", stepSchema, observer)); err != nil {
		t.Fatalf("StartStep: %v", err)
	}
	observer.awaitReturn(t)

	args := spawnArgvs(t, r.record)[0]
	want := reviewerDefinitionTools("Check the step's work.", "Read", "Grep", "StructuredOutput")
	if got := decodeAgents(t, argValue(t, args, "--agents")); !reflect.DeepEqual(got, want) {
		t.Fatalf("--agents = %v, want the role's tools with StructuredOutput added", got)
	}
	if !slices.Contains(args, "--json-schema") {
		t.Fatalf("args = %q, want --json-schema", args)
	}
}

func TestStepRoleRespawnPassesTheSameDefinition(t *testing.T) {
	t.Parallel()
	r := newStepRoleRig(t, nil)
	r.writeRoles(t, reviewerRole("Check the step's work."))
	observer := newStepRoleObserver()
	if err := r.m.StartStep(t.Context(), r.stepOf(stepA, "", stepRoleSchema, observer)); err != nil {
		t.Fatalf("StartStep: %v", err)
	}
	observer.awaitReturn(t)
	r.respawn(t, stepA, observer)

	starts := spawnArgvs(t, r.record)
	if len(starts) != 2 {
		t.Fatalf("claude starts = %d, want two", len(starts))
	}
	first, second := starts[0], starts[1]
	if argValue(t, second, "--agents") != argValue(t, first, "--agents") ||
		argValue(t, second, "--agent") != "reviewer" || !slices.Contains(second, "--strict-mcp-config") {
		t.Fatalf("respawn args = %q, want the first start's definition and agent %q", second, first)
	}
	if !slices.Contains(second, "--resume") || slices.Contains(second, "--model") {
		t.Fatalf("respawn args = %q, want --resume and no --model", second)
	}
}

func TestStepRoleRespawnRendersTheFileAsItReadsNow(t *testing.T) {
	t.Parallel()
	r := newStepRoleRig(t, nil)
	r.writeRoles(t, reviewerRole("First."))
	observer := newStepRoleObserver()
	if err := r.m.StartStep(t.Context(), r.stepOf(stepA, "", stepRoleSchema, observer)); err != nil {
		t.Fatalf("StartStep: %v", err)
	}
	observer.awaitReturn(t)
	second := reviewerRole("Second.")
	second.Model, second.Effort = "chatgpt/astra", "medium"
	r.writeRoles(t, second)
	r.respawn(t, stepA, observer)

	starts := spawnArgvs(t, r.record)
	def, _ := decodeAgents(t, argValue(t, starts[1], "--agents"))["reviewer"].(map[string]any)
	if def["model"] != "chatgpt/astra" || def["effort"] != "medium" || argValue(t, starts[1], "--effort") != "medium" {
		t.Fatalf("respawn args = %q, want chatgpt/astra with medium effort", starts[1])
	}
	if def["prompt"] != "Second." {
		t.Fatalf("respawn prompt = %v, want the role as the file reads at the respawn: Second.", def["prompt"])
	}
}

func TestStepRoleInlineReviewerStoredAndPassedOnRespawn(t *testing.T) {
	t.Parallel()
	r := newStepRoleRig(t, nil)
	r.writeRoles(t, reviewerRole("File check."))
	const inline = `{"reviewer":{"description":"Inline reviewer","prompt":"Inline check."}}`
	observer := newStepRoleObserver()
	if err := r.m.StartStep(t.Context(), r.stepOf(stepA, inline, stepRoleSchema, observer)); err != nil {
		t.Fatalf("StartStep: %v", err)
	}
	observer.awaitReturn(t)
	row, err := r.m.store.Step(t.Context(), stepA)
	if err != nil {
		t.Fatalf("read step row: %v", err)
	}
	if row.Agent != "reviewer" || row.Agents != inline {
		t.Fatalf("step row agent %q agents %q, want reviewer and the inline definition", row.Agent, row.Agents)
	}
	r.respawn(t, stepA, observer)

	for i, args := range spawnArgvs(t, r.record) {
		if slices.Contains(args, "--effort") || argValue(t, args, "--agents") != inline ||
			argValue(t, args, "--agent") != "reviewer" {
			t.Fatalf("start %d args = %q, want the inline definition of reviewer", i, args)
		}
	}
}

func TestStepRoleRemoteStepLaunchSpecCarriesAgentAndAgents(t *testing.T) {
	t.Parallel()
	keeper := &stepRoleKeeper{}
	remote := fleethost.New(fleethost.Config{Name: "b", Keeper: keeper})
	r := newStepRoleRig(t, map[string]holderhost.Host{"b": remote})
	r.writeRoles(t, reviewerRole("Check the step's work."))
	step := r.stepOf(stepB, "", "", nil)
	step.Host = "b"
	if err := r.m.StartStep(t.Context(), step); !errors.Is(err, errStepRoleFollowRefused) {
		t.Fatalf("StartStep = %v, want the refused follow", err)
	}

	keeper.mu.Lock()
	defer keeper.mu.Unlock()
	if len(keeper.works) != 1 {
		t.Fatalf("launch Works sent to b = %d, want one", len(keeper.works))
	}
	spec := keeper.works[0].GetLaunch().GetLaunch()
	if spec.GetAgent() != "reviewer" || spec.GetModel() != "" {
		t.Fatalf("LaunchSpec agent %q model %q, want reviewer and no model", spec.GetAgent(), spec.GetModel())
	}
	if !spec.GetStep() || spec.GetEffort() != "low" {
		t.Fatalf("LaunchSpec = %v, want a step at the role's low effort", spec)
	}
	if got := decodeAgents(t, spec.GetAgents()); !reflect.DeepEqual(got, reviewerDefinition("Check the step's work.")) {
		t.Fatalf("LaunchSpec agents = %v, want the role's definition", got)
	}
	checkNoAgentFolderRead(t, r.files)
}

func TestStepRoleReadoptSpecCarriesTheRoleRendering(t *testing.T) {
	t.Parallel()
	r := newStepRoleRig(t, nil)
	r.writeRoles(t, reviewerRole("Check the step's work."))
	observer := newStepRoleObserver()
	if err := r.m.StartStep(t.Context(), r.stepOf(stepA, "", "", observer)); err != nil {
		t.Fatalf("StartStep: %v", err)
	}
	observer.awaitReturn(t)

	spec, err := r.m.readoptSpec(t.Context(), store.EngineRow{ID: stepA, Kind: store.KindStep})
	if err != nil {
		t.Fatalf("readoptSpec: %v", err)
	}
	first := spawnArgvs(t, r.record)[0]
	if spec.agent != "reviewer" || spec.effort != "low" || spec.agents != argValue(t, first, "--agents") {
		t.Fatalf("readopt spec agent %q agents %q, want the start's reviewer definition", spec.agent, spec.agents)
	}
}

func TestInlineRoleRequiresTextEffort(t *testing.T) {
	t.Parallel()
	m := new(Manager)
	step := StepSession{Agent: "reviewer", Agents: `{"reviewer":{"effort":true}}`}
	if _, err := m.stepSpawn(step); !errors.Is(err, ErrBadAgents) {
		t.Fatalf("non-string effort: %v", err)
	}
	step.Agents = `{"reviewer":{"effort":"medium"}}`
	spec, err := m.stepSpawn(step)
	if err != nil || spec.effort != "medium" || spec.agents != step.Agents {
		t.Fatalf("inline effort %q, agents %s, error %v", spec.effort, spec.agents, err)
	}
}

func TestControllerChatGPTRouting(t *testing.T) {
	t.Parallel()
	rig := newStepRoleRig(t, nil)
	rig.writeRoles(t, fullDirectorRole())
	route := filepath.Join(rig.home, ".config", "orrery", "routing.toml")
	if err := os.WriteFile(route, []byte("[models]\n\"chatgpt/test\"=\"gpt-native\""), 0600); err != nil {
		t.Fatal(err)
	}
	step := StepSession{
		Agent:    "reviewer",
		ReadOnly: true,
		Agents:   `{"reviewer":{"model":"chatgpt/test","effort":"low","prompt":"Inspect","disallowedTools":["Bash"]}}`,
	}
	sp, err := rig.m.stepSpawn(step)
	if err != nil || sp.harness != "codex" || sp.model != "gpt-native" || sp.effort != "low" ||
		sp.appendSystemPrompt != "Inspect" ||
		!slices.Equal(sp.disallowedTools, []string{"Bash"}) ||
		!sp.readOnly ||
		sp.agents != "" {
		t.Fatalf("inline policy lost: %+v %v", sp, err)
	}
	sp, err = rig.m.directorSpawn(t.Context(), "id", rig.dir, "claude", "chatgpt/test")
	if err != nil || sp.harness != "codex" || sp.model != "gpt-native" {
		t.Fatalf("director route: %+v %v", sp, err)
	}
}

func TestStoredIntegrationReviewerNativeRoute(t *testing.T) {
	t.Parallel()
	rig := newStepRoleRig(t, nil)
	rig.writeRoles(t, fullDirectorRole())
	route := filepath.Join(rig.home, ".config", "orrery", "routing.toml")
	if err := os.WriteFile(route, []byte("[models]\n\"chatgpt/astra\"=\"gpt-6.3-astra\""), 0600); err != nil {
		t.Fatal(err)
	}
	defaults, err := reviewers.Merge(reviewers.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	var legacy reviewers.Reviewer
	for _, rev := range defaults {
		if rev.Name == "integration" {
			legacy = rev
		}
	}
	legacy.Harness, legacy.Model, legacy.Tools = "", "chatgpt/astra", []string{"Read", "Bash"}
	for _, tc := range []struct {
		name, role                 string
		readOnly, custom, wantList bool
	}{
		{"stored default", "epic-reviewer", true, false, false},
		{"explicit restriction", "epic-reviewer", true, true, true},
		{"writable", "epic-reviewer", false, false, true},
		{"other role", "writer", true, false, true},
	} {
		rev := legacy
		if tc.custom {
			rev.Tools = []string{"Read"}
		}
		agents, renderErr := rev.Agents()
		if renderErr != nil {
			t.Fatal(renderErr)
		}
		step := StepSession{
			Role:     tc.role,
			ReadOnly: tc.readOnly,
			Agent:    rev.AgentName(),
			Agents:   agents,
			Schema:   stepRoleSchema,
		}
		sp, spawnErr := rig.m.stepSpawn(step)
		if spawnErr != nil || sp.harness != "codex" || sp.model != "gpt-6.3-astra" ||
			sp.appendSystemPrompt != rev.Prompt ||
			sp.readOnly != tc.readOnly ||
			sp.schema != step.Schema ||
			(sp.tools != nil) != tc.wantList {
			t.Errorf(
				"%s: harness=%q model=%q tools=%v readOnly=%t error=%v",
				tc.name,
				sp.harness,
				sp.model,
				sp.tools,
				sp.readOnly,
				spawnErr,
			)
		}
	}
}
