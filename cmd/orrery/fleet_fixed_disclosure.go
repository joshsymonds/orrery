package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path"
	"path/filepath"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/node"
)

// The selected profile is read through the restricted journal, never from
// the delivery. Reopen the release even for a protected preparation receipt.
func (s sitePublication) fixedLocal(
	ctx context.Context,
	record workerRecord,
	req *fv.FleetRequest,
	evidence fi.OccurrenceEvidence,
	selected *ft.FixedSelection,
) (localDeployment, error) {
	var empty localDeployment
	if !fixedSelectionHeld(record, req, selected, evidence) {
		return empty, fi.ErrApprovalStale
	}
	tools, err := s.tools.ReleasedTools(ctx, evidence.Deployment.Commit, req.Pins)
	if err != nil {
		return empty, fmt.Errorf("fixed release: %w", err)
	}
	secret, err := node.ReadSecret(s.secretFile)
	if err != nil || secret == "" {
		return empty, fi.ErrApprovalAbsent
	}
	local := *record.Local
	local.Limits.Redactions = [][]byte{[]byte(secret)}
	local.Tool.CacheRoot = filepath.Join(s.root, "cache")
	profile := selected.Profile
	job := fi.TransferJob{Profile: profile, Occurrence: fi.Occurrence{Limits: local.Limits}}
	facts, err := evidence.CheckTransfer(fi.TransferInstallation{Tools: tools, Catalog: selected.Catalog}, job)
	if err != nil || profile.Locality != fleet.LocalityPortable || len(profile.Inputs.SiteBound) != 0 ||
		len(evidence.Scope.Devices) != 0 ||
		profile.Toolchain.Cache != fleet.CacheAttempt {
		return empty, fi.ErrApprovalStale
	}
	if !fixedLimits(&local.Limits, evidence.Scope, req.Pins) {
		return empty, fi.ErrApprovalStale
	}
	// Reopen the released rule for the approved selection. A rule without a reviewed section yields no ceiling.
	rule, err := tools.SelectTransfer(req.Pins, profile.Argv, facts.Report)
	if err != nil {
		return empty, fi.ErrApprovalStale
	}
	reviewed, err := rule.ReviewedOutputs()
	if err != nil {
		return empty, fi.ErrApprovalStale
	}
	worker := record.Binding.Worker
	// Use logical identities for the authenticated origin. No origin path or
	// controller host mapping is required to rebind the selected declaration.
	origin := fleet.Authority{
		Name:     req.Origin.MachineId,
		Machine:  req.Origin,
		BootID:   req.Origin.Incarnation,
		Mapping:  evidence.JobSHA256,
		OriginPC: true,
	}
	return localDeployment{
		artifacts: fixedOutputs(profile.Outputs, facts.Report),
		Reviewed:  reviewed,
		Local:     local,
		Authority: origin,
		Builder:   worker.Name,
		SSHHost:   selected.SSHHost,
		Origin: fleet.Observation{
			Host:      origin.Name,
			Machine:   origin.Machine,
			BootID:    origin.BootID,
			Mapping:   origin.Mapping,
			Freshness: selected.Freshness,
		},
		Reach: fleet.Reach{Origin: req.Origin, Destination: worker.Machine, Route: evidence.Route},
		Classes: []fleet.Class{
			{Name: evidence.Route.Class, Hosts: []string{worker.Name}, Reach: []string{origin.Name}},
		},
		Resolution: fleet.Resolution{
			Source:      req.Pins.Source,
			Code:        req.Pins.CodeRevision,
			Declaration: req.Pins.Declaration,
			Manifest: &fleet.Declaration{
				Version:  req.Pins.DeclarationVersion,
				Profiles: map[string]fleet.Profile{req.Pins.Profile: profile},
			},
			LockSHA256: map[string]string{req.Pins.LockPath: req.Pins.LockSha256},
		},
	}, nil
}

// fixedSelectionHeld reports whether the selection is the request's own: it names the origin of the request, the request is
// not origin-only, the origin is not the worker's machine, and the worker record matches the evidence's deployment.
func fixedSelectionHeld(
	record workerRecord,
	req *fv.FleetRequest,
	selected *ft.FixedSelection,
	evidence fi.OccurrenceEvidence,
) bool {
	return selected != nil && record.MatchesCommitment(evidence.Deployment) &&
		proto.Equal(selected.Origin, req.Origin) && !req.OriginOnly &&
		!proto.Equal(req.Origin, record.Binding.Worker.Machine)
}

// Select only the objects already checked against the release use list.
// Work.Policy retains the complete per-use pins for each material read.
func fixedLimits(limits *fi.Limits, scope fi.Scope, pins *fv.FleetPins) bool {
	limits.Outputs = scope.Outputs
	lock := false
	seen := make(map[fi.ObjectPin]bool)
	for _, pin := range scope.Objects {
		if seen[pin] {
			return false
		}
		seen[pin] = true
		switch pin.Use {
		case ft.Code:
			if pin.Path == pins.LockPath {
				if lock || pin.SHA256 != pins.LockSha256 {
					return false
				}
				lock = true
			}
			limits.Code = append(limits.Code, pin.Path)
		case ft.Comparison:
			if pin.Kind == "blob" {
				limits.Comparison = append(limits.Comparison, pin.Path)
			} else {
				limits.Metadata = append(limits.Metadata, pin.OID)
			}
		case ft.WorkingEdit:
			limits.Edits = append(limits.Edits, pin.Path)
		case ft.Portable:
			limits.Portable = append(limits.Portable, pin.Path)
		case fi.ToolMaterial:
		default:
			return false
		}
	}
	return lock
}

func fixedMeasurement(sample ft.WorkerIdentity, profile fleet.Profile) bool {
	obs := sample.Observation
	caps := profile.Capabilities
	if !obs.Freshness.Authenticated || sample.AsOf.Before(obs.Freshness.ObservedAt) ||
		!sample.AsOf.Before(obs.Freshness.ValidUntil) ||
		obs.Platform != caps.Platform ||
		caps.GPU != "" ||
		caps.ICD != "" ||
		caps.Fork != "" {
		return false
	}
	for _, tool := range caps.Tools {
		if !slices.Contains(obs.Tools, tool) {
			return false
		}
	}
	return true
}

func fixedOutputs(out fleet.Outputs, report string) []fleet.Artifact {
	result := make([]fleet.Artifact, 0, len(out.Paths))
	for _, name := range out.Paths {
		item := fleet.Artifact{Path: name, Regular: true, Delivery: out.Return}
		if name != report {
			item.Dump = true
			item.Delivery = out.Dump
		}
		result = append(result, item)
	}
	return result
}

func fixedManifest(in ft.Intent, site fi.SiteWork) bool {
	manifest := in.Plan.Manifest
	var report string
	for _, out := range site.Candidate.Outputs {
		if !out.Dump {
			report = out.Path
		}
	}
	comparison := site.Job.Binding.Checkout.Comparison
	return manifest.Gate.GetReport() == report &&
		manifest.Comparison.GetBase().GetCommit() == comparison &&
		manifest.Comparison.GetMergeBaseCommit() == comparison &&
		!manifest.OriginOnly && proto.Equal(manifest.Origin, in.Grant.Request.Origin) &&
		slices.Equal(manifest.Argv, in.Grant.Request.Argv) &&
		manifest.Tree == site.Candidate.Profile.Tree &&
		len(manifest.DeviceIds) == 0 &&
		len(manifest.SiteInputIds) == 0 &&
		ft.MatchesOutputs(in, site.Candidate)
}

func fixedGrant(in ft.Intent, site fi.SiteWork, scope fi.Scope) bool {
	expires := in.Grant.Lease.GetLease().GetExpires()
	if expires != nil && (!expires.IsValid() || !site.Candidate.Inventory.Facts.AsOf.Before(expires.AsTime())) {
		return false
	}
	if !(fleet.Constraints{}).Check(site.Candidate).Satisfied {
		return false
	}
	if in.Plan.Manifest.Tool == nil {
		return true
	}
	return fixedManifest(in, site) && fixedObjects(in.Plan.Manifest, scope.Objects)
}

// Compare the journal's concrete files before allowing the first upload.
// Tree paths and Git object identities are verified again on materialization.
func fixedObjects(manifest *wire.Manifest, objects []fi.ObjectPin) bool {
	pins := make(map[fi.ObjectPin]bool)
	for _, pin := range objects {
		if pin.Use != fi.ToolMaterial {
			pins[pin] = true
		}
	}
	take := func(pin fi.ObjectPin) bool {
		if !pins[pin] {
			return false
		}
		delete(pins, pin)
		return true
	}
	for _, group := range []struct {
		use    ft.MaterialUse
		commit string
		files  []*wire.File
	}{
		{ft.Code, manifest.Pins.CodeRevision.GetCommit(), manifest.Code},
		{ft.Comparison, manifest.Comparison.GetBase().GetCommit(), manifest.Comparison.GetBaseFiles()},
		{ft.Portable, "", manifest.PortableInputs},
	} {
		for _, file := range group.files {
			if !take(fixedFile(manifest.Tree, group.use, group.commit, file)) {
				return false
			}
		}
	}
	for _, edit := range manifest.Edits {
		pin := fi.ObjectPin{
			Use:    ft.WorkingEdit,
			Path:   path.Join(manifest.Tree, edit.GetPath()),
			SHA256: fmt.Sprintf("%x", sha256.Sum256(nil)),
		}
		if edit.GetWrite() != nil {
			pin = fixedFile(manifest.Tree, ft.WorkingEdit, "", edit.GetWrite())
		}
		if !take(pin) {
			return false
		}
	}
	return fixedMetadata(manifest.Comparison, pins)
}

func fixedFile(tree string, use ft.MaterialUse, commit string, file *wire.File) fi.ObjectPin {
	return fi.ObjectPin{
		Use:    use,
		Commit: commit,
		Path:   path.Join(tree, file.GetPath()),
		Kind:   "blob",
		OID:    file.GetGitOid(),
		Mode:   file.GetMode(),
		SHA256: file.GetContent().GetSha256(),
	}
}

const gitTreeKind = "tree"

func fixedMetadata(comparison *wire.Comparison, pins map[fi.ObjectPin]bool) bool {
	type key struct{ oid, kind, digest string }
	expected := make(map[key]bool)
	for pin := range pins {
		if pin.Use != ft.Comparison || pin.Kind != gitTreeKind && pin.Kind != "commit" {
			return false
		}
		expected[key{pin.OID, pin.Kind, pin.SHA256}] = true
	}
	for _, obj := range comparison.GetObjects() {
		kind := gitTreeKind
		if obj.GetKind() == wire.GitKind_GIT_KIND_COMMIT {
			kind = "commit"
		} else if obj.GetKind() != wire.GitKind_GIT_KIND_TREE {
			return false
		}
		id := key{obj.GetOid(), kind, obj.GetContent().GetSha256()}
		if !expected[id] {
			return false
		}
		delete(expected, id)
	}
	return len(expected) == 0
}
