//go:build linux

package fleetinstall

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR9_ReleaseEnvelope(t *testing.T) {
	m := approvedFixture(runtimeHash("locked"))
	out := fleet.Outputs{
		Paths:    []string{"report", "dump"},
		MaxBytes: 64,
		Return:   fleet.DeliveryReturn,
		Dump:     fleet.DeliveryReturn,
	}
	gate := TransferRule{Profile: "gate", Argv: []string{"run", "two words"}, Report: "report", Outputs: out,
		Redaction: RedactionLocal, Uses: []ft.MaterialUse{ft.Code, ft.Comparison, ToolMaterial}}
	command := gate
	command.Profile, command.Report, command.Outputs.Paths = "command", "", []string{"dump"}
	rules := []TransferRule{gate, command}
	section, err := (TransferRestrictions{Version: TransferVersion, Rules: rules}).Canonical()
	exportOK(t, err)
	verified, rejected := 0, 0
	for _, name := range []string{"verified", "missing", "tampered", "writable", "wrong-selector", "excessive", "legacy",
		"malformed", "wrong-descriptor", "wrong-tool", "wrong-report", "wrong-vector", "extra-output"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			manifest := m
			manifest.Transfer = section
			switch name {
			case "legacy":
				manifest.Transfer = nil
			case "malformed":
				manifest.Transfer = bytes.Replace(section, []byte(TransferVersion), []byte("unknown"), 1)
			}
			reader := releaseFixture(t, root, manifest)
			release, err := reader.Release(t.Context())
			exportOK(t, err)
			id := DeploymentID{Commit: release.Commit, DescriptorSHA256: release.DescriptorSHA256}
			pins := &fv.FleetPins{LockSha256: m.Lock, ToolEntry: m.Entry, Profile: gate.Profile}
			if name == "verified" {
				for _, want := range rules {
					pins.Profile = want.Profile
					got, readErr := reader.ReleasedTransfer(t.Context(), id, pins, want.Argv, want.Report, want.Outputs)
					if readErr != nil || !reflect.DeepEqual(got, want) {
						t.Fatalf("selection %s mismatch: %v", want.Profile, readErr)
					}
					verified++
				}
				return
			}
			path := filepath.Join(root, "share/orrery/fleet-disclosure")
			request := gate
			switch name {
			case "missing":
				exportOK(t, os.Chmod(filepath.Dir(path), 0700))
				exportOK(t, os.Remove(path))
				exportOK(t, os.Chmod(filepath.Dir(path), 0555))
			case "tampered":
				data, readErr := os.ReadFile(filepath.Clean(path))
				exportOK(t, readErr)
				exportOK(t, os.Chmod(path, 0600))
				changed := bytes.ReplaceAll(data, []byte(`"MaxBytes":64`), []byte(`"MaxBytes":65`))
				exportOK(t, os.WriteFile(path, changed, 0600))
				exportOK(t, os.Chmod(path, 0444))
			case "writable":
				exportOK(t, os.Chmod(path, 0600))
			case "wrong-selector":
				pins.Profile = "other"
			case "wrong-descriptor":
				id.DescriptorSHA256 = runtimeHash("other")
			case "wrong-tool":
				pins.LockSha256 = runtimeHash("other")
			case "wrong-report":
				request.Report = ""
			case "wrong-vector":
				request.Argv = []string{"run", "two", "words"}
			case "excessive":
				request.Outputs.MaxBytes++
			case "extra-output":
				request.Outputs.Paths = []string{"report", "other"}
			case "legacy":
				tools, readErr := reader.ReleasedTools(t.Context(), id.Commit, pins)
				if readErr != nil || !reflect.DeepEqual(tools.Members, m.Members) {
					t.Fatalf("legacy tool lookup: %v", readErr)
				}
			}
			got, readErr := reader.ReleasedTransfer(
				t.Context(),
				id,
				pins,
				request.Argv,
				request.Report,
				request.Outputs,
			)
			if readErr == nil || !reflect.DeepEqual(got, TransferRule{}) {
				t.Fatal("returned authority for invalid selection")
			}
			rejected++
		})
	}
	t.Logf("checked selectors=%d rejections=%d", verified, rejected)
}
