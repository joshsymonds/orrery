package proof

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// AgreementRevision identifies a Contract and Plan together.
type AgreementRevision struct {
	Contract string `json:"contract"`
	Version  int64  `json:"version"`
	Plan     int64  `json:"plan"`
}

// DeliveryMember identifies one contribution to the combined candidate.
type DeliveryMember struct {
	Change     string            `json:"change"`
	Repository string            `json:"repository"`
	TargetRef  string            `json:"targetRef"`
	Base       string            `json:"base"`
	Candidate  string            `json:"candidate"`
	Resolution string            `json:"resolution"`
	Inputs     string            `json:"inputs"`
	Authorized AgreementRevision `json:"authorized"`
}

// Composition records which tasks are present in a merge under review.
// No composition means the ordinary claim inventory, including on release.
type Composition struct {
	PendingRecipes []string `json:"pendingRecipes,omitempty"`
	Tasks          []int64  `json:"tasks"`
}

// Pending reports whether the lifecycle owner recorded this claim recipe
// before the first contribution reached the branch.
func (c *Composition) Pending(recipe string) bool {
	return c != nil && len(c.Tasks) == 0 && slices.Contains(c.PendingRecipes, recipe)
}

// ActivationSpec comes from the lifecycle owner. Digest fields identify complete
// reviewed or resolved inputs, including ordering in the delivery vector.
type ActivationSpec struct {
	Composition       *Composition              `json:"composition,omitempty"`
	Claim             *ClaimExpectation         `json:"claim,omitempty"`
	ClaimBasis        Basis                     `json:"claimBasis,omitempty"`
	Overlay           []*v1.ProofRecord_Overlay `json:"overlay,omitempty"`
	TaskStage         string                    `json:"taskStage,omitempty"`
	Requirement       string                    `json:"requirement,omitempty"`
	EvidenceRun       string                    `json:"evidenceRun,omitempty"`
	EvidenceDigest    string                    `json:"evidenceDigest,omitempty"`
	WriterStep        string                    `json:"writerStep,omitempty"`
	Solution          string                    `json:"solution,omitempty"`
	Witness           string                    `json:"witness,omitempty"`
	Actor             string                    `json:"actor"`
	Authority         string                    `json:"authority"`
	Host              string                    `json:"host"`
	Repository        string                    `json:"repository"`
	Design            string                    `json:"design"`
	Change            string                    `json:"change"`
	Original          AgreementRevision         `json:"original"`
	Effective         AgreementRevision         `json:"effective"`
	Authorized        AgreementRevision         `json:"authorized"`
	Snapshot          string                    `json:"snapshot"`
	AgreementBase     string                    `json:"agreementBase"`
	ExecutionBase     string                    `json:"executionBase"`
	TargetRef         string                    `json:"targetRef"`
	Candidate         string                    `json:"candidate"`
	DeclarationDigest string                    `json:"declarationDigest"`
	PolicyDigest      string                    `json:"policyDigest"`
	ResolutionDigest  string                    `json:"resolutionDigest"`
	InputDigest       string                    `json:"inputDigest"`
	Delivery          []DeliveryMember          `json:"delivery"`
	Provisional       bool                      `json:"provisional"`
	Task              string                    `json:"task"`
	TaskVersion       int64                     `json:"taskVersion"`
	Try               int64                     `json:"try"`
	Slot              *uint32                   `json:"slot"`
	Node              string                    `json:"node"`
	Attempt           int64                     `json:"attempt"`
	Round             int64                     `json:"round"`
	Generation        int64                     `json:"generation"`
}

// Activation freezes the full identity before it crosses an asynchronous boundary.
type Activation struct{ encoded, key string }

// FreezeActivation takes a value snapshot including the primary slot and delivery vector.
func FreezeActivation(spec ActivationSpec) (Activation, error) {
	if spec.Actor == "" || spec.Authority == "" || spec.Change == "" || spec.Candidate == "" {
		return Activation{}, ErrInvalid
	}
	if (spec.Task == "") == (spec.Node == "") || (spec.Task != "") != (spec.Slot != nil) {
		return Activation{}, ErrInvalid
	}
	data, err := json.Marshal(spec)
	if err != nil {
		return Activation{}, fmt.Errorf("freeze activation: %w", err)
	}
	return Activation{encoded: string(data), key: fmt.Sprintf("activation-v1-%x", sha256.Sum256(data))}, nil
}

// Identity returns the exact JSON stored with the activation.
func (a Activation) Identity() string { return a.encoded }

// Key returns a stable digest or an empty string for an absent identity.
func (a Activation) Key() string { return a.key }

// StageKey separates lifecycle stages and project gates sharing an activation.
type StageKey struct {
	Activation  Activation
	Stage, Gate string
}

// Key returns a stable digest or an empty string for an absent identity.
func (k StageKey) Key() string {
	if k.Stage == "" || k.Activation.Key() == "" {
		return ""
	}
	data := fmt.Sprintf("%s:%d:%s%s", k.Activation.Key(), len(k.Stage), k.Stage, k.Gate)
	return fmt.Sprintf("stage-v1-%x", sha256.Sum256([]byte(data)))
}

// ForRequirement derives the same fulfillment gate on the same delivery
// for another claim. Every other input to the activation stays pinned.
func (k StageKey) ForRequirement(id string) (StageKey, bool) {
	var spec ActivationSpec
	if k.Stage != fulfillmentStage || id == "" || json.Unmarshal([]byte(k.Activation.Identity()), &spec) != nil ||
		spec.Requirement == "" || spec.InputDigest == "" {
		return StageKey{}, false
	}
	spec.Requirement = id
	var err error
	k.Activation, err = FreezeActivation(spec)
	return k, err == nil
}

// Disposition records progress independently of the verdict outcome.
type Disposition string

// Progress dispositions describe one obligation for one receiver.
const (
	Requested    Disposition = "requested"
	Outstanding  Disposition = "outstanding"
	Inapplicable Disposition = "inapplicable"
	Superseded   Disposition = "superseded"
	Settled      Disposition = "settled"
)

// StageProgress links to immutable v1 records. Settlement can include a negative verdict.
type StageProgress struct {
	// Exclusion is hydrated only from a validated stage decision and its measured manifest.
	Exclusion *ReaderExclusion
	// Verdicts is hydrated from VerdictID for this receiver.
	Verdicts                                                        *v1.ProofRecord_Verdicts
	Key                                                             StageKey
	Obligation                                                      string
	Revision                                                        int64
	Disposition                                                     Disposition
	Explanation                                                     string
	RequestID, DecisionID, ApplicationID, VerdictID, RevalidationID string
}

// Resolved reports structural completion only. Inspection must still check
// authority, record kinds, independent verdict and applicability to this receiver.
func (p StageProgress) Resolved() bool {
	if p.Key.Key() == "" || p.Obligation == "" || p.Revision <= 0 {
		return false
	}
	switch p.Disposition {
	case Inapplicable:
		return p.DecisionID != "" && strings.TrimSpace(p.Explanation) != ""
	case Settled:
		return p.RequestID != "" && p.ApplicationID != "" && p.VerdictID != "" &&
			p.Verdicts.GetExecution().GetOutcome() != v1.ProofRecord_OUTCOME_UNSPECIFIED &&
			p.Verdicts.GetAssertion().GetOutcome() != v1.ProofRecord_OUTCOME_UNSPECIFIED
	default:
		return false
	}
}

// StagePreparation checks live authority and freezes a receiver.
type StagePreparation interface {
	PrepareStage(context.Context, RunAuthority, ActivationSpec, StageBinding) (StageKey, error)
}

// StageCompletion records a result or explicitly revisits it for another receiver.
type StageCompletion interface {
	CompleteStage(context.Context, RunAuthority, StageProgress) error
	RevalidateStage(context.Context, RunAuthority, StageProgress, StageKey) (StageProgress, error)
}

// StageInvalidation retires an activation and its outstanding work.
type StageInvalidation interface {
	InvalidateStage(context.Context, RunAuthority, Activation, string) error
}

// DeliveryInspection loads progress for the exact delivery vector.
type DeliveryInspection interface {
	InspectDelivery(context.Context, RunAuthority, Activation) ([]StageProgress, error)
}

// StageService groups the private lifecycle ports.
type StageService interface {
	StagePreparation
	StageCompletion
	StageInvalidation
	DeliveryInspection
	StageDiscovery
	RecipeMaterializer
	StageDecisions
	StageScheduling
}

// UnavailableStages fails closed until the host installs a service.
type UnavailableStages struct{}

// PrepareStage returns ErrUnavailable without granting progress.
func (UnavailableStages) PrepareStage(context.Context, RunAuthority, ActivationSpec, StageBinding) (StageKey, error) {
	return StageKey{}, ErrUnavailable
}

// CompleteStage returns ErrUnavailable without granting progress.
func (UnavailableStages) CompleteStage(context.Context, RunAuthority, StageProgress) error {
	return ErrUnavailable
}

// RevalidateStage returns ErrUnavailable without granting progress.
func (UnavailableStages) RevalidateStage(
	context.Context,
	RunAuthority,
	StageProgress,
	StageKey,
) (StageProgress, error) {
	return StageProgress{}, ErrUnavailable
}

// InvalidateStage returns ErrUnavailable without granting progress.
func (UnavailableStages) InvalidateStage(context.Context, RunAuthority, Activation, string) error {
	return ErrUnavailable
}

// InspectDelivery returns ErrUnavailable without granting progress.
func (UnavailableStages) InspectDelivery(context.Context, RunAuthority, Activation) ([]StageProgress, error) {
	return nil, ErrUnavailable
}

// ReaderExclusion retains the evidence behind an explained regression exclusion.
// It cannot supply an execution or assertion verdict.
type ReaderExclusion struct {
	Request, Decision, Manifest *Record
	Member                      string
}

// SelectionBase separates the reviewed agreement from the checkout used for
// changed-path discovery. Unstaged reads have only the scope's comparison base.
func (a Activation) SelectionBase(scope *v1.ProofRecord_Scope) string {
	if a.encoded == "" {
		return scope.GetBase()
	}
	var spec ActivationSpec
	if json.Unmarshal([]byte(a.encoded), &spec) != nil {
		return ""
	}
	if spec.ExecutionBase == "" {
		return scope.GetBase()
	}
	if scope == nil || !spec.matchesScope(scope) {
		return ""
	}
	return spec.ExecutionBase
}

const (
	takeMainStage    = "take_main"
	releaseStage     = "release"
	fulfillmentStage = "fulfillment"
	integrateStage   = "integrate"
)

// BlockedReader reports a reviewed exclusion whose only missing prerequisite
// is complete coverage. It never authorizes a skip or supplies a verdict.
func (k StageKey) BlockedReader(m *v1.ProofRecord_Manifest, c *v1.ProofRecord_Consumer, member string) []string {
	if k.Stage != takeMainStage || m.GetCoverage() == nil || c.GetScope() == nil || k.ExcludesReader(m, c, member) {
		return nil
	}
	gaps := InputGaps(m)
	if len(gaps) == 0 || !k.Activation.measuredExclusion(m, c, member) {
		return nil
	}
	return gaps
}

// ExcludesReader checks the sealed project inventory, including the case
// where discovery ruled out every member and there is no execution coverage.
func (a Activation) ExcludesReader(
	manifest *v1.ProofRecord_Manifest,
	consumer *v1.ProofRecord_Consumer,
	member string,
) bool {
	if !a.measuredExclusion(manifest, consumer, member) {
		return false
	}
	gaps := InputGaps(manifest)
	return len(gaps) == 0 ||
		len(manifest.Coverage.Members) == 0 && slices.Equal(gaps, []string{"incomplete tree or coverage"})
}

func (a Activation) measuredExclusion(
	manifest *v1.ProofRecord_Manifest,
	consumer *v1.ProofRecord_Consumer,
	member string,
) bool {
	base := a.SelectionBase(consumer.GetScope())
	digest, err := ManifestDigest(manifest)
	if err != nil || digest != manifest.Digest || member == "" || consumer.GetScope().GetRepository() == "" ||
		consumer.Requirement != "" ||
		consumer.Phase == "" ||
		manifest.GetCoverage().GetKind() != consumer.Phase ||
		base == "" || manifest.Coverage.Basis != base ||
		slices.Contains(manifest.Coverage.Members, member) ||
		manifest.Tree == "" {
		return false
	}
	return excludesCandidate(manifest, consumer, member, base)
}
func excludesCandidate(m *v1.ProofRecord_Manifest, consumer *v1.ProofRecord_Consumer, member, base string) bool {
	return measuredCandidate(m, consumer, base) &&
		slices.ContainsFunc(m.SelectionBases, func(i *v1.ProofRecord_Input) bool {
			return i.Name == member && i.Identity == "not applicable"
		})
}

func measuredCandidate(m *v1.ProofRecord_Manifest, consumer *v1.ProofRecord_Consumer, base string) bool {
	identities := map[string]string{}
	for _, in := range m.SelectionBases {
		if in.Sha256 != fmt.Sprintf("%x", sha256.Sum256([]byte(in.Identity))) ||
			strings.TrimSpace(in.Provenance) == "" {
			return false
		}
		identities[in.Name] = in.Identity
	}
	return identities["base"] == base && consumer.Scope.Base != "" && consumer.Scope.Candidate != "" &&
		identities["HEAD"] == consumer.Scope.Candidate && identities["candidate"] == consumer.Scope.Candidate
}

// ExcludesReader includes a sync whose frozen lifecycle inputs have no
// contribution for a measured claim yet. Keep the project inventory intact.
// The decision, uncertainties and mandatory scopes are checked separately.
func (k StageKey) ExcludesReader(m *v1.ProofRecord_Manifest, c *v1.ProofRecord_Consumer, member string) bool {
	return k.Activation.ExcludesReader(m, c, member) || k.PendingClaim(m, c, member)
}

// PendingClaim never applies to an ordinary project check, an unmeasured
// selector, a task, a release, or a merge that contains Change work.
func (k StageKey) PendingClaim(m *v1.ProofRecord_Manifest, c *v1.ProofRecord_Consumer, member string) bool {
	if k.Stage != takeMainStage || !measuredClaim(m, c, member) {
		return false
	}
	var spec ActivationSpec
	if json.Unmarshal([]byte(k.Activation.Identity()), &spec) != nil || !spec.Composition.Pending(m.Recipe) ||
		spec.InputDigest == "" || spec.Task != "" || len(spec.Delivery) > 0 ||
		spec.DeclarationDigest != m.DeclarationSha256 || !spec.matchesScope(c.Scope) ||
		m.Coverage.Basis != spec.ExecutionBase {
		return false
	}
	return measuredCandidate(m, c, spec.ExecutionBase)
}

func measuredClaim(m *v1.ProofRecord_Manifest, c *v1.ProofRecord_Consumer, member string) bool {
	if c.GetPhase() != "claim" || c.Task != "" || c.Requirement != "" ||
		c.GetScope().GetRepository() == "" || m.GetCoverage().GetKind() != c.Phase ||
		!slices.Equal(m.Coverage.Members, []string{member}) || member == "" ||
		len(m.Coverage.Gaps) != 0 || len(InputGaps(m)) != 0 {
		return false
	}
	digest, err := ManifestDigest(m)
	return err == nil && digest == m.Digest
}

// AllowsExclusion rechecks the receiving activation and ruling at each barrier.
func (p StageProgress) AllowsExclusion(scopes ...Scope) bool {
	required := false
	for _, s := range scopes {
		if s.Always || s.Fresh {
			return false
		}
		required = required || s.Required
	}
	if !p.Resolved() || p.Disposition != Inapplicable {
		return false
	}
	exclusion := p.Exclusion
	if exclusion == nil {
		return !required
	}
	if !p.exclusionLinks(exclusion) {
		return false
	}
	return p.exclusionChoice(exclusion, scopes)
}
func (p StageProgress) exclusionChoice(exclusion *ReaderExclusion, scopes []Scope) bool {
	receiver := exclusion.Request.GetRequest().GetReceiver()
	for _, s := range scopes {
		if !slices.Contains(s.Phases, receiver.Phase) {
			return false
		}
	}
	choice := exclusion.Decision.GetDecision().GetSelection().Dispositions[0]
	return choice.GetObligationId() != "" && choice.Action == string(Inapplicable) &&
		choice.State == v1.ProofRecord_OUTCOME_NOT_APPLICABLE &&
		choice.Reason == p.Explanation &&
		exclusion.Decision.Reason == choice.Reason &&
		len(choice.Uncertainties) == 0 &&
		len(choice.Coverage.GetGaps()) == 0
}

func (p StageProgress) exclusionLinks(exclusion *ReaderExclusion) bool {
	var spec ActivationSpec
	if json.Unmarshal([]byte(p.Key.Activation.Identity()), &spec) != nil {
		return false
	}
	req, dec, manifest := exclusion.Request.GetRequest(), exclusion.Decision.GetDecision(), exclusion.Manifest.GetManifest()
	consumer := req.GetReceiver()
	choices := dec.GetSelection().GetDispositions()
	if !p.Key.ExcludesReader(manifest, consumer, exclusion.Member) || len(choices) != 1 ||
		!exclusion.clean() {
		return false
	}
	if !spec.matchesScope(consumer.Scope) ||
		spec.DeclarationDigest != manifest.DeclarationSha256 || consumer.Obligation != p.Obligation || exclusion.Request.Id != p.RequestID || p.RequestID == "" ||
		exclusion.Decision.Id != p.DecisionID || dec.RequestRecordId != p.RequestID || exclusion.Manifest.Id == "" ||
		!slices.Equal(req.GetSelection().GetManifestIds(), []string{exclusion.Manifest.Id}) ||
		!slices.Equal(req.GetSelection().GetObligationIds(), []string{choices[0].GetObligationId()}) {
		return false
	}
	return true
}
func (x *ReaderExclusion) clean() bool {
	return len(x.Decision.Uncertainties) == 0 && len(x.Request.GetRequest().GetSelection().GetRisks()) == 0
}
func (s ActivationSpec) matchesScope(c *v1.ProofRecord_Scope) bool {
	return s.Candidate == c.Candidate && s.AgreementBase == c.Base && s.Change == c.Change &&
		s.Repository == c.Repository
}

// WitnessIdentity binds a solution to the latest pre-fix decisions.
func WitnessIdentity(key StageKey, rows []StageProgress) string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Key == key {
			ids = append(ids, row.VerdictID)
		}
	}
	slices.Sort(ids)
	return fmt.Sprintf("%s/%x", key.Key(), sha256.Sum256([]byte(fmt.Sprintf("%q", ids))))
}

func ordinaryCheckPhase(phase string) bool {
	return phase == "check" || phase == "check-changed"
}

// ReusableCheck limits completed evidence to ordinary gate observations.
// A required check still needs its own current applicability and review.
func ReusableCheck(ob *v1.ProofRecord_Obligation, checks ...BoundCheck) bool {
	phase := ob.GetConsumer().GetPhase()
	// Legacy sibling reuse predates the project mapping.
	mapped := slices.ContainsFunc(checks, func(c BoundCheck) bool { return c.Phase == phase })
	return (mapped || ordinaryCheckPhase(phase)) && !ob.Fresh && !ob.Always && !ob.AfterRelease &&
		ob.Claim == ""
}

// FulfillmentCheck permits a shared measurement of an ordinary check.
// An assertion about the delivery still belongs to its own Requirement.
func FulfillmentCheck(ob *v1.ProofRecord_Obligation) bool {
	c := ob.GetConsumer()
	return c.GetRequirement() != "" && c.Task == "" && ordinaryCheckPhase(c.Phase) &&
		!ob.Fresh && !ob.Always && !ob.AfterRelease
}

// CheckProducer is a hint for a verifier. It grants no access to outputs,
// admission, recovery or cancellation of the producer's attempt.
type CheckProducer struct {
	Previous     string
	PreviousAt   int64
	Stage, State string
	Since        int64
	Run          Fence
}

// ErrCheckRunning leaves a composition unresolved while its original owner recovers.
const ErrCheckRunning ProtocolError = "matching project check is recovering"
