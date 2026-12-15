package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type inventoryProbe struct {
	*stageProbe
	answerJSON string
	recipient  string
	ready      chan struct{}
}

func (p *inventoryProbe) ReadProofs(
	ctx context.Context,
	a proof.Access,
	q *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	if q.Snapshot == "" {
		p.recipient = a.PromptSession
	}
	if p.recipient == "" || p.recipient == a.Principal.ID || a.PromptSession != p.recipient {
		return nil, proof.ErrStale
	}
	return p.stageProbe.ReadProofs(ctx, a, q)
}

func (p *inventoryProbe) Start(ctx context.Context, start StepStart) (string, error) {
	if start.ID != p.recipient {
		return "", proof.ErrForbidden
	}
	if p.ready != nil {
		select {
		case <-p.ready:
		case <-time.After(10 * time.Second):
			return "", proof.ErrUnavailable
		}
	}
	id, err := p.stageProbe.Start(ctx, start)
	p.answer = p.answerJSON
	return id, err
}

func TestSelectionInventoryRestart(t *testing.T) {
	t.Parallel()
	replay := newProofReplay()
	probe := &inventoryProbe{
		stageProbe: &stageProbe{offers: map[string]proof.RunAuthority{}},
		answerJSON: `{"status":"done","reason":"reviewed inventory","uncertainties":[],"choices":[{"index":2,"action":"run","reason":"second reason","uncertainties":[],"basis":"","observation":""},{"index":1,"action":"run","reason":"first reason","uncertainties":[],"basis":"","observation":""}]}`,
	}
	replay.host.Services.Model = ProofModel{
		Steps:  probe,
		Reader: probe,
		Access: replay.auth.Access,
		Start:  StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
	}
	activation, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "yes", Node: "sync", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	key := proof.StageKey{Activation: activation, Stage: "sync"}
	in := StageInventory{
		Binding: proof.StageBinding{Stage: key.Stage, Scope: proof.Scope{Phases: []string{"green"}}},
		Members: []StageMember{stageFixture("first", replay), stageFixture("second", replay)},
	}
	driver := ProofStageDriver{Runs: replay.host, Scheduler: probe}
	out, err := driver.Drive(t.Context(), replay.auth, key, in)
	if err != nil || len(probe.prompts) != 1 || len(probe.offers) != 2 {
		t.Fatalf(
			"want one judgment, two independent offers: prompts=%d offers=%d err=%v",
			len(probe.prompts),
			len(probe.offers),
			err,
		)
	}
	if out[0].Choice.Reason != "first reason" || out[1].Choice.Reason != "second reason" {
		t.Fatalf("misbound choices: %v", out)
	}
	if !strings.Contains(probe.prompts[0], "second-exp") {
		t.Fatal("missing inspection index")
	}
	delete(replay.filed, "second/select")
	probe.ready = make(chan struct{}, 1)
	probe.answerJSON = `{"status":"done","action":"run","reason":"recovered second","observation":"","basis":"","uncertainties":[]}`
	if _, err = driver.Drive(
		t.Context(),
		replay.auth,
		key,
		in,
	); err != nil || len(probe.prompts) != 2 ||
		strings.Contains(probe.prompts[1], "first-exp") {
		t.Fatalf("recovery repeated prior selection: %d %v", len(probe.prompts), err)
	}
	probe.ready = nil
	if _, err = driver.Drive(t.Context(), replay.auth, key, in); err != nil || len(probe.prompts) != 2 {
		t.Fatalf("duplicate wake: %d %v", len(probe.prompts), err)
	}
	replay.filed["first/select"].Actor = "other"
	if _, err = driver.Drive(t.Context(), replay.auth, key, in); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("accepted changed actor: %v", err)
	}
}

func (p *inventoryProbe) Offer(
	ctx context.Context,
	a proof.RunAuthority,
	sets []proof.MemberSet,
) ([]proof.RunWork, error) {
	if p.ready != nil && sets[0].RequestID == "first" {
		p.ready <- struct{}{}
	}
	return p.stageProbe.Offer(ctx, a, sets)
}

func TestSelectionInventoryScale(t *testing.T) {
	t.Parallel()
	replay := newProofReplay()
	probe := &inventoryProbe{stageProbe: &stageProbe{offers: map[string]proof.RunAuthority{}}}
	replay.host.Services.Model = ProofModel{
		Steps:  probe,
		Reader: probe,
		Access: replay.auth.Access,
		Start:  StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
	}
	activation, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "yes", Node: "sync", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	key := proof.StageKey{Activation: activation, Stage: "sync"}
	in := StageInventory{Binding: proof.StageBinding{Stage: key.Stage, Scope: proof.Scope{Phases: []string{"green"}}}}
	answer := proofAnswer{Status: "done", Reason: "compare", Uncertainties: []string{}}
	for i := range 64 {
		id := fmt.Sprintf("%s/test-%d", key.Key(), i)
		in.Members = append(in.Members, stageFixture(id, replay))
		if i != 1 {
			answer.Choices = append(
				answer.Choices,
				indexedChoice{Index: i + 1, Action: "run", Reason: id, Uncertainties: []string{}},
			)
		}
	}
	for _, index := range []int{0, 1, 65} {
		answer.Choices = append(
			answer.Choices,
			indexedChoice{
				Index:         index,
				Action:        "reuse",
				Reason:        "ambiguous",
				Observation:   "obs",
				Basis:         "same",
				Uncertainties: []string{},
			},
		)
	}
	raw, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	probe.answerJSON = string(raw)
	driver := ProofStageDriver{Runs: replay.host, Scheduler: probe}
	out, err := driver.Drive(t.Context(), replay.auth, key, in)
	if err != nil || len(probe.prompts) != 1 || len(probe.offers) != 64 || len(replay.filed) != 64 {
		t.Fatalf(
			"prompts %d offers %d records %d err %v",
			len(probe.prompts),
			len(probe.offers),
			len(replay.filed),
			err,
		)
	}
	for i, row := range out {
		if (row.Gap != "") != (i < 2) || row.Choice.Action != "run" ||
			i >= 2 && row.Choice.Reason != in.Members[i].Obligation.Id {
			t.Fatalf("row %d: %v", i, row)
		}
	}
	t.Logf("64 selections, %d prompt bytes", len(probe.prompts[0]))
}
