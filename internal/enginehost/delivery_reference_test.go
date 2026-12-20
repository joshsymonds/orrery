package enginehost

import (
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Each revision lives on a separate branch from main, so keeping the latest
// commit alone cannot make a historical read pass.
func referenceAgreement(t *testing.T, repo string, revision uint32, text string) *enginev1.EpicContract {
	t.Helper()
	body := contractTestBody(repo)
	stepGitTestRun(t, repo, "switch", "-c", text)
	commit := stepGitTestCommit(t, repo, map[string]string{"screen.txt": text})
	stepGitTestRun(t, repo, "switch", "main")
	body.Blueprints = []*enginev1.DesignBlueprint{{
		Id: "screen", Title: "Display", Revision: revision,
		References: []*enginev1.EvidenceSource{{Commit: commit, Path: "screen.txt"}, {Commit: commit, Path: "README"}},
		Scenarios: []*enginev1.BlueprintScenario{{
			Id: "open", Stimulus: "Open", Expected: text, Requirements: []string{"R1"},
		}},
	}}
	return body
}

func proposedReference(t *testing.T, f deliveryFixture) string {
	t.Helper()
	repo := f.proposal.Proposed.Changes[0].Repository
	body := referenceAgreement(t, repo, 1, "original")
	version, err := contractVersionOf(
		epicServiceID,
		body,
		nil,
		"Display",
		contractTestHeadless,
		contractTestAt().Unix(),
	)
	if err != nil {
		t.Fatal(err)
	}
	version.Version = 2
	if err = f.store.ReviseContract(t.Context(), epicServiceID, version); err != nil {
		t.Fatal(err)
	}
	f.proposal.Version = version.Version
	return repo
}

func pruneReferences(t *testing.T, repo string, branches ...string) {
	t.Helper()
	stepGitTestRun(t, repo, append([]string{"branch", "-D"}, branches...)...)
	stepGitTestRun(t, repo, "reflog", "expire", "--expire=now", "--all")
	stepGitTestRun(t, repo, "gc", "--prune=now")
}

func checkReference(t *testing.T, f deliveryFixture, version int64, want string) {
	t.Helper()
	file, err := f.client.Get(t.Context(), connect.NewRequest(&v1.DeliveryGetRequest{
		Contract: epicServiceID, Version: version,
		Reference: &v1.DeliveryGetRequest_Reference{Blueprint: "screen", Index: new(uint32)},
	}))
	if err != nil {
		t.Errorf("version %d after prune: %v", version, err)
	} else if got := string(file.Msg.GetReference()); got != want {
		t.Errorf("version %d after prune: got %q, want %q", version, got, want)
	}
}

func TestDeliveryKeepsAcceptedReferences(t *testing.T) {
	f := newDeliveryFixture(t, false)
	repo := proposedReference(t, f)
	active := f.begin(t)
	for i, text := range []string{"revised", "answered"} {
		body, err := protojson.Marshal(referenceAgreement(t, repo, uint32(i+2), text))
		if err != nil {
			t.Fatal(err)
		}
		req := &v1.DeliveryDecideRequest{
			Contract: epicServiceID, Version: active.Version, Plan: active.Plan.Revision,
			Action: "revise", Body: string(body), Reason: "Update the display",
		}
		if i == 1 {
			req.Action = "ask"
			ask := connect.NewRequest(req)
			headlessCaller(ask.Header())
			pending, askErr := f.client.Decide(t.Context(), ask)
			if askErr != nil {
				t.Fatal(askErr)
			}
			req.Action, req.PendingSeq, req.Body = "accept", pending.Msg.Record.PendingSeq, ""
		}
		accepted, err := f.owner.Decide(t.Context(), connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		active = accepted.Msg.Record
		if active.OwnerVersion != active.Version || active.OwnerBody != active.Body {
			t.Fatal("owner baseline did not advance")
		}
	}
	pruneReferences(t, repo, "original", "revised", "answered")
	checkReference(t, f, 2, "original")
	checkReference(t, f, 3, "revised")
	checkReference(t, f, 4, "answered")
}

func TestDeliveryRefusesLostReferences(t *testing.T) {
	t.Run("begin", func(t *testing.T) {
		f := newDeliveryFixture(t, false)
		repo := proposedReference(t, f)
		begin := f.plan(t)
		pruneReferences(t, repo, "original")
		_, err := f.owner.Decide(t.Context(), connect.NewRequest(begin))
		if connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("begin after prune: %v", err)
		}
		f.stillProposed(t)
	})
	t.Run("answer", func(t *testing.T) {
		f := newDeliveryFixture(t, false)
		active := f.begin(t)
		repo := f.proposal.Proposed.Changes[0].Repository
		body, err := protojson.Marshal(referenceAgreement(t, repo, 1, "pending"))
		if err != nil {
			t.Fatal(err)
		}
		ask := connect.NewRequest(&v1.DeliveryDecideRequest{
			Contract: epicServiceID, Version: active.Version, Plan: active.Plan.Revision,
			Action: "ask", Body: string(body), Reason: "Add the display",
		})
		headlessCaller(ask.Header())
		pending, err := f.client.Decide(t.Context(), ask)
		if err != nil {
			t.Fatal(err)
		}
		pruneReferences(t, repo, "pending")
		answer := connect.NewRequest(&v1.DeliveryDecideRequest{
			Contract: epicServiceID, Version: active.Version, Plan: active.Plan.Revision,
			Action: "accept", PendingSeq: pending.Msg.Record.PendingSeq, Reason: "Add the display",
		})
		if _, err = f.owner.Decide(t.Context(), answer); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("answer after prune: %v", err)
		}
		got, err := f.store.Delivery(t.Context(), &v1.DeliveryGetRequest{Contract: epicServiceID})
		if err != nil || got.PendingSeq != answer.Msg.PendingSeq || got.OwnerBody != active.OwnerBody ||
			got.Version != active.Version {
			t.Fatalf("lost proposal or changed baseline: %v, %v", got, err)
		}
	})
}

func TestDeliveryRefusesUnwritableKeepRef(t *testing.T) {
	f := newDeliveryFixture(t, false)
	repo := proposedReference(t, f)
	begin := f.plan(t)
	// A conflicting ref prevents Git from creating the keep namespace.
	stepGitTestRun(t, repo, "update-ref", "refs/orrery/blueprints", "main")
	_, err := f.owner.Decide(t.Context(), connect.NewRequest(begin))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("begin without durable refs: %v", err)
	}
	f.stillProposed(t)
}

func TestDeliveryKeepRefDoesNotFollowSymbolicRefsOrRunHooks(t *testing.T) {
	f := newDeliveryFixture(t, false)
	repo := proposedReference(t, f)
	begin := f.plan(t)
	main := stepGitTestRun(t, repo, "rev-parse", "main")
	commit := stepGitTestRun(t, repo, "rev-parse", "original")
	keep := "refs/orrery/blueprints/" + commit
	stepGitTestRun(t, repo, "symbolic-ref", keep, "refs/heads/main")
	hook := filepath.Join(repo, ".git", "hooks", "reference-transaction")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Decide(t.Context(), connect.NewRequest(begin)); err != nil {
		t.Fatal(err)
	}
	if got := stepGitTestRun(t, repo, "rev-parse", "main"); got != main {
		t.Fatalf("main changed to %s", got)
	}
	if got := stepGitTestRun(t, repo, "rev-parse", keep); got != commit {
		t.Fatalf("keep ref points to %s", got)
	}
}
