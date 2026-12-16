package main

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
)

// The daemon's fleet ports carry one reviewed source, and installProofStages installs the host's real proof coordinator into
// that same source once the proof stages are complete. The installed composer is the coordinator the host runs, not a fake.
// The coordinator supplies every reviewed port, so the source admits callbacks. It still refuses this selector, because no
// durable stage reservation holds its work and generation: the refusal is the coordinator's real authority check.
func TestDaemonReviewedSourceJoinsProofCoordinatorAtInstall(t *testing.T) {
	ctx := t.Context()
	st, getenv := openLimitStore(t)
	logger := slog.New(slog.DiscardHandler)
	host := newSessionHost(logger)
	ports := host.daemonFleetPorts(nil, nil, logger)
	if ports.reviewed == nil || ports.reviewed.installed() {
		t.Fatal("daemon ports must carry an uninstalled reviewed source before the proof stages install")
	}
	host.installProofStages(st, nil, getenv)
	if host.proofRuns == nil {
		t.Fatal("installProofStages built no proof coordinator")
	}
	binding := ports.reviewed.binding.Load()
	if binding == nil || binding.composer != reviewedComposer(host.proofRuns) {
		t.Fatalf("daemon's reviewed source was not joined to the host's proof coordinator: binding=%+v", binding)
	}
	reviewed := binding.composer.ReviewedPorts(marked("a"))
	if reviewed.Reopen == nil || reviewed.Compare == nil || reviewed.Checkpoint == nil ||
		reviewed.VerifyReclaim == nil ||
		reviewed.Bind == nil ||
		reviewed.Consume == nil {
		t.Fatal("the host's proof coordinator supplies incomplete reviewed ports")
	}
	_, err := ports.reviewed.readyPorts(marked("a")).Reopen(ctx, reviewedSelectorOf())
	if !errors.Is(err, enginehost.ErrReviewedAuthority) {
		t.Fatalf("joined source admitted a selector with no durable stage reservation: %v", err)
	}
}

// A host whose fleet never built a reviewed source installs nothing and keeps its ordinary proof stages.
func TestInstallProofStagesWithoutReviewedSourceStaysOrdinary(t *testing.T) {
	st, getenv := openLimitStore(t)
	host := newSessionHost(slog.New(slog.DiscardHandler))
	host.installProofStages(st, nil, getenv)
	if host.proofRuns == nil || host.proofStages == nil {
		t.Fatal("installProofStages without a reviewed source left the proof stages unbuilt")
	}
}
