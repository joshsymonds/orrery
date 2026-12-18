// Package workflow scripts the model participants of the delivery journey: the planner that plans one task, the writer
// that edits and commits it, and the task-stage reviewer that inspects the actual diff. Each script answers with the
// structured return its production role is held to: planner.Schema, build.ImplementerSchema and gates.VerdictSchema.
//
// The project is a tiny Go module, journey.local/greeting, that prints greeting() and a newline. Its greeting.go
// returns "before" and its TestGreeting expects "hello". The scripts read and change the project only through a Call,
// which the caller runs in the participant's own working directory, so no script reaches a host or the fixture.
package workflow

import "errors"

// Call runs argv in the participant's working directory with input on its stdin and returns its stdout. An argv that
// fails is an error.
type Call func(input []byte, argv ...string) ([]byte, error)

// The plan's names. The fixture defines each: Requirement on the Design, Gate as a command gate in the project, Writer
// as an eligible writer profile and Judge as a role.
const (
	// Requirement is the Design's one Requirement, which the task claims.
	Requirement = "R1"
	// Gate is the project's command gate the task names.
	Gate = "check"
	// Writer is the writer profile the planner chooses: implementer, the role the builder has always run a task's
	// writer under, offered as a profile by its writer_guide.
	Writer = "implementer"
	// Judge is the role that judges the task's red and green runs.
	Judge = "judge"
	// GreetingFile is the file the task owns and the writer overwrites.
	GreetingFile = "greeting.go"
	// TestFile holds TestGreeting, the task's named Go test.
	TestFile = "greeting_test.go"
	// TestName is the named Go test the task's evidence runs.
	TestName = "TestGreeting"
)

// The project's files at its first commit, by name: go.mod, main.go, GreetingFile and TestFile.
const (
	GoMod = "module journey.local/greeting\n\ngo 1.22\n"
	Main  = `package main

import "fmt"

func main() {
	fmt.Println(greeting())
}
`
	Greeting = `package main

func greeting() string {
	return "before"
}
`
	Test = `package main

import "testing"

func TestGreeting(t *testing.T) {
	if got := greeting(); got != "hello" {
		t.Fatalf("greeting() = %q, want %q", got, "hello")
	}
}
`
)

// Fixed is GreetingFile as the delivery leaves it: greeting returns "hello".
const Fixed = `package main

func greeting() string {
	return "hello"
}
`

// errUnwritten is every script's answer until it is written.
var errUnwritten = errors.New("workflow: not written")

// Planner returns the planner turn's return: outcome work with one task that claims Requirement, owns GreetingFile,
// names Gate, chooses Writer with its reason, and proves itself by TestName in TestFile, judged by Judge.
func Planner() ([]byte, error) {
	return nil, errUnwritten
}

// Write is the writer's turn. It checks that the working tree is clean and that GreetingFile at HEAD returns "before",
// then overwrites GreetingFile with fixed, commits it and returns a done implementer return naming the commit. It does
// not judge fixed: the reviewer and the proofs do. A start other than the one the project begins with is an error, with
// nothing written.
func Write(call Call, fixed string) ([]byte, error) {
	_, _ = call, fixed
	return nil, errUnwritten
}

// Review is the task-stage reviewer's turn on the change from base to commit, under a gate of assertions assertions. It
// reads the actual diff and the commit's GreetingFile. When the diff changes GreetingFile alone and its greeting returns
// "hello", every assertion holds. Otherwise the first assertion, the change does what the task asked, fails with one
// finding and the others hold. Either verdict is done.
func Review(call Call, base, commit string, assertions int) ([]byte, error) {
	_, _, _, _ = call, base, commit, assertions
	return nil, errUnwritten
}
