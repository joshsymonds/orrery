package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

func proofJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeProofInput(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path+".tmp", data, 0400); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
}

type proofFixture struct {
	authority            proofAuthority
	generation           ProofGeneration
	session              OperatorSession
	safety               ProofSafety
	plan, record         []byte
	planPath, recordPath string
	key                  fleetproof.Occurrence
	chain                []enginehost.ProofProcess
}

func newProofFixture(t *testing.T) *proofFixture {
	t.Helper()
	policy := newPolicyFixture(t, true)
	dir := t.TempDir()
	root := filepath.Join(dir, "fleet-authority")
	for _, path := range []string{root, filepath.Join(dir, "holders")} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	db := filepath.Join(dir, "store.db")
	st := openPaneStore(t, db)
	project := policy.d.Projects[0]
	policyDelivery(t, st, db, project.Release)
	now := time.Unix(100, 0)
	fresh := fleet.Freshness{Authenticated: true, ObservedAt: now, ValidUntil: now.Add(time.Minute)}
	f := &proofFixture{
		planPath: filepath.Join(root, "proof-plans.json"),
		key:      fleetproof.Occurrence{ExerciseID: "exercise", WorkloadID: "print", RequestID: policy.req.RequestId},
	}
	f.chain = []enginehost.ProofProcess{{PID: 31, Start: 200}, {PID: 12, Start: 150}, {PID: 1, Start: 1}}
	f.session = OperatorSession{
		Controller: "controller",
		ID:         "login",
		Operator:   f.chain[0],
		Lineage:    f.chain,
		Complete:   true,
		Freshness:  fresh,
	}
	f.plan = proofJSON(
		t,
		[]privateProgram{
			{
				ScenarioID: "scenario",
				ExerciseID: f.key.ExerciseID,
				Program:    fleetproof.Program{Command: f.key.WorkloadID},
				Requests:   map[string]string{f.key.WorkloadID: f.key.RequestID},
			},
		},
	)
	writeProofInput(t, f.planPath, f.plan)
	secret := bytes.Repeat([]byte{3}, 32)
	writeProofInput(t, filepath.Join(root, "proof-alias.key"), secret)
	digest, err := fleetinstall.RequestSHA256(policy.req)
	if err != nil {
		t.Fatal(err)
	}
	approved := approvedOccurrence{
		RequestSHA256: digest,
		PolicySHA256:  policyHash("policy"),
		Occurrence: fleetinstall.Occurrence{
			Checkout: policy.job.Binding.Checkout,
			Source:   policy.job.Source,
			Limits:   project.Rules[0].Limits,
		},
	}
	f.record = proofJSON(t, approved)
	f.recordPath = filepath.Join(root, "work-"+digest+".json")
	writeProofInput(t, f.recordPath, f.record)
	release := fleetinstall.RuntimeRelease{Commit: policy.runtime.Commit, DescriptorSHA256: policyHash("deployment")}
	readers := &productionReaders{
		root:     root,
		accepted: acceptedRelease{Runtime: release, PolicySHA256: approved.PolicySHA256},
	}
	writeProofInput(t, filepath.Join(root, "release.json"), proofJSON(t, readers.accepted))
	f.generation = ProofGeneration{
		Generation:       1,
		Commit:           release.Commit,
		DescriptorSHA256: release.DescriptorSHA256,
		Freshness:        fresh,
		PlansSHA256:      proofHash(f.plan),
		KeySHA256:        proofHash(secret),
		Changes:          []store.FleetRelease{project.Release},
		Workloads: []ProofMeasurement{
			{
				ScenarioID: "scenario",
				WorkloadID: f.key.WorkloadID,
				Request:    policy.req, ExerciseID: f.key.ExerciseID,
				Slot:           "slot",
				ProjectID:      "project",
				WorktreeSHA256: policyHash("tree"),
				InputSHA256:    policyHash("input"),
				ApprovalSHA256: proofHash(proofJSON(t, approved.Occurrence)),
			},
		},
	}
	f.safety = ProofSafety{
		Generation:     1,
		Occurrence:     f.key,
		RequestSHA256:  digest,
		GameFree:       true,
		LossAuthorized: true,
		HourlyUSD:      1,
		Freshness:      fresh,
	}
	f.authority = proofAuthority{
		state: ControllerState{
			FleetInstallation: enginehost.FleetInstallation{
				Controller: f.session.Controller,
				Store:      st,
				Clock:      heldClock{at: now},
				StateDir:   dir,
			},
		},
		release:  readers.release,
		approval: readers.approval,
		reader: releaseReader{
			ReleasePolicy: ReleasePolicy{
				Store: st,
				Origin: func(context.Context, string) (fleet.Authority, hostexec.Host, error) {
					return project.Origin, policy.host, nil
				},
				Deployment: func(context.Context) (fleetinstall.PolicyDeployment, string, error) {
					return policy.d, release.Commit, nil
				},
			},
			runtime: func(context.Context, string) (fleetinstall.Runtime, error) { return policy.runtime, nil },
		},
		inputs: ProofInputs{
			Installed: func(context.Context) (ProofGeneration, error) { return f.generation, nil },
			Session:   func(context.Context, enginehost.ProofProcess) (OperatorSession, error) { return f.session, nil },
			Safety:    func(context.Context, fleetproof.Occurrence, string) (ProofSafety, error) { return f.safety, nil },
		},
	}
	return f
}

func TestFleetR12_ProofAuthority(t *testing.T) {
	ctx := t.Context()
	f := newProofFixture(t)
	var ports ProofServicePorts
	if err := f.authority.install(ctx, &ports); err != nil {
		t.Fatal(err)
	}
	req := f.generation.Workloads[0].Request
	scenario := ports.Plans[0].Scenario
	rows, err := f.authority.state.Store.Grants(ctx)
	if err != nil {
		t.Fatal(err)
	}
	approvals, refusals := 0, 0
	refuse := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("expected refusal")
		}
		refusals++
	}
	access := func() error {
		_, err := ports.Access(ctx, f.chain, rows)
		return err
	}
	t.Run("operator", func(t *testing.T) {
		operator, err := ports.Access(ctx, f.chain, rows)
		if err != nil || !operator.Complete || operator.InsideWork || operator.Operator != f.chain[0] {
			t.Fatal("operator not authenticated")
		}
		approval, err := ports.Approve(ctx, f.key, req)
		if err != nil || !approval.GameFree || !approval.PolicyApproved || !approval.LossAuthorized ||
			approval.HourlyUSD == nil ||
			*approval.HourlyUSD != f.safety.HourlyUSD {
			t.Fatal("missing checked approval")
		}
		approvals++
		f.session.ID = ""
		refuse(t, access())
		f.session.ID = "login"
	})
	t.Run("inside-work", func(t *testing.T) {
		f.session.Steps = map[string]enginehost.ProofProcess{"step": f.chain[1]}
		refuse(t, access())
		f.session.Steps = nil
		f.session.Complete = false
		refuse(t, access())
		f.session.Complete = true
	})
	t.Run("detached", func(t *testing.T) {
		f.session.Detached = f.chain[:1]
		refuse(t, access())
		f.session.Detached = nil
		dir := filepath.Join(f.authority.state.StateDir, "holders", "detached")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := holder.WritePids(
			filepath.Join(dir, holder.PidsName),
			holder.Pids{Holder: 23, HolderStart: "120", Child: 12, ChildStart: "150"},
		); err != nil {
			t.Fatal(err)
		}
		refuse(t, access())
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("recycled-pid", func(t *testing.T) {
		f.session.Operator.Start++
		refuse(t, access())
		f.session.Operator = f.chain[0]
		f.session.Lineage = f.chain[:1]
		refuse(t, access())
		f.session.Lineage = f.chain
	})
	t.Run("stale-deployment", func(t *testing.T) {
		f.generation.Generation++
		_, err := ports.Deployment.Current(ctx, scenario.Ref)
		refuse(t, err)
		f.generation.Generation--
	})
	t.Run("substituted-plan", func(t *testing.T) {
		writeProofInput(t, f.planPath, bytes.ReplaceAll(f.plan, []byte("print"), []byte("other")))
		_, err := ports.Deployment.Current(ctx, scenario.Ref)
		refuse(t, err)
		writeProofInput(t, f.planPath, f.plan)
	})
	t.Run("approval-change", func(t *testing.T) {
		f.safety.LossAuthorized = false
		_, err := ports.Approve(ctx, f.key, req)
		refuse(t, err)
		f.safety.LossAuthorized = true
		writeProofInput(t, f.recordPath, bytes.ReplaceAll(f.record, []byte("page"), []byte("other")))
		_, err = ports.Approve(ctx, f.key, req)
		refuse(t, err)
		writeProofInput(t, f.recordPath, f.record)
	})
	t.Run("stamped-occurrence", func(t *testing.T) {
		stamped := proto.CloneOf(req)
		stamped.Arrived.Seconds++
		digest, err := fleetinstall.RequestSHA256(stamped)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ports.Approve(ctx, f.key, stamped)
		refuse(t, err)
		original := f.safety
		f.safety.RequestSHA256 = digest
		if _, err = ports.Approve(ctx, f.key, stamped); err != nil {
			t.Fatal("approved arrival rejected")
		}
		approvals++
		stamped.Argv[0] = "changed"
		f.safety.RequestSHA256, err = fleetinstall.RequestSHA256(stamped)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ports.Approve(ctx, f.key, stamped)
		refuse(t, err)
		f.safety = original
	})
	t.Run("release-journal", func(t *testing.T) {
		next := f.authority
		next.generation = ""
		change := f.generation.Changes[0]
		f.generation.Changes[0].Version++
		refuse(t, next.install(ctx, &ProofServicePorts{}))
		f.generation.Changes[0] = change
	})
	t.Run("private-key", func(t *testing.T) {
		path := filepath.Join(filepath.Dir(f.planPath), "proof-alias.key")
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		_, err := ports.Deployment.Current(ctx, scenario.Ref)
		refuse(t, err)
		if err := os.Chmod(path, 0400); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("restart", func(t *testing.T) {
		next := f.authority
		next.generation = ""
		var restarted ProofServicePorts
		if err := next.install(ctx, &restarted); err != nil {
			t.Fatal(err)
		}
		current, err := restarted.Deployment.Current(ctx, scenario.Ref)
		if err != nil || !proto.Equal(current, scenario.Tuple) || restarted.AliasKey != ports.AliasKey ||
			restarted.AliasKey == [32]byte{} {
			t.Fatal("restart changed installation")
		}
		if _, err = restarted.Approve(ctx, f.key, req); err != nil {
			t.Fatal(err)
		}
		approvals++
	})
	if approvals != 3 || refusals != 15 {
		t.Fatalf("approvals=%d refusals=%d", approvals, refusals)
	}
	t.Logf("checked approvals=%d refusals=%d", approvals, refusals)
}
