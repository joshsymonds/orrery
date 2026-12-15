//go:build linux

package fleetinstall

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR9_ReviewedCeiling(t *testing.T) {
	recipe := []string{"go", "run", "./scripts/proofproject", "run", "repository"}
	rule := TransferRule{
		Profile:   "repository",
		Argv:      recipe,
		Redaction: RedactionLocal,
		Outputs: fleet.Outputs{
			Paths: []string{
				"test-artifacts/repository.json", "000001-stdout", "000002-stderr", "000003-command",
				"000004-stdout", "000005-stderr", "000006-command", "test-artifacts/diagnostic.dump",
			},
			MaxBytes: 268435456,
			Return:   fleet.DeliveryReturn,
			Dump:     fleet.DeliveryReturn,
		},
		Uses: []ft.MaterialUse{ft.Code, ft.Comparison, ToolMaterial},
	}
	m := approvedFixture(runtimeHash("locked"))
	section, err := (TransferRestrictions{Version: TransferVersion, Rules: []TransferRule{rule}}).Canonical()
	exportOK(t, err)
	m.Transfer = section
	reader := releaseFixture(t, t.TempDir(), m)
	release, err := reader.Release(t.Context())
	exportOK(t, err)
	id := DeploymentID{Commit: release.Commit, DescriptorSHA256: release.DescriptorSHA256}
	pins := func() *fv.FleetPins {
		return &fv.FleetPins{LockSha256: m.Lock, ToolEntry: m.Entry, Profile: "repository"}
	}
	narrow := rule.Outputs
	narrow.Paths, narrow.MaxBytes = []string{"000001-stdout"}, 1024

	t.Run("matching", func(t *testing.T) {
		got, err := reader.ReleasedTransfer(t.Context(), id, pins(), recipe, "", rule.Outputs)
		if err != nil || !reflect.DeepEqual(got, rule) {
			t.Fatalf("matching selector refused: %v", err)
		}
		got, err = reader.ReleasedTransfer(t.Context(), id, pins(), recipe, "", narrow)
		if err != nil || !reflect.DeepEqual(got, rule) {
			t.Fatalf("narrower selection refused: %v", err)
		}
	})
	refused := map[string]func() (TransferRule, error){
		"discovery": func() (TransferRule, error) {
			argv := []string{"go", "run", "./scripts/proofproject", "discover", "repository"}
			return reader.ReleasedTransfer(t.Context(), id, pins(), argv, "", rule.Outputs)
		},
		"other-recipe": func() (TransferRule, error) {
			argv := []string{"go", "run", "./scripts/proofproject", "run", "proto"}
			return reader.ReleasedTransfer(t.Context(), id, pins(), argv, "", rule.Outputs)
		},
		"report": func() (TransferRule, error) {
			return reader.ReleasedTransfer(t.Context(), id, pins(), recipe, "000001-stdout", rule.Outputs)
		},
		"excess-path": func() (TransferRule, error) {
			out := rule.Outputs
			out.Paths = []string{"000007-stdout"}
			return reader.ReleasedTransfer(t.Context(), id, pins(), recipe, "", out)
		},
		"excess-bytes": func() (TransferRule, error) {
			out := rule.Outputs
			out.MaxBytes++
			return reader.ReleasedTransfer(t.Context(), id, pins(), recipe, "", out)
		},
		"wrong-profile": func() (TransferRule, error) {
			p := pins()
			p.Profile = "command"
			return reader.ReleasedTransfer(t.Context(), id, p, recipe, "", rule.Outputs)
		},
		"wrong-tool": func() (TransferRule, error) {
			p := pins()
			p.LockSha256 = runtimeHash("other")
			return reader.ReleasedTransfer(t.Context(), id, p, recipe, "", rule.Outputs)
		},
		"wrong-descriptor": func() (TransferRule, error) {
			other := id
			other.DescriptorSHA256 = runtimeHash("other")
			return reader.ReleasedTransfer(t.Context(), other, pins(), recipe, "", rule.Outputs)
		},
	}
	for name, call := range refused {
		t.Run(name, func(t *testing.T) {
			got, err := call()
			if err == nil || !reflect.DeepEqual(got, TransferRule{}) {
				t.Fatalf("returned authority for %s: %+v", name, got)
			}
		})
	}
}
