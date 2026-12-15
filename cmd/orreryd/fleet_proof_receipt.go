package main

import (
	"context"
	"path/filepath"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// The private installation selects a single already authenticated fixed peer.
// Recheck the selector even on reconnect, before sending any evidence.
func bindReceiptView(ports *ProofServicePorts, state ControllerState, services InstalledServices) error {
	root := filepath.Join(state.StateDir, "fleet-authority")
	var worker string
	digest, err := protectedRecord(root, "verification-host.json", &worker)
	fixed, ok := services.Fixed[worker]
	if err != nil || !ok || state.Getenv == nil || state.Relay == nil || worker == "" ||
		worker != fixed.Peer.Binding.Worker.Name ||
		len(ports.Plans) == 0 ||
		ports.Deployment == nil {
		return fleetproof.ErrUnavailable
	}
	dir, err := stateDirOf(state.Getenv)
	if err != nil || dir != state.StateDir {
		return fleetproof.ErrUnavailable
	}
	client := state.Relay.Worker(fixed.Peer)
	publisher := &receiptPublisher{
		writer: fleetproof.ReceiptWriter{StateDir: filepath.Join(dir, "fleet-proof"), AliasKey: ports.AliasKey},
		source: ports.Deployment, client: client, ref: proto.CloneOf(ports.Plans[0].Scenario.Ref),
		authorized: func() bool {
			var name string
			now, readErr := protectedRecord(root, "verification-host.json", &name)
			return readErr == nil && name == worker && now == digest
		},
	}
	ports.Deployment = publisher
	ports.Verifier = client
	ports.Deliver = func(ctx context.Context, _ fleetproof.Publications, _ fleetproof.PublicationSink) error {
		client.OnReceiptConnect(publisher.recoverView)
		if _, live := client.Peer(); live {
			return publisher.recoverView(ctx)
		}
		return nil
	}
	return nil
}

type receiptPublisher struct {
	mu         sync.Mutex
	writer     fleetproof.ReceiptWriter
	source     fleetproof.Deployment
	client     hostrelay.WorkerClient
	ref        *v1.FleetScenarioRef
	authorized func() bool
}

func (p *receiptPublisher) recoverView(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refresh(ctx, p.ref)
}

func (p *receiptPublisher) refresh(ctx context.Context, ref *v1.FleetScenarioRef) error {
	if !p.authorized() {
		return fleetproof.ErrUnavailable
	}
	p.ref = proto.CloneOf(ref)
	generation, err := p.writer.Retire(ctx, ref, p.client)
	if err != nil {
		return fleetproof.ErrUnpublished
	}
	if err := p.writer.Deliver(ctx, generation, ref, p.source, p.client); err != nil {
		return fleetproof.ErrUnpublished
	}
	return nil
}

// Current keeps the plan check independent of both disk projections.
func (p *receiptPublisher) Current(ctx context.Context, ref *v1.FleetScenarioRef) (*v1.ProofTuple, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.authorized() {
		return nil, fleetproof.ErrUnavailable
	}
	pins, err := p.source.Current(ctx, ref)
	projected, redactErr := p.writer.RedactTuple(pins)
	local, readErr := (fleetproof.ReceiptReader{StateDir: p.writer.StateDir}).Current(ctx, ref)
	if err != nil || redactErr != nil {
		if _, retireErr := p.writer.Retire(ctx, ref, p.client); retireErr != nil {
			return nil, fleetproof.ErrUnpublished
		}
		return nil, fleetproof.ErrUnavailable
	}
	if readErr != nil || !proto.Equal(local, projected) {
		if err := p.refresh(ctx, ref); err != nil {
			return nil, err
		}
	}
	if _, live := p.client.Peer(); !live {
		return nil, fleetproof.ErrUnavailable
	}
	return pins, nil
}

// Seal fences the old view before changing latest. Loss of the acknowledgement
// is recovered from the controller catalog, never by repeating the exercise.
func (p *receiptPublisher) Seal(ctx context.Context, exercise *v1.FleetExercise) (fleetproof.Receipt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.authorized() {
		return fleetproof.Receipt{}, fleetproof.ErrUnavailable
	}
	p.ref = proto.CloneOf(exercise.Scenario)
	generation, err := p.writer.Retire(ctx, exercise.Scenario, p.client)
	if err != nil {
		return fleetproof.Receipt{}, fleetproof.ErrUnpublished
	}
	sealed, err := p.writer.Seal(ctx, exercise)
	if err != nil {
		return fleetproof.Receipt{}, fleetproof.ErrUnpublished
	}
	if err := p.writer.Deliver(ctx, generation, exercise.Scenario, p.source, p.client); err != nil {
		return fleetproof.Receipt{}, fleetproof.ErrUnpublished
	}
	return sealed, nil
}
