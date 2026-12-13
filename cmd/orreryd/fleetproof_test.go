package main

import (
	"log/slog"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest/joinedtest"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func TestFleetR12_InstalledControl(t *testing.T) {
	rig := joinedtest.New(t)
	cfg := enginehost.ServeConfig{}
	installFleetProof(&cfg, rig.Store, rig.Getenv)
	req := connect.NewRequest(rig.Request)
	if _, err := cfg.FleetProofControl.ExerciseFleet(
		t.Context(),
		req,
	); connect.CodeOf(err) != connect.CodeUnavailable ||
		!strings.Contains(err.Error(), "cutover") {
		t.Fatalf("pre-cutover: %v", err)
	}
	cfg.CommandRuns = rig.Commands()
	installFleetProof(&cfg, rig.Store, rig.Getenv)
	req.Header().Set(protocol.HeaderSession, "operator")
	if _, err := cfg.FleetProofControl.ExerciseFleet(
		t.Context(),
		req,
	); connect.CodeOf(
		err,
	) != connect.CodePermissionDenied {
		t.Fatalf("untrusted metadata: %v", err)
	}
	logger := slog.New(slog.DiscardHandler)
	host := newSessionHost(logger)
	listener, err := enginehost.Listen(protocol.SessionSocketPath(rig.Socket))
	if err != nil {
		t.Fatal(err)
	}
	// Pass only ordinary command capabilities. The daemon must install both
	// private handlers itself, after taking the relay configuration.
	bare := enginehost.ServeConfig{CommandRuns: cfg.CommandRuns}
	if err = host.startSessionSocket(
		t.Context(),
		options{},
		rig.Store,
		listener,
		bare,
		rig.Getenv,
		logger,
	); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		host.stopServe()
		if stopErr := <-host.serveDone; stopErr != nil {
			t.Error(stopErr)
		}
	})
	client := enginev1connect.NewFleetProofControlClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(rig.Socket)),
		cli.SessionBaseURL,
	)
	rig.Held.Store(true)
	if _, err = client.ExerciseFleet(t.Context(), req); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("held grant: %v", err)
	}
	rig.Held.Store(false)
	rig.NoProvider.Store(true)
	if _, err = client.ExerciseFleet(
		t.Context(),
		req,
	); connect.CodeOf(err) != connect.CodeUnavailable || !strings.Contains(err.Error(), "PROVIDER") ||
		rig.Submitted.Load() != 0 {
		t.Fatalf("missing provider: %v", err)
	}
	rig.NoProvider.Store(false)
	resp, err := client.ExerciseFleet(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Msg.GetReceipt().GetSha256() == "" || int(rig.Submitted.Load()) != len(rig.Requests) ||
		rig.Probes.Load() != 1 ||
		rig.Losses.Load() != 1 ||
		rig.Destinations.Load() == 0 ||
		rig.Providers.Load() == 0 {
		t.Fatalf(
			"receipt %v submitted=%d probe=%d loss=%d",
			resp.Msg,
			rig.Submitted.Load(),
			rig.Probes.Load(),
			rig.Losses.Load(),
		)
	}
	if _, err = client.ExerciseFleet(
		t.Context(),
		req,
	); connect.CodeOf(err) != connect.CodeAlreadyExists ||
		int(rig.Submitted.Load()) != len(rig.Requests) {
		t.Fatalf("duplicate: %v", err)
	}
	t.Logf(
		"cutover, caller, grant and provider refusals before admission; %d submissions, one fenced loss, independent provider and destination observations, no replay",
		rig.Submitted.Load(),
	)
}
