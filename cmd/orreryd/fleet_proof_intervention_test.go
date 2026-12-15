package main

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
)

func TestFleetR12_ProofIntervention(t *testing.T) {
	ports := ProofServicePorts{
		Operator: func(context.Context, fleetproof.Intervention, func(enginehost.ProofOperatorRead) error) error {
			t.Fatal("construction entered operator")
			return nil
		},
	}
	var installation enginehost.ProofInstallation
	ports.bindLoss(&installation)
	if installation.Loss == nil {
		t.Fatal("missing production transaction")
	}
	ports.Transaction = func(ProofEffect) enginehost.ProofLossOperator { return unusedLoss{} }
	ports.bindLoss(&installation)
	if installation.Loss != nil {
		t.Fatal("conflicting installation accepted")
	}

	b := newSpotBoundary(t)
	provider, _ := b.startReader()
	if provider.Launcher.InterventionGuard == nil {
		t.Fatal("missing private guard")
	}
	reader := spotAuthority{Host: b, spotSource: *b.inputs.source}
	head := fleet.CapacitySnapshot{
		Target:  fleet.CapacityIdentity{Region: "us-west-2", Name: "route", ProviderID: "i-owned"},
		Pending: &fleet.CapacityOperation{OperationID: "synthetic", Action: fleet.CapacityRetire},
	}
	record := spotRecord{Operation: "synthetic", Action: "retire", Events: []spotEvent{
		{phaseRetiring, "us-west-2", "route", "i-owned", ""},
		{phaseTerminated, "us-west-2", "route", "i-owned", ""},
	}}
	check := func(r spotRecord, want bool) {
		t.Helper()
		b.records["synthetic"] = r
		_, id, err := reader.coverage(t.Context(), head)
		if (err == nil) != want || want && id != "synthetic" {
			t.Fatal("incorrect operation correlation")
		}
	}
	check(record, true)
	wrong := record
	wrong.Operation = "foreign"
	check(wrong, false)
	wrong = record
	wrong.Action = "launch"
	check(wrong, false)
	record.Events[1].Instance = "i-foreign"
	check(record, false)
	if b.retired != 0 || b.purchases != 0 {
		t.Fatal("lookup issued command")
	}
	t.Log("private reader matched exact action, operation and coordinates; mismatched records refused, effects=0")
}
