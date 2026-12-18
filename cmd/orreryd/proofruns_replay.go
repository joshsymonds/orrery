//go:build proofreplay

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testreport"
)

func init() {
	if len(os.Args) == 3 && os.Args[1] == "--proof-replay" {
		if err := runProofReplay(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

type replayHost struct {
	sessionHost
	root      string
	clk       clock.Clock
	auth      proof.RunAuthority
	inventory *v1.ProofRecord_Manifest
	broker    *grants.Broker
	admission chan string
	filing    chan struct{}
}

func runProofReplay(root string) (err error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clk, err := clock.OpenDriven(filepath.Join(root, "clock"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, clk.Close()) }()
	st, err := store.Open(ctx, filepath.Join(root, "orrery.db"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	r := &replayHost{root: root, clk: clk, admission: make(chan string), filing: make(chan struct{})}
	r.auth = proof.RunAuthority{Access: enginehost.ProofRunAccess(st, "writer"), Isolation: root}
	r.inventory = new(v1.ProofRecord_Manifest)
	if err := r.load("inventory", r.inventory); err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	cfg := enginehost.RuledControllerConfig{
		Broker: grants.Config{
			Host:        replayOrigin,
			Store:       st,
			Clock:       clk,
			HolderAlive: func(string) bool { return true },
		},
		Ingress: enginehost.FleetIngress{
			Binder:  r,
			Resolve: r.resolve,
			Reoffer: func(_ context.Context, retry enginehost.FleetRetry) (fleet.AttemptFence, error) {
				if retry.Cause != "rerun" {
					return fleet.AttemptFence{}, fmt.Errorf("unexpected reoffer %s", retry.Cause)
				}
				return retry.Attempt, nil
			},
		},
		Driver:    enginehost.FleetWardenConfig{Logger: logger, Rulings: &enginehost.FleetRulingConfig{Judge: r.judge}},
		Inventory: r.machines,
	}
	ctrl, err := enginehost.OpenRuledController(ctx, cfg)
	if err != nil {
		return err
	}
	defer ctrl.Close()
	r.broker = ctrl.Broker
	r.pools = ctrl.Managed
	// Only the isolated fixture origin may resolve to this machine.
	origin, err := hostexec.LocalHosts().Host(replayOrigin)
	if err != nil {
		return fmt.Errorf("resolve replay origin: %w", err)
	}
	r.captures = enginehost.NewCaptures(
		enginehost.CapturesConfig{
			Store:        st,
			Steps:        ctrl.Steps,
			Hosts:        hostexec.Map{replayOrigin: origin},
			Controller:   replayOrigin,
			Pools:        ctrl.Managed,
			Environ:      os.Environ(),
			StateDir:     root,
			GateStateDir: filepath.Join(root, "gates"),
			Logger:       logger,
			Now:          clk.Now,
			Live:         ctrl.Live,
		},
	)
	defer r.captures.Close()
	if err := r.captures.Resume(ctx); err != nil {
		return err
	}
	return r.control(ctx, st)
}

func (r *replayHost) load(id string, msg proto.Message) error {
	if filepath.Base(id) != id {
		return proof.ErrInvalid
	}
	data, err := os.ReadFile(filepath.Join(r.root, id))
	if err != nil {
		return err
	}
	return proto.Unmarshal(data, msg)
}

func (r *replayHost) control(ctx context.Context, st *store.Store) error {
	var drivers sync.WaitGroup
	done := make(chan struct{})
	drivers.Go(func() {
		err := r.StartProofRuns(ctx, st, r.recipe, proof.InspectInputs(r.inspect), proof.RespondFunc(r.answer), r.auth)
		r.reply("resume", err)
		close(done)
	})
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		line := scanner.Text()
		switch line {
		case "admit", "hold":
			r.admission <- line
		case "stop", "loss":
			page, err := r.broker.Snapshot(ctx, 0)
			if err != nil {
				return err
			}
			if len(page.Running) != 1 {
				return proof.ErrConflict
			}
			grant := page.Running[0].Use.Attempt.GrantID
			if line == "loss" {
				// Reproduce a pending recovery wake from a stale ruling. The
				// broker arms only its earliest timer, even if later looks commit.
				if err := r.broker.Raise(ctx, fleet.Reason{
					Lane: fleet.Distress, Cause: "fleet ruling recovery",
					Explanation: "earlier recovery during loss replay", Due: r.clk.Now().Add(5 * time.Second),
				}); err != nil {
					return fmt.Errorf("schedule recovery: %w", err)
				}
				r.broker.MachineLost(replayOrigin, []string{grant})
				continue
			}
			if err := r.broker.StopRunContext(ctx, grants.RunStop{Grant: grant, Reason: "rerun"}); err != nil {
				return err
			}
		case "file":
			r.filing <- struct{}{}
		default:
			<-done
			drivers.Go(func() { r.reply(line, r.command(ctx, line)) })
		}
	}
	drivers.Wait()
	return scanner.Err()
}

func (*replayHost) reply(label string, err error) {
	if err != nil {
		fmt.Printf("error %s %q\n", label, err.Error())
		return
	}
	fmt.Println("done", label)
}

func (r *replayHost) command(ctx context.Context, line string) error {
	args := strings.Fields(line)
	if len(args) < 2 {
		return proof.ErrInvalid
	}
	c := new(v1.ProofRecord_Consumer)
	if err := r.load(args[1], c); err != nil {
		return err
	}
	auth := r.auth
	if args[0] == "detach" && len(args) == 3 {
		return r.proofRuns.Detach(ctx, auth, proof.Fence{WorkID: args[2], Generation: 1}, c)
	}
	if args[0] == "independent" {
		auth.Independent = true
	}
	if args[0] == "isolated" {
		auth.Isolation += "/other"
	}
	in, err := proof.InspectInputs(r.inspect).
		Resolve(ctx, auth, proof.InputRequest{Receiver: c, Requested: r.inventory})
	if err != nil {
		return err
	}
	set := proof.MemberSet{
		RequestID: args[1] + "-request",
		Inputs:    in,
		Execution: &v1.ProofRecord_Execution{
			Generation: 1,
			ManifestId: args[1] + "-manifest",
			Members:    args[2:],
			Consumers:  []*v1.ProofRecord_Consumer{c},
		},
	}
	_, err = r.proofRuns.Offer(ctx, auth, []proof.MemberSet{set})
	return err
}

func (r *replayHost) inspect(
	_ context.Context,
	_ proof.RunAuthority,
	_ proof.InputRequest,
) (*v1.ProofRecord_Manifest, error) {
	return proto.CloneOf(r.inventory), nil
}

func (r *replayHost) recipe(_ context.Context, _ proof.RunAuthority, w proof.RunWork) (enginehost.ProofCheck, error) {
	return enginehost.ProofCheck{
		Limit:   300,
		Arrived: r.clk.Now(),
		Environment: []string{
			"ROOT=" + r.root,
			"SELECTION=" + strings.Join(w.Source.Execution.Members, ","),
			"WORK=" + w.WorkID,
		},
		Members:   []proof.Member{{ID: "quota", Selector: "Quota"}, {ID: "other", Selector: "Other"}},
		Witnesses: map[string]string{"quota": "limit"},
		Report:    testreport.Declaration{Format: testreport.FormatGoTestJSON, Path: "events.txt"},
	}, nil
}

const replayOrigin = "synthetic-host"

func replayMachine() *fv.FleetMachine {
	return &fv.FleetMachine{MachineId: replayOrigin, Incarnation: "boot"}
}
func replayPin() *fv.FleetComponent {
	return &fv.FleetComponent{Version: "fixture", Sha256: fmt.Sprintf("%x", sha256.Sum256([]byte("fixture")))}
}

func (*replayHost) resolve(_ context.Context, v enginehost.FleetInvocation) (enginehost.FleetProvenance, error) {
	return enginehost.FleetProvenance{
		Restartable: true,
		Inputs: enginehost.FleetInputs{
			Origin: replayMachine(),
			Selection: fleet.Selection{
				Repository: v.Repository,
				CodeCommit: v.Revision,
				CommonDir:  filepath.Join(v.Repository, ".git"),
			},
			Policy:       replayPin(),
			Runner:       replayPin(),
			Capabilities: replayPin(),
		},
	}, nil
}

func (r *replayHost) Bind(_ context.Context, b fleet.Binding) (*fv.FleetRequest, error) {
	rev := &fv.FleetRevision{Commit: b.Selection.CodeCommit, Tree: r.inventory.Tree, Sha256: r.inventory.Digest}
	return &fv.FleetRequest{
		RequestId: b.RequestID,
		Keys:      b.Keys,
		Argv:      b.Argv,
		Origin:    b.Origin,
		Arrived:   timestamppb.New(b.Arrived),
		Minimum:   b.Minimum.Wire(),
		Estimate:  &fv.FleetDimensions{RamBytes: proto.Int64(1)},
		Pins: &fv.FleetPins{
			Source:       fv.FleetSource_FLEET_SOURCE_INSTALLED,
			CodeRevision: rev,
			Policy:       replayPin(),
			Runner:       replayPin(),
			Capabilities: replayPin(),
			Declaration: &fv.FleetRevision{
				Commit: rev.Commit,
				Blob:   "fixture",
				Sha256: r.inventory.DeclarationSha256,
			},
			DeclarationRef:     "fixture",
			Profile:            "local",
			DeclarationVersion: 1,
		},
	}, nil
}
func (r *replayHost) Revalidate(ctx context.Context, b fleet.Binding, req *fv.FleetRequest) error {
	fresh, err := r.Bind(ctx, b)
	if err != nil || !proto.Equal(fresh, req) {
		return fleet.ErrStaleRuling
	}
	return nil
}

func (*replayHost) machines(_ context.Context, _ fleet.Binding, now time.Time) (fleet.InventoryVersion, error) {
	machine := replayMachine()
	tool := fleet.Toolchain{Entry: "fixture"}
	route := fleet.Route{Name: "local", Class: "fixed"}
	out := fleet.Outputs{Return: fleet.DeliveryDeny, Dump: fleet.DeliveryDeny}
	profile := fleet.Profile{
		Locality:     fleet.LocalityPortable,
		Toolchain:    tool,
		Routes:       []fleet.Route{route},
		Capabilities: fleet.Capabilities{Platform: "linux"},
		Outputs:      out,
	}
	members := []string{"one", "two"}
	inv := fleet.Inventory{
		Known:     fleet.Catalog{Platforms: []string{"linux"}, Entries: []string{"fixture"}},
		Policy:    replayPin(),
		OutputCap: out,
		Classes:   []fleet.Class{{Name: "fixed", Hosts: []string{replayOrigin}, Reach: []string{replayOrigin}}},
		Hosts:     []fleet.Authority{{Name: replayOrigin, Machine: machine, OriginPC: true, Worker: true}},
		Routes:    []fleet.Reach{{Route: route, Origin: machine, Destination: machine}},
		Pools:     []fleet.Pool{{Name: "gate", Host: replayOrigin, Members: members, Cap: 2}},
	}
	inv.Facts.Origin = fleet.Observation{
		Host:       replayOrigin,
		Machine:    machine,
		Freshness:  fleet.Freshness{ObservedAt: now, ValidUntil: now.Add(time.Hour), Authenticated: true},
		Platform:   "linux",
		Toolchains: []fleet.Toolchain{tool},
		Resources:  members,
		Hardware:   fleet.Dimensions{RAMBytes: proto.Int64(1024), CPUCores: proto.Float64(2)},
	}
	inv.Facts.Machines = []fleet.Observation{inv.Facts.Origin}
	return fleet.InventoryVersion{
		Version:   "fixture",
		Inventory: inv,
		Routes: map[string]fleet.Candidate{
			replayOrigin: {Origin: machine, Destination: machine, Route: route, Profile: profile},
		},
	}, nil
}

func (r *replayHost) judge(ctx context.Context, page fleet.BoardPage, _ fleet.PageReader) (fleet.Batch, error) {
	batch := fleet.Batch{Snapshot: page.Snapshot}
	nextLook := page.AsOf.Add(time.Hour)
	for _, reason := range page.Reasons {
		if !reason.Due.After(page.AsOf) {
			batch.Ack = append(batch.Ack, reason.ID)
			if reason.Cause == string(grants.FleetWakeLost) {
				nextLook = page.AsOf.Add(2 * time.Minute)
				fmt.Println("loss", reason.Explanation)
			}
		}
	}
	for _, w := range page.Waiting {
		if len(w.Eligible) == 0 {
			return batch, fmt.Errorf("no placement: %v", w.Findings)
		}
		fmt.Println("waiting", w.Version.RequestID)
		select {
		case action := <-r.admission:
			if action == "hold" {
				next := page.AsOf.Add(time.Minute)
				batch.Actions = append(
					batch.Actions,
					fleet.Action{
						Kind:     fleet.Hold,
						Scope:    &fleet.HoldScope{RequestID: w.Version.RequestID},
						HoldID:   "pause",
						NextLook: &next,
						Reason:   "Inspect stopped process",
					},
					fleet.Action{Kind: fleet.Defer, Target: &w.Version, NextLook: &next, Reason: "Await inspection"},
				)
				continue
			}
			for _, h := range page.Holds {
				batch.Actions = append(
					batch.Actions,
					fleet.Action{Kind: fleet.Lift, HoldID: h.ID, Reason: "Inspection complete"},
				)
			}
		case <-ctx.Done():
			return batch, ctx.Err()
		}
		batch.Actions = append(
			batch.Actions,
			fleet.Action{
				Kind:      fleet.Admit,
				Target:    &w.Version,
				Placement: &w.Eligible[0].Placement,
				Reason:    "Controlled local admission",
			},
		)
	}
	if len(batch.Actions) == 0 {
		next := nextLook
		batch.Actions = append(
			batch.Actions,
			fleet.Action{Kind: fleet.Look, Reason: "Revisit capacity after release", NextLook: &next},
		)
	}
	return batch, nil
}

func (r *replayHost) answer(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
	req := j.Request.GetRequest()
	choice := &v1.ProofRecord_Decision{RequestRecordId: j.Request.Id}
	d := &proof.Record{
		Version:   proof.Version,
		Actor:     j.Request.Actor,
		Id:        j.Request.Id + "/decision",
		Scope:     j.Request.Scope,
		RequestId: j.Request.RequestId,
		Reason:    "Measured command, witness and verified inventory match",
		State:     v1.ProofRecord_OUTCOME_SUCCEEDED,
		Payload:   &v1.ProofRecord_Decision_{Decision: choice},
	}
	switch {
	case req.GetApplicability() != nil:
		fmt.Println("judgment applicability", req.GetReceiver().GetConsumerId())
		app := req.GetApplicability()
		if len(j.Request.Uncertainties) > 0 {
			d.State = v1.ProofRecord_OUTCOME_MISSING
			d.Uncertainties = j.Request.Uncertainties
			d.Reason = "Incomplete report"
		}
		choice.Operation = &v1.ProofRecord_Decision_Applicability{
			Applicability: &v1.ProofRecord_ApplicabilityDecision{
				Receiver:      req.Receiver,
				ObservationId: app.ObservationId,
				Applicable:    d.State,
				Coverage:      app.Required,
			},
		}
	case req.GetReview() != nil:
		fmt.Println("judgment review", req.GetReceiver().GetConsumerId())
		rev := req.GetReview()
		exec := &v1.ProofRecord_Verdict{
			Outcome:        d.State,
			Reason:         "Quota ran",
			ObservationIds: rev.ObservationIds,
			ExpectationIds: rev.ExpectationIds,
			Members:        []string{"quota"},
		}
		assertion := proto.CloneOf(exec)
		if req.Receiver.ConsumerId == "dissent" {
			assertion.Outcome = v1.ProofRecord_OUTCOME_FAILED
			assertion.Reason = "Witness does not establish this claim"
		}
		choice.Operation = &v1.ProofRecord_Decision_Review{
			Review: &v1.ProofRecord_Verdicts{Receiver: req.Receiver, Execution: exec, Assertion: assertion},
		}
		fmt.Println("review", req.Receiver.ConsumerId)
		select {
		case <-r.filing:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case req.GetRecovery() != nil:
		fmt.Println("judgment recovery")
		rec := req.GetRecovery()
		if len(rec.ObservationIds) == 0 {
			return nil, errors.New(rec.Interruption)
		}
		choice.Operation = &v1.ProofRecord_Decision_Recovery{
			Recovery: &v1.ProofRecord_RecoveryDecision{
				Action:             "replace",
				PriorAttemptId:     rec.AttemptId,
				ExpectedGeneration: rec.Generation,
				Consumers:          rec.Consumers,
				Instructions:       "Run the missing member alone",
			},
		}
		d.Reason = "Report omitted Other"
	default:
		return nil, proof.ErrInvalid
	}
	return d, nil
}
