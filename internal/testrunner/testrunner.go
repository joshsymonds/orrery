// Package testrunner owns the test-runner role: a read-only step that runs one command in a scratch worktree at a
// revision and reports its exit code and output. The contract stage's design_reproduce runs it, so the step's end
// reaches the conversation that asked as any step's does. An agent gate's test runs are node checks of its own step
// instead (see enginehost.stepRun.gateReturned).
package testrunner

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/roles"
)

// Role names the test runner's table in the role file.
const Role = "test_runner"

// fallbackRole names the role used when the role file has no test_runner table.
const fallbackRole = "implementer"

// maxOutput caps the text Output renders, in bytes. The tail is kept.
const maxOutput = 64 << 10

// unreadablePrefix opens the text Output renders for a return that does not decode.
const unreadablePrefix = "unreadable test runner return: "

// Contract is the role text of a test runner, from contract.md.
//
//go:embed contract.md
var Contract string

// Schema is the schema a test runner's return must match, from schema.json.
//
//go:embed schema.json
var Schema string

// Request is one test run: the command to run, and the revision the worktree is checked out at.
type Request struct {
	Command  string
	Revision string
}

// Prompt returns the prompt of a test runner step: Contract, then the command and the revision.
func Prompt(req Request) string {
	return Contract + "\nCommand: " + req.Command + "\nRevision: " + req.Revision + "\n"
}

// Agent returns the agent the test runner role runs under: the name of the role the role file defines for Role, or the
// name of the implementer's role when the role file has no Role table.
func Agent(getenv func(string) string) (string, error) {
	r, err := roles.GetOr(getenv, Role, fallbackRole)
	if err != nil {
		return "", fmt.Errorf("test runner role: %w", err)
	}
	return r.Name, nil
}

// Start returns the start of a test runner step that runs req in repository, under a fresh id and with no labels. The
// step is read-only and scratch, at req.Revision, with Schema and the done value "done", and runs under the agent Agent
// resolves. Its role is test-runner. A role error is returned wrapped, as Agent wraps it.
func Start(getenv func(string) string, repository string, req Request) (enginehost.StepStart, error) {
	agent, err := Agent(getenv)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	return enginehost.StepStart{
		Agent:     agent,
		Prompt:    Prompt(req),
		Schema:    Schema,
		Workspace: repository,
		Revision:  req.Revision,
		ReadOnly:  true,
		Scratch:   true,
		DoneValue: "done",
		Role:      "test-runner",
		Purpose:   "Reproduce at " + req.Revision + ".",
	}, nil
}

// Output keeps the historical exit line for every actual run and for older
// blocked reports with a sentinel exit. A new blocker has no command result.
func Output(result string) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(result), &fields) != nil {
		return tail(unreadablePrefix + result)
	}
	var code int
	var status, summary, output string
	for key, dst := range map[string]any{
		"status": &status, "exit_code": &code, "summary": &summary, "output": &output,
	} {
		if raw, ok := fields[key]; ok && json.Unmarshal(raw, dst) != nil {
			return tail(unreadablePrefix + result)
		}
	}
	if status == "blocked" && fields["exit_code"] == nil {
		return tail("blocked: " + summary)
	}
	return tail(fmt.Sprintf("exit %d: %s\n%s", code, summary, output))
}

// tail returns the last maxOutput bytes of text, or text when it is no longer than that. The cut moves forward past
// any partial character, so the kept text stays valid UTF-8.
func tail(text string) string {
	if len(text) <= maxOutput {
		return text
	}
	text = text[len(text)-maxOutput:]
	for text != "" && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	return text
}
