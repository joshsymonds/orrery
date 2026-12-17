package proof

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

const verified = v1.ProofRecord_OUTCOME_SUCCEEDED

// InspectInputs is injected by the host. Read the checkout and discovery results
// for this candidate, including explicit inventories for empty input classes.
type InspectInputs func(context.Context, RunAuthority, InputRequest) (*v1.ProofRecord_Manifest, error)

// Resolve verifies a host inventory and retains every discovery gap.
func (inspect InspectInputs) Resolve(ctx context.Context, auth RunAuthority, req InputRequest) (ResolvedInputs, error) {
	resolved := ResolvedInputs{InputRequest: req}
	if inspect == nil || req.Requested == nil || auth.Isolation == "" {
		return resolved, ErrUnavailable
	}
	if _, err := RunConsumerKey(req.Receiver); err != nil {
		return resolved, err
	}
	a := auth.Access
	if a.Authorizer == nil || a.Principal.ID == "" || a.Principal.Kind == "" {
		return resolved, ErrForbidden
	}
	if err := a.Authorizer.AuthorizeProof(ctx, a.Principal, req.Receiver.Scope, nil); err != nil {
		return resolved, fmt.Errorf("%w: %w", ErrForbidden, err)
	}
	manifest, err := inspect(ctx, auth, InputRequest{proto.CloneOf(req.Receiver), proto.CloneOf(req.Requested)})
	if err != nil {
		return resolved, fmt.Errorf("inspect inputs: %w", err)
	}
	if manifest == nil {
		return resolved, ErrUnavailable
	}
	manifest = proto.CloneOf(manifest)
	want := req.Requested
	if commandChanged(manifest, want) {
		return resolved, ErrIntegrity
	}
	manifest.RequestedOverlays = proto.CloneOf(want).RequestedOverlays
	resolved.Unknowns = InputGaps(manifest)
	if manifest.Coverage == nil {
		manifest.Coverage = new(v1.ProofRecord_Coverage)
	}
	manifest.Coverage.Gaps = slices.Clone(resolved.Unknowns)
	manifest.Digest, err = ManifestDigest(manifest)
	resolved.Actual = manifest
	return resolved, err
}

// ManifestDigest excludes only its own field.
func ManifestDigest(manifest *v1.ProofRecord_Manifest) (string, error) {
	if manifest == nil {
		return "", ErrInvalid
	}
	copyManifest := proto.CloneOf(manifest)
	copyManifest.Digest = ""
	data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(copyManifest)
	if err != nil {
		return "", fmt.Errorf("manifest: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func digestOK(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == sha256.Size*2 && err == nil
}

type inventory struct {
	name string
	rows []*v1.ProofRecord_Input
}

func inventories(manifest *v1.ProofRecord_Manifest) []inventory {
	return []inventory{
		{"sources", manifest.Sources},
		{"selection_bases", manifest.SelectionBases},
		{"dependencies", manifest.Dependencies},
		{"toolchain", manifest.Toolchain},
		{"environment", manifest.Environment},
		{"config", manifest.Config},
		{"external", manifest.External},
	}
}

// InputGaps treats missing discovery as unknown. Generated files belong to
// sources and runtime data to external. Empty sets need a measured inventory.
func InputGaps(manifest *v1.ProofRecord_Manifest) []string {
	gaps := slices.Clone(manifest.GetCoverage().GetGaps())
	if manifest.GetRecipe() == "" || len(manifest.GetArgv()) == 0 || manifest.GetDirectory() == "" ||
		!digestOK(manifest.GetDeclarationSha256()) {
		gaps = append(gaps, "missing pinned command")
	}
	if manifest.GetTree() == "" || manifest.GetCoverage().GetKind() == "" || manifest.GetCoverage().GetBasis() == "" ||
		len(manifest.GetCoverage().GetMembers()) == 0 {
		gaps = append(gaps, "incomplete tree or coverage")
	}
	if manifest == nil {
		return gaps
	}
	gaps = inventoryGaps(gaps, manifest)
	gaps = overlayGaps(gaps, manifest)
	slices.Sort(gaps)
	return slices.Compact(gaps)
}

// ApplicationSide pins the claim and witness independently for each revision.
type ApplicationSide struct {
	RequiredInputs                                 []Input
	Declaration, Obligation, Expectation, Manifest *Record
}

// ApplicationEvidence contains no inherited verdict.
type ApplicationEvidence struct {
	// OwnExecution is set after the store validates the receiving stage's physical reservation.
	OwnExecution bool
	// NegativeControl admits an observed failure for judgment, never as an assertion verdict.
	NegativeControl      bool
	Source, Receiver     ApplicationSide
	Attempt, Observation *Record
}

// Citations returns the exact records to send to the responder.
func (e ApplicationEvidence) Citations() []*Record {
	source, receiver := e.Source, e.Receiver
	return []*Record{
		source.Declaration,
		source.Obligation,
		source.Expectation,
		source.Manifest,
		e.Attempt,
		e.Observation,
		receiver.Declaration,
		receiver.Obligation,
		receiver.Expectation,
		receiver.Manifest,
	}
}

func (side ApplicationSide) gaps() []string {
	manifest := side.Manifest.GetManifest()
	gaps := InputGaps(manifest)
	names := map[string]bool{}
	for _, group := range inventories(manifest) {
		for _, input := range group.rows {
			names[input.GetName()] = true
		}
	}
	for _, declared := range side.RequiredInputs {
		if declared.Required && !names[declared.Name] {
			gaps = append(gaps, "missing declared "+declared.Kind+" "+declared.Name)
		}
	}
	if !slices.Contains(manifest.Coverage.GetMembers(), side.Expectation.GetExpectation().Member) {
		gaps = append(gaps, "uncovered "+side.Expectation.Id)
	}
	return gaps
}

// Gaps checks physical witness availability, leaving assertion judgment to review.
func (e ApplicationEvidence) Gaps() []string {
	gaps := append(e.Source.gaps(), e.Receiver.gaps()...)
	if e.Receiver.Obligation.GetObligation().Fresh && !e.OwnExecution {
		gaps = append(gaps, "independent execution required")
	}
	obs := e.Observation.GetObservation()
	witness := e.Source.Expectation.GetExpectation()
	if obs.Truncated || obs.Coverage.GetBasis() == "" || !slices.Contains(obs.Coverage.GetMembers(), witness.Member) {
		gaps = append(gaps, "incomplete observation coverage")
	}
	gaps = append(gaps, obs.Coverage.GetGaps()...)
	count := 0
	for _, member := range obs.Members {
		if member.Name != witness.Member {
			continue
		}
		count++
		if !e.measured(member, obs) ||
			member.Witness != witness.Witness ||
			!hasOutput(member.Outputs, witness.Artifact) {
			gaps = append(gaps, "unverified witness "+witness.Witness)
		}
	}
	if count != 1 {
		gaps = append(gaps, "missing or ambiguous member "+witness.Member)
	}
	return gaps
}

func hasOutput(outputs []*v1.ProofRecord_Output, artifact string) bool {
	return slices.ContainsFunc(outputs, func(o *v1.ProofRecord_Output) bool {
		return o.Integrity == verified && (artifact == "" || o.Kind == "artifact" && o.Name == artifact)
	})
}

// Differences indexes changed fields by both immutable record IDs. The full
// values remain inspectable even for repeated inputs, overlays and commands.
func (e ApplicationEvidence) Differences() []*v1.ProofRecord_Input {
	var out []*v1.ProofRecord_Input
	source, receiver := e.Source, e.Receiver
	compare := func(left, right *Record, a, b proto.Message) {
		first, second := a.ProtoReflect(), b.ProtoReflect()
		fields := first.Descriptor().Fields()
		for i := range fields.Len() {
			field := fields.Get(i)
			if field.Name() == "digest" || first.Get(field).Equal(second.Get(field)) {
				continue
			}
			out = append(
				out,
				&v1.ProofRecord_Input{
					Name:       string(field.FullName()),
					Identity:   right.Id,
					Provenance: left.Id,
					State:      verified,
				},
			)
		}
	}
	compare(source.Manifest, receiver.Manifest, source.Manifest.GetManifest(), receiver.Manifest.GetManifest())
	compare(
		source.Obligation,
		receiver.Obligation,
		source.Obligation.GetObligation(),
		receiver.Obligation.GetObligation(),
	)
	compare(
		source.Expectation,
		receiver.Expectation,
		source.Expectation.GetExpectation(),
		receiver.Expectation.GetExpectation(),
	)
	compare(
		source.Declaration,
		receiver.Declaration,
		source.Declaration.GetDeclaration(),
		receiver.Declaration.GetDeclaration(),
	)
	return out
}

// CheckDecision checks the model's binding and explanation, never infers equivalence.
func (e ApplicationEvidence) CheckDecision(req, decision *Record) error {
	choice := decision.GetDecision().GetApplicability()
	if choice == nil || decision.GetDecision().RequestRecordId != req.Id || decision.RequestId != req.RequestId ||
		!proto.Equal(decision.Scope, req.Scope) ||
		!proto.Equal(choice.Receiver, req.GetRequest().Receiver) ||
		choice.ObservationId != e.Observation.Id ||
		strings.TrimSpace(decision.Reason) == "" {
		return ErrInvalid
	}
	if choice.Applicable == verified && !e.explained(req, decision) {
		return ErrForbidden
	}
	return nil
}

func (e ApplicationEvidence) explained(req, decision *Record) bool {
	coverage := decision.GetDecision().GetApplicability().Coverage
	return len(req.Uncertainties) == 0 && len(e.Gaps()) == 0 && len(decision.Uncertainties) == 0 &&
		strings.TrimSpace(coverage.GetBasis()) != "" && len(coverage.GetGaps()) == 0 &&
		slices.Equal(coverage.GetMembers(), req.GetRequest().GetApplicability().Required.Members)
}

func commandChanged(manifest, want *v1.ProofRecord_Manifest) bool {
	return manifest.Recipe != want.Recipe || !slices.Equal(manifest.Argv, want.Argv) ||
		manifest.Directory != want.Directory ||
		manifest.DeclarationSha256 != want.DeclarationSha256
}

func inventoryGaps(gaps []string, manifest *v1.ProofRecord_Manifest) []string {
	for _, group := range inventories(manifest) {
		if len(group.rows) == 0 {
			gaps = append(gaps, "missing "+group.name)
		}
		seen := map[string]bool{}
		for _, i := range group.rows {
			if i.GetName() == "" || seen[i.Name] || i.State != verified || i.Identity == "" || i.Provenance == "" ||
				!digestOK(i.Sha256) {
				gaps = append(gaps, group.name+": "+i.GetName())
			}
			seen[i.GetName()] = true
		}
	}
	return gaps
}

func overlayGaps(gaps []string, manifest *v1.ProofRecord_Manifest) []string {
	for _, list := range [][]*v1.ProofRecord_Overlay{manifest.RequestedOverlays, manifest.ActualOverlays} {
		for _, o := range list {
			if o.GetPath() == "" || o.Operation == "" || o.Mode == "" || !digestOK(o.Sha256) {
				gaps = append(gaps, "unresolved overlay "+o.GetPath())
			}
		}
	}
	if !slices.EqualFunc(
		manifest.RequestedOverlays,
		manifest.ActualOverlays,
		func(a, b *v1.ProofRecord_Overlay) bool { return proto.Equal(a, b) },
	) {
		gaps = append(gaps, "requested overlay differs from actual")
	}
	return gaps
}

func (e ApplicationEvidence) measured(m *v1.ProofRecord_Member, obs *v1.ProofRecord_Observation) bool {
	return m.State == verified ||
		m.State == v1.ProofRecord_OUTCOME_FAILED &&
			(e.NegativeControl || e.OwnExecution && obs.Coverage.GetKind() == MemberReport)
}
