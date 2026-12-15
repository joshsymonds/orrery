package fleetinstall

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

const treeKind = "tree"

// ObjectPin is a disclosure for one use, including Git metadata and deletions.
// Paths are repository relative. No private bytes belong in the approval.
type ObjectPin struct {
	Use                             fleettransport.MaterialUse
	Commit, Path, OID, Kind, SHA256 string
	Mode                            uint32
}

// PinMaterial preserves purpose even when the transport deduplicates bytes.
func PinMaterial(m fleettransport.Material) ObjectPin {
	o := m.Object
	return ObjectPin{m.Use, o.Commit, o.Path, o.OID, o.Kind, fmt.Sprintf("%x", sha256.Sum256(o.Data)), o.Mode}
}

// Limits is private service policy for a single exact command. Comparison
// includes commit and tree metadata separately from regular base files.
type Limits struct {
	Objects []ObjectPin `json:"objects,omitempty"`
	// Tools contains paths in the independently approved offline export.
	Tools                                            []string `json:"tools,omitempty"`
	Code, Comparison, Edits, Portable, Site, Devices []string
	Metadata                                         []string // explicitly approved Git object IDs
	Outputs                                          fleet.Outputs
	ProjectCache                                     bool
	Redactions                                       [][]byte
}

// Scope comes from the authorized job, independently of the declaration.
type Scope struct {
	Objects []ObjectPin
	Outputs fleet.Outputs
	Devices []string
}

// LocalPolicy contains private mappings from the service at this end only.
type LocalPolicy struct {
	Transfers []TransferRule `json:"transfers,omitempty"`
	Tool      fleettransport.ToolConfig
	Site      map[string]fleettransport.LocalInput
	Devices   map[string][]string
	Limits    Limits
}

func component(version string, value any) (*fleetv1.FleetComponent, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, errors.New("invalid installation provenance")
	}
	return &fleetv1.FleetComponent{Version: version, Sha256: fmt.Sprintf("%x", sha256.Sum256(data))}, nil
}

func allows(limit, actual fleet.Delivery) bool {
	switch actual {
	case fleet.DeliveryDeny:
		return true
	case fleet.DeliveryLocal:
		return limit == fleet.DeliveryLocal || limit == fleet.DeliveryReturn
	case fleet.DeliveryReturn:
		return limit == fleet.DeliveryReturn
	default:
		return false
	}
}

func subset(paths, allowed []string) bool {
	for _, name := range paths {
		if !slices.Contains(allowed, name) {
			return false
		}
	}
	return true
}

func withinOutputs(out, limit fleet.Outputs) bool {
	return out.MaxBytes >= 0 && out.MaxBytes <= limit.MaxBytes && subset(out.Paths, limit.Paths) &&
		allows(limit.Return, out.Return) && allows(limit.Dump, out.Dump)
}

func (l Limits) permits(pin ObjectPin) bool {
	switch pin.Use {
	case ToolMaterial:
		return pin.Kind == string(ToolMaterial) && slices.Contains(l.Tools, pin.Path)
	case fleettransport.Code:
		return pin.Kind == blobKind && slices.Contains(l.Code, pin.Path)
	case fleettransport.Comparison:
		if pin.Kind == blobKind {
			return slices.Contains(l.Comparison, pin.Path)
		}
		return (pin.Kind == treeKind || pin.Kind == "commit") && slices.Contains(l.Metadata, pin.OID)
	case fleettransport.WorkingEdit:
		return slices.Contains(l.Edits, pin.Path)
	case fleettransport.Portable:
		return slices.Contains(l.Portable, pin.Path)
	default:
		return false
	}
}

// Index a private approval once per check. A released closure can contain
// hundreds of thousands of paths, each requiring independent approval.
func (l Limits) checker() func(ObjectPin) bool {
	pins := make(map[ObjectPin]bool, len(l.Objects))
	for _, pin := range l.Objects {
		pins[pin] = true
	}
	tools := make(map[string]bool, len(l.Tools))
	for _, name := range l.Tools {
		tools[name] = true
	}
	return func(pin ObjectPin) bool {
		if pin.Use == ToolMaterial {
			return pin.Kind == string(ToolMaterial) && tools[pin.Path]
		}
		if len(pins) > 0 {
			return pins[pin]
		}
		return l.permits(pin)
	}
}

func (w Work) includes(pin ObjectPin) bool {
	binding, profile := w.Binding, w.Profile
	switch pin.Use {
	case ToolMaterial:
		return pin.Commit == binding.Selection.CodeCommit && pin.OID == "" && fleet.ValidSnapshotPath(pin.Path)
	case fleettransport.Code:
		return pin.Commit == binding.Selection.CodeCommit
	case fleettransport.Comparison:
		return w.includesComparison(pin)
	case fleettransport.WorkingEdit:
		return w.includesEdit(pin)
	case fleettransport.Portable:
		for _, name := range profile.Inputs.Portable {
			if pin.Path == path.Join(profile.Tree, name) && pin.Commit == "" && pin.OID == "" && pin.Kind == blobKind {
				return true
			}
		}
	}
	return false
}

func (w Work) includesComparison(pin ObjectPin) bool {
	binding := w.Binding
	return binding.Checkout.Comparison != "" &&
		(pin.Kind == "commit" || pin.Commit == binding.Checkout.Comparison ||
			pin.Kind == treeKind && pin.Commit == binding.Selection.CodeCommit)
}

func (w Work) disclosure(local Limits, policy *fleettransport.Policy) error {
	approved := make(map[ObjectPin]bool)
	ruleAllows, localAllows := w.Rule.checker(), local.checker()
	for _, pin := range w.Scope.Objects {
		if !w.includes(pin) || !ruleAllows(pin) || !localAllows(pin) {
			return errors.New("source or comparison outside authorized work")
		}
		approved[pin] = true
	}
	protected := make(map[string]bool)
	for _, input := range policy.SiteInputs {
		protected[input.SHA256] = true
	}
	for _, secret := range slices.Concat(w.Rule.Limits.Redactions, local.Redactions) {
		if len(secret) == 0 {
			return errors.New("empty redaction")
		}
		policy.Redactions = append(policy.Redactions, bytes.Clone(secret))
	}
	secrets := policy.Redactions
	policy.AllowSource = func(ctx context.Context, material fleettransport.Material) error {
		pin := PinMaterial(material)
		if ctx.Err() != nil || !approved[pin] || protected[pin.SHA256] {
			return errors.New("unauthorized source object")
		}
		for _, secret := range secrets {
			if bytes.Contains(material.Object.Data, secret) || bytes.Contains([]byte(pin.Path), secret) {
				return errors.New("protected material")
			}
		}
		return nil
	}
	return nil
}

// Policy intersects independent service and site restrictions. Refuse a
// wider declaration instead of silently changing the selected workload.
func (w Work) Policy(host fleet.Authority, local LocalPolicy) (fleettransport.Policy, error) {
	var policy fleettransport.Policy
	if err := w.validateDestination(host, local); err != nil {
		return policy, err
	}
	profile := w.Profile
	policy.Outputs = profile.Outputs
	if err := w.siteInputs(host, local, &policy); err != nil {
		return fleettransport.Policy{}, err
	}
	policy.Devices = make(map[string][]string)
	for _, id := range w.Scope.Devices {
		if slices.Contains(host.DeviceIDs, id) && slices.Contains(w.Rule.Limits.Devices, id) &&
			slices.Contains(local.Limits.Devices, id) && len(local.Devices[id]) != 0 {
			policy.Devices[id] = slices.Clone(local.Devices[id])
		}
	}
	policy.Tool = local.Tool
	if policy.Tool.Entry != profile.Toolchain.Entry || policy.Tool.LockSHA256 != profile.Toolchain.LockSHA256 ||
		!proto.Equal(policy.Tool.Runner, w.Binding.Runner) || policy.Tool.TrustDomain == "" {
		return fleettransport.Policy{}, errors.New("unapproved tool or cache domain")
	}
	key, err := component("cache-v1", []string{w.Binding.Selection.Repository, w.Binding.Selection.CommonDir,
		w.Binding.Checkout.Host, w.Binding.Policy.GetSha256(), policy.Tool.Entry, policy.Tool.LockSHA256})
	if err != nil {
		return fleettransport.Policy{}, err
	}
	policy.Tool.Project = key.Sha256
	if disclosureErr := w.disclosure(local.Limits, &policy); disclosureErr != nil {
		return fleettransport.Policy{}, disclosureErr
	}
	return policy, nil
}

func (w Work) siteInputs(host fleet.Authority, local LocalPolicy, policy *fleettransport.Policy) error {
	profile := w.Profile
	policy.SiteInputs = make(map[string]fleettransport.LocalInput)
	for _, name := range profile.Inputs.SiteBound {
		var input fleettransport.LocalInput
		var opaque string
		for id, mapping := range local.Site {
			if mapping.Target != name {
				continue
			}
			if opaque != "" || !fleet.ValidSnapshotPath(id) || strings.ContainsRune(id, '/') {
				return errors.New("ambiguous site mapping")
			}
			opaque, input = id, mapping
		}
		if !proto.Equal(host.Machine, w.Binding.Origin) || profile.Outputs.Return == fleet.DeliveryReturn ||
			profile.Outputs.Dump == fleet.DeliveryReturn || !filepath.IsAbs(input.Path) || input.Target == "" || len(input.SHA256) != 64 {
			return errors.New("site input unavailable or egress forbidden")
		}
		policy.SiteInputs[opaque] = input
	}
	return nil
}

func (w Work) includesEdit(pin ObjectPin) bool {
	binding, profile := w.Binding, w.Profile
	for _, e := range binding.Selection.Edits {
		if path.Join(profile.Tree, e.Path) == pin.Path && slices.Contains(profile.Edits, e.Path) {
			return pin.Commit == "" && pin.OID == "" && (e.Deleted && pin == PinMaterial(fleettransport.Material{
				Use: pin.Use, Object: fleet.SnapshotObject{Path: pin.Path}}) || !e.Deleted && pin.Kind == blobKind && pin.SHA256 == e.SHA256)
		}
	}
	return false
}

func (w Work) validateDestination(host fleet.Authority, local LocalPolicy) error {
	profile := w.Profile
	if !host.Worker || host.Controller || host.Machine.GetMachineId() == "" ||
		(profile.Locality == fleet.LocalityOrigin && !proto.Equal(host.Machine, w.Binding.Origin)) ||
		!withinOutputs(profile.Outputs, w.Scope.Outputs) {
		return errors.New("destination or output outside work scope")
	}
	for _, limit := range []Limits{w.Rule.Limits, local.Limits} {
		if !withinOutputs(profile.Outputs, limit.Outputs) || !subset(profile.Inputs.SiteBound, limit.Site) ||
			profile.Toolchain.Cache == fleet.CacheProject && !limit.ProjectCache {
			return errors.New("output, cache or site escalation")
		}
	}
	return nil
}

// A transfer selector restricts purposes. Only the independently reopened
// occurrence and site can supply the concrete objects for those purposes.
func (r Rule) checker() func(ObjectPin) bool {
	allowed := r.Limits.checker()
	if r.Transfer == nil {
		return allowed
	}
	return func(pin ObjectPin) bool {
		return slices.Contains(r.Transfer.Uses, pin.Use) && (pin.Use != ToolMaterial || allowed(pin))
	}
}

func (w Work) matchesTransfer(rule TransferRule) bool {
	profile := w.Profile
	return rule.Profile == w.Rule.Profile && rule.Report == w.Rule.Report && slices.Equal(rule.Argv, w.Binding.Argv) &&
		withinOutputs(profile.Outputs, rule.Outputs) && slices.Equal(profile.Outputs.Paths, rule.Outputs.Paths) &&
		profile.Locality == fleet.LocalityPortable && profile.Toolchain.Cache == fleet.CacheAttempt &&
		len(
			profile.Inputs.SiteBound,
		) == 0 && !profile.Exclusive.Device && subset(w.Binding.Files, profile.Outputs.Paths) &&
		profile.Outputs.MaxBytes > 0 && slices.Contains(rule.Uses, ToolMaterial)
}

// Disclosure enumerates positive uses at the authenticated checkout. No
// wildcard path or unbound object ID is accepted by the resulting checker.
func (w Work) Disclosure(ctx context.Context, git fleet.LocalResolver, rule TransferRule) (Limits, error) {
	if !w.matchesTransfer(rule) {
		return Limits{}, ErrApprovalStale
	}
	limits := Limits{Outputs: w.Profile.Outputs, Tools: slices.Clone(w.Rule.Limits.Tools)}
	err := w.CheckSource(
		ctx,
		git,
		fleettransport.Policy{AllowSource: func(_ context.Context, m fleettransport.Material) error {
			pin := PinMaterial(m)
			if !slices.Contains(rule.Uses, pin.Use) || !w.includes(pin) {
				return ErrApprovalStale
			}
			switch pin.Use {
			case fleettransport.Code:
				limits.Code = append(limits.Code, pin.Path)
			case fleettransport.Comparison:
				if pin.Kind == blobKind {
					limits.Comparison = append(limits.Comparison, pin.Path)
				} else {
					limits.Metadata = append(limits.Metadata, pin.OID)
				}
			case fleettransport.WorkingEdit:
				limits.Edits = append(limits.Edits, pin.Path)
			case fleettransport.Portable:
				limits.Portable = append(limits.Portable, pin.Path)
			default:
				return ErrApprovalStale
			}
			limits.Objects = append(limits.Objects, pin)
			return nil
		}},
	)
	if err != nil {
		return Limits{}, err
	}
	if len(limits.Code) == 0 {
		return Limits{}, ErrApprovalAbsent
	}
	return limits, nil
}

// AtSite reopens source independently of the saved grant. Site defaults
// stay closed unless this endpoint carries the same installed selector.
func (w Work) AtSite(ctx context.Context, git fleet.LocalResolver, local LocalPolicy) (LocalPolicy, error) {
	if w.Rule.Transfer == nil {
		return local, nil
	}
	for _, rule := range local.Transfers {
		if !equalBuild(rule, *w.Rule.Transfer) {
			continue
		}
		limits, err := w.Disclosure(ctx, git, rule)
		if err != nil {
			return LocalPolicy{}, err
		}
		// A site with an additional concrete allowlist may only narrow
		// the installed selector. The installation-only default has no pins.
		if len(local.Limits.Objects) > 0 && !w.Scope.permitted(local.Limits) {
			return LocalPolicy{}, ErrApprovalStale
		}
		limits.Tools = local.Limits.Tools
		limits.Redactions = local.Limits.Redactions
		if rule.Redaction == RedactionLocal && len(limits.Redactions) == 0 {
			return LocalPolicy{}, ErrApprovalAbsent
		}
		local.Limits = limits
		return local, nil
	}
	return LocalPolicy{}, ErrApprovalAbsent
}
