package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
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
	d.files["greeting_test.go"] = strings.Replace(d.files["greeting_test.go"], "if got :=", "captureTerminal(t)\n\tif got :=", 1)
	d.propose = func(ctx context.Context, call director.Call, repo, host string, when time.Time) error {
		return director.ProposeTerminal(ctx, call, repo, host, when, *d.initial.Load())
	}
}

func blueprintDelivery() journeys.Scenario {
	d := newDelivery()
	terminalProject(d, "hello")
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		if t.role == "director" && strings.Contains(t.Prompt, d.prompt) {
			return d.standard(ctx, t)
		}
		expected, err := d.terminalReference(t)
		if err != nil {
			return "", err
		}
		observed := watchCapture(t)
		reply, err := d.standard(ctx, t)
		if err == nil && (t.role == "verifier" || t.role == "director") && *observed != expected {
			return "", fmt.Errorf("%s did not compare retained CLI output", t.role)
		}
		return reply, err
	}
	sc := checkedProposal(d, func(events []journeys.Event) map[string]int {
		b := ordinaryCommands(events)
		for _, role := range []string{"planner", "implementer", "verifier", "director"} {
			b[role+"/orrery"] += 2
		}
		b["verifier/orrery"]++
		b["director/orrery"]++
		return b
	})
	sc.Name, sc.Smoke = "blueprint-delivery", false
	return sc
}

func (d *delivery) terminalReference(t *turn) (string, error) {
	selector := map[string]any{"contract": director.ContractID, "version": 1, "plan": 1, "part": "blueprint", "key": "terminal"}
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
		Progress  []struct{ ID, Definition string }
	}
	if err != nil || json.Unmarshal(out, &page) != nil || len(page.Progress) != 2 || page.Progress[0].Definition != "defined" || page.Progress[1].Definition != "open" {
		return "", fmt.Errorf("%s cannot read the agreed demonstration", t.role)
	}
	want := director.Terminal(*d.initial.Load())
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
		if json.Unmarshal(in, &q) == nil && q.Kind == "artifact" && q.Name == "claims/0/terminal.txt" && protojson.Unmarshal(out, &reply) == nil {
			observed = string(reply.GetArtifact())
		}
	}
	return &observed
}
