package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// Observe main itself. The greeting() check alone cannot detect a difference in presentation.
const terminalCapture = `package main

import (
 "os"
 "path/filepath"
 "testing"
)

func captureTerminal(t *testing.T) {
 dir:=os.Getenv("ORRERY_ARTIFACTS")
 if dir=="" {return}
 f,err:=os.Create(filepath.Join(dir,"terminal.txt"))
 if err!=nil {t.Fatal(err)}
 saved:=os.Stdout
 defer func(){os.Stdout=saved}()
 os.Stdout=f
 main()
 if err:=f.Close();err!=nil {t.Fatal(err)}
}
`

func terminalProject(d *delivery, line string) {
	d.prompt = "Make the CLI match design/terminal.txt. Leave color open."
	d.files["design/terminal.txt"] = "$ greeting\n" + line + "\n"
	d.files["capture_test.go"] = terminalCapture
	d.files["greeting_test.go"] = strings.Replace(
		d.files["greeting_test.go"],
		"if got :=",
		"captureTerminal(t)\n\tif got :=",
		1,
	)
	d.propose = func(ctx context.Context, call director.Call, repo, host string, when time.Time) error {
		return director.ProposeTerminal(ctx, call, repo, host, when, *d.initial.Load(), d.observation)
	}
}

func blueprintDelivery() journeys.Scenario {
	d := newDelivery()
	terminalProject(d, "hello")
	d.participant = d.terminalTurn
	sc := checkedProposal(d, blueprintCommands)
	sc.Name, sc.Smoke = "blueprint-delivery", false
	return sc
}

func blueprintRestart() journeys.Scenario {
	d := newDelivery()
	terminalProject(d, "hello")
	sc := restartReview(d, d.terminalTurn, blueprintCommands)
	sc.Name = "blueprint-restart"
	return sc
}

// Each recipient reads its scenario and pin. Only release and combined
// assessment need the additional output from the retained observation.
func blueprintCommands(events []journeys.Event) map[string]int {
	b := ordinaryCommands(events)
	for _, role := range []string{"planner", "implementer", "verifier", "director"} {
		b[role+"/orrery"] += 2
	}
	b["verifier/orrery"]++
	b["director/orrery"]++
	return b
}

func (d *delivery) terminalReference(t *turn) (string, error) {
	selector := map[string]any{
		"contract": director.ContractID,
		"version":  1,
		"plan":     1,
		"part":     "blueprint",
		"key":      "terminal",
	}
	if t.role != "director" {
		delete(selector, "contract")
		selector["change"] = director.ChangeID
	}
	input, err := json.Marshal(selector)
	if err != nil {
		return "", err
	}
	out, err := t.call(input, ordinaryOrrery, "tool", "plan_get")
	var page struct {
		Blueprint json.RawMessage
		Progress  []struct {
			ID, Definition string
			OwnerObserved  bool
		}
	}
	if err != nil || json.Unmarshal(out, &page) != nil || len(page.Progress) != 2 ||
		page.Progress[0].Definition != "defined" ||
		page.Progress[1].Definition != "open" {
		return "", fmt.Errorf("%s cannot read the agreed demonstration", t.role)
	}
	want := director.Terminal(*d.initial.Load())
	want.Scenarios[0].OwnerJudgment = d.observation
	if page.Progress[0].OwnerObserved != strings.Contains(t.Prompt, observedHello) {
		return "", errors.New("incorrect owner observation progress")
	}
	got := want.ProtoReflect().New().Interface()
	if protojson.Unmarshal(page.Blueprint, got) != nil || !proto.Equal(want, got) {
		return "", errors.New("demonstration changed")
	}
	pin := want.GetReferences()[0]
	selector["part"], selector["reference"] = "reference", 0
	input, err = json.Marshal(selector)
	if err != nil {
		return "", err
	}
	body, err := t.call(input, ordinaryOrrery, "tool", "plan_get")
	if err != nil || strings.TrimSuffix(string(body), "\n") != d.files[pin.GetPath()] {
		return "", fmt.Errorf("%s cannot read pinned example", t.role)
	}
	return strings.TrimPrefix(strings.TrimSuffix(string(body), "\n"), "$ greeting\n"), nil
}

func watchCapture(t *turn) *string {
	var observed string
	t.onRead = func(in, out []byte) {
		var q stepmcp.ProofQuery
		var reply v1.ProofsGetResponse
		if json.Unmarshal(in, &q) == nil && q.Kind == "artifact" && q.Name == "claims/0/terminal.txt" &&
			protojson.Unmarshal(out, &reply) == nil {
			observed = string(reply.GetArtifact())
		}
	}
	return &observed
}

// Same green TestGreeting and release gate. An omitted exclamation mark is
// visible only by comparing the actual CLI transcript with the accepted pin.
func blueprintMismatch() journeys.Scenario {
	d := newDelivery()
	terminalProject(d, "hello!")
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		if t.role == "director" && !strings.Contains(t.Prompt, d.prompt) {
			if strings.Contains(t.Prompt, "verify the combined delivered result.") {
				return "", errors.New("mismatch reached fulfillment")
			}
			return "Correct the missing punctuation before publishing.", nil
		}
		return d.terminalTurn(ctx, t)
	}
	return d.refused("blueprint-mismatch", "agreement")
}

func (d *delivery) terminalTurn(ctx context.Context, t *turn) (string, error) {
	if t.role == "director" && strings.Contains(t.Prompt, d.prompt) {
		return d.standard(ctx, t)
	}
	if !strings.Contains(t.Prompt, "## Accepted Blueprints") || !strings.Contains(t.Prompt, "terminal@1") ||
		!strings.Contains(html.UnescapeString(t.Prompt), `"part":"blueprint"`) {
		return "", fmt.Errorf("%s was not given the accepted demonstration", t.role)
	}
	expected, err := d.terminalReference(t)
	if err != nil {
		return "", err
	}
	switch t.role {
	case "verifier":
		if pubErr := d.noPublication(ctx); pubErr != nil {
			return "", pubErr
		}
		raw, reviewErr := terminalReview(ctx, t, expected)
		if reviewErr != nil {
			return "", reviewErr
		}
		t.Structured = raw
		return string(raw), observeParticipant(t, string(raw))
	case "director":
		observed := watchCapture(t)
		t.beforeJudgment = func() error {
			if *observed != expected {
				return errors.New("combined CLI capture differs from approved example")
			}
			return nil
		}
	}
	return d.standard(ctx, t)
}

func terminalReview(ctx context.Context, t *turn, expected string) ([]byte, error) {
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	observed := watchCapture(t)
	return reviewWithChanges(ctx, t, p, func(call witness.Call, brief ordinaryBrief) ([]ordinaryChallenge, error) {
		checks, err := ordinaryChanges(call, brief)
		if err != nil {
			return nil, err
		}
		if *observed == "" {
			return nil, errors.New("reviewer never received a CLI capture")
		}
		for _, check := range checks {
			if check.Blocking {
				return nil, errors.New("unexpected independent finding before comparison")
			}
		}
		return append(checks, ordinaryChallenge{Source: "agreement", Duty: "conformance",
			Challenge: "Does the program match the example, including punctuation?",
			Finding:   fmt.Sprintf("Terminal r1 shows %q. The candidate printed %q.", expected, *observed),
			Blocking:  *observed != expected}), nil
	})
}
