//go:build linux

package fleetinstall_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
)

func transferFixture(
	t *testing.T,
) (fi.TransferOccurrence, fi.TransferVerifier, fi.TransferInstallation, fi.TransferJob) {
	t.Helper()
	p, g := scopeFixture(t)
	pins := p.Pins
	pins.ToolEntry = "devenv"
	catalog := fleet.Catalog{Platforms: []string{"linux", "private-platform"}, Entries: []string{pins.ToolEntry}}
	_, caps, err := (fi.PolicyDeployment{Catalog: catalog}).Pins()
	if err != nil {
		t.Fatal(err)
	}
	p.Installation.Capabilities, pins.Capabilities = caps, caps
	p.RequestSHA256, err = fi.RequestSHA256(g.Request)
	if err != nil {
		t.Fatal(err)
	}
	p.Scope.Objects[0].Commit, p.Scope.Objects[0].Kind = pins.CodeRevision.Commit, "blob"
	out := fleet.Outputs{
		Paths:    []string{"report", "dump"},
		MaxBytes: 128,
		Return:   fleet.DeliveryReturn,
		Dump:     fleet.DeliveryReturn,
	}
	p.Scope.Outputs = out
	rule := fi.TransferRule{
		Profile:   pins.Profile,
		Argv:      p.Argv,
		Outputs:   out,
		Report:    "report",
		Redaction: "local",
		Uses:      []ft.MaterialUse{ft.Code},
	}
	other := rule
	other.Profile = "private-other"
	section, err := (fi.TransferRestrictions{Version: fi.TransferVersion, Rules: []fi.TransferRule{rule, other}}).Canonical()
	if err != nil {
		t.Fatal(err)
	}
	reader := fi.TransferReleaseFixture(t, pins.LockSha256, section)
	release, err := reader.Release(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p.Installation.Deployment.DescriptorSHA256 = release.DescriptorSHA256
	tools, err := reader.ReleasedTools(t.Context(), p.Installation.Deployment.Commit, pins)
	if err != nil || !bytes.Equal(tools.Transfer, section) {
		t.Fatalf("release section: %v", err)
	}
	install := fi.TransferInstallation{Tools: tools, Catalog: catalog}
	job := fi.TransferJob{Report: rule.Report, Profile: fleet.Profile{
		Argv: p.Argv, Routes: []fleet.Route{p.Route}, Outputs: out, Capabilities: fleet.Capabilities{Platform: "linux"},
		Toolchain: fleet.Toolchain{Lock: pins.LockPath, LockSHA256: pins.LockSha256, Entry: pins.ToolEntry},
	}}
	job.Occurrence.Checkout = fleet.Checkout{
		Directory:  "/private/project",
		Mapping:    "private-host",
		Comparison: p.Comparison,
	}
	job.Occurrence.Source.BaseCommit = p.Comparison
	job.Occurrence.Limits = fi.Limits{Redactions: [][]byte{[]byte("secret")}, Site: []string{"private-site"}}
	facts, err := install.Select(p, job)
	if err != nil {
		t.Fatal(err)
	}
	o := fi.TransferOccurrence{Protocol: fi.TransferProtocol, Command: p, Facts: facts}
	data, err := o.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	verifier := fi.TransferVerifier{
		Scope: fi.ScopeVerifier{
			Installed: func(context.Context) (fi.DeploymentCommitment, error) { return p.Installation, nil },
			Journal:   func(context.Context, ft.Key) (ft.Grant, []byte, error) { return g, data, nil },
		},
		Installed: func(context.Context, fi.DeploymentID) (fi.TransferInstallation, error) { return install, nil },
		Resolve:   func(context.Context, string) (fi.TransferJob, error) { return job, nil },
	}
	return o, verifier, install, job
}

func TestFleetR9_TransferContracts(t *testing.T) {
	o, v, install, job := transferFixture(t)
	data, err := o.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	t.Run("roundtrip", func(t *testing.T) {
		proof, verifyErr := v.Verify(t.Context(), data)
		if verifyErr != nil {
			t.Fatal(verifyErr)
		}
		first, readErr := proof.Occurrence()
		if readErr != nil {
			t.Fatal(readErr)
		}
		first.Command.Argv[1] = "replaced"
		again, readErr := proof.Occurrence()
		if readErr != nil {
			t.Fatal(readErr)
		}
		encoded, encodeErr := again.Canonical()
		if encodeErr != nil || !bytes.Equal(encoded, data) || again.Facts.Redaction != "local" ||
			again.Facts.Report != "report" {
			t.Fatalf("changed verified transcript: %v", encodeErr)
		}
	})
	t.Run("substitution", func(t *testing.T) {
		transferSubstitutions(t, o, v, install, job, data)
	})
	t.Run("privacy", func(t *testing.T) {
		for _, private := range []string{"private-", "/private", "secret", "Redactions", "Limits", "Catalog", "Checkout", "Members", "/nix/store"} {
			if bytes.Contains(data, []byte(private)) {
				t.Fatalf("disclosed %s", private)
			}
		}
		job.Occurrence.Limits.Redactions = [][]byte{[]byte("two words")}
		if _, selectErr := install.Select(o.Command, job); selectErr == nil {
			t.Fatal("accepted credential in command")
		}
	})
	t.Run("legacy", func(t *testing.T) {
		p := o.Command
		reader := fi.TransferReleaseFixture(t, p.Pins.LockSha256, nil)
		tools, readErr := reader.ReleasedTools(t.Context(), p.Installation.Deployment.Commit, p.Pins)
		if readErr != nil || len(tools.Members) == 0 {
			t.Fatalf("tool-only record: %v", readErr)
		}
		_, selectErr := tools.SelectTransfer(p.Pins, p.Argv, job.Report)
		if !errors.Is(selectErr, fi.ErrApprovalAbsent) {
			t.Fatal(selectErr)
		}
		for _, missing := range []fi.TransferVerifier{
			{}, {Scope: v.Scope, Installed: v.Installed},
			{Scope: v.Scope, Resolve: v.Resolve}, {Installed: v.Installed, Resolve: v.Resolve},
		} {
			proof, verifyErr := missing.Verify(t.Context(), data)
			if _, readErr = proof.Occurrence(); !errors.Is(readErr, fi.ErrApprovalAbsent) ||
				!errors.Is(verifyErr, fi.ErrApprovalAbsent) {
				t.Fatalf("missing authority: %v %v", readErr, verifyErr)
			}
		}
	})
}

func transferSubstitutions(
	t *testing.T,
	o fi.TransferOccurrence,
	v fi.TransferVerifier,
	i fi.TransferInstallation,
	j fi.TransferJob,
	data []byte,
) {
	t.Helper()
	for _, old := range []string{fi.TransferProtocol, "two words", "attempt", "first", o.Facts.RestrictionsSHA256, "local"} {
		changed := bytes.Replace(data, []byte(old), []byte("other"), 1)
		if _, err := v.Verify(t.Context(), changed); err == nil {
			t.Fatalf("accepted change to %q", old)
		}
	}
	unknown := bytes.Replace(i.Tools.Transfer, []byte(fi.TransferVersion), []byte("unknown"), 1)
	if _, err := fi.DecodeTransfer(unknown); !errors.Is(err, fi.ErrApprovalPeer) {
		t.Fatal(err)
	}
	for _, field := range []string{"profile", "argv", "report", "lock", "catalog", "member", "comparison", "bound", "use", "release", "section"} {
		cmd, local, job := o.Command, i, j
		cmd.Pins = proto.CloneOf(cmd.Pins)
		cmd.Scope.Objects = slices.Clone(cmd.Scope.Objects)
		local.Tools.Members = slices.Clone(local.Tools.Members)
		switch field {
		case "release":
			cmd.Installation.Deployment.DescriptorSHA256 = strings.Repeat("a", 64)
		case "section":
			local.Tools.Transfer = bytes.Replace(local.Tools.Transfer, []byte("private-other"), []byte("different"), 1)
		case "profile":
			cmd.Pins.Profile = "absent"
		case "argv":
			cmd.Argv = []string{"check", "two", "words"}
		case "report":
			job.Report = ""
		case "lock":
			cmd.Pins.LockSha256 = strings.Repeat("b", 64)
		case "catalog":
			local.Catalog.Platforms = []string{"linux"}
		case "member":
			local.Tools.Members[0].Path = "../escape"
		case "comparison":
			cmd.Comparison = "none"
		case "bound":
			cmd.Scope.Outputs.MaxBytes++
			job.Profile.Outputs = cmd.Scope.Outputs
		case "use":
			cmd.Scope.Objects[0].Use = ft.Comparison
		}
		if _, err := local.Select(cmd, job); err == nil {
			t.Fatalf("accepted %s", field)
		}
	}
	j.Profile.Tree = "other"
	v.Resolve = func(context.Context, string) (fi.TransferJob, error) { return j, nil }
	if _, err := v.Verify(t.Context(), data); err == nil {
		t.Fatal("accepted changed local profile")
	}
}
