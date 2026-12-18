package suite

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
	"github.com/joshsymonds/orrery/internal/journeys/project"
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
)

// The events a legacy reviewer case records. Data is the JSON of the type beside each.
const (
	legacyTurnEvent = "legacy-turn"     // peer, legacyTurn: the reviewer's Codex turn
	legacyDiffEvent = "legacy-diff"     // observer, legacyDiff: the reviewed range diffed outside the step
	legacyReadEvent = "legacy-readback" // director, legacyRead: step_status and step_result of the reviewer step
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
// model_reasoning_effort settings, whether features.shell_tool=false was set and whether the orrery MCP server is
// required.
type legacyStartup struct {
	Sandbox, Approval, Effort string
	ShellOff, MCP             bool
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
// the reviewer step has ended, calls Observe from its actor after that, and ends its actor once Done matches.
type legacyCase struct {
	variant legacyVariant
	Files   map[string]string
}

func newLegacyCase(v legacyVariant) legacyCase {
	return legacyCase{variant: v, Files: project.Files()}
}

// Install writes legacyRouting as the world's routing.toml beside its role file. Neither may exist yet.
func (c legacyCase) Install() error {
	return errors.New("legacy reviewer: Install not implemented")
}

// Review answers the reviewer's turn: it runs `git diff BASE REVISION` for the range the prompt names, in the step's
// own worktree, and returns a done verdict with one holding result per assertion, citing the diff.
func (c legacyCase) Review(_ journeys.Recorder, _ *turn) (string, error) {
	return "", errors.New("legacy reviewer: Review not implemented")
}

// ReadBack reads the reviewer step through step_status and, unless it failed, step_result's results field.
func (c legacyCase) ReadBack(_ journeys.Recorder, _ *turn, _ string) error {
	return errors.New("legacy reviewer: ReadBack not implemented")
}

// Observe diffs the reviewed range in repo, the observer's own checkout, as the reviewer's prompt named it.
func (c legacyCase) Observe(_ context.Context, _ journeys.Recorder, _ string) error {
	return errors.New("legacy reviewer: Observe not implemented")
}

// Done matches the event after which the case has everything its verdict reads.
func (c legacyCase) Done(journeys.Event) bool {
	return false
}

func legacyRequired(legacyVariant) []string {
	return nil
}

func legacyVerdict([]journeys.Event, legacyVariant) []journeys.Check {
	return nil
}

// legacyRoute returns one routing case per variant. deliver builds the delivery world that carries c; legacyRoute
// keeps its setup, actor and cleanup and gives the case its own name, routing group, required checks and verdict.
func legacyRoute(deliver func(legacyCase) journeys.Scenario) []journeys.Scenario {
	_ = deliver
	return nil
}
