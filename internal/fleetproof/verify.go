package fleetproof

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Verifier checks an already authenticated, redacted Trace. Synthetic traces
// can prove fixture assertions here; the reader must enforce live origin.
type Verifier struct{}

var _ TraceChecks = Verifier{}

const (
	projectCount = 4
	journal      = v1.ProofSource_PROOF_SOURCE_JOURNAL
	destination  = v1.ProofSource_PROOF_SOURCE_DESTINATION
	origin       = v1.ProofSource_PROOF_SOURCE_ORIGIN
	collector    = v1.ProofSource_PROOF_SOURCE_COLLECTOR
	provider     = v1.ProofSource_PROOF_SOURCE_PROVIDER
	billing      = v1.ProofSource_PROOF_SOURCE_BILLING
	operator     = v1.ProofSource_PROOF_SOURCE_OPERATOR
	policy       = v1.ProofSource_PROOF_SOURCE_POLICY
	success      = fv.FleetOutcome_FLEET_OUTCOME_SUCCEEDED
	failed       = fv.FleetOutcome_FLEET_OUTCOME_FAILED
	interrupted  = fv.FleetOutcome_FLEET_OUTCOME_INTERRUPTED
	lost         = fv.FleetOutcome_FLEET_OUTCOME_LOST
)

type stamp = timestamppb.Timestamp
type observation = v1.ProofObservation
type record = fv.FleetRecord

// A check carries only the coordinates to publish on failure. Copies share
// the verdict, not the cursor: a later gap cannot hide a contradiction.
type check struct {
	verdict *Verdict
	where   Finding
}

func (c check) at(rec *record) check {
	c.where.RecordID = rec.GetRecordId()
	return c
}

func (c check) fact(obs *observation) check {
	c.where.ObservationID = obs.GetObservationId()
	c.where.RequestID = obs.GetRequestId()
	c.where.RecordID = obs.GetRecordId()
	return c
}

func (c check) add(outcome Outcome, code string) {
	if c.verdict.Outcome != Contradictory {
		c.verdict.Outcome = outcome
	}
	c.where.Outcome, c.where.Code = outcome, code
	c.verdict.Findings = append(c.verdict.Findings, c.where)
}

func (c check) need(ok bool, code string) {
	if !ok {
		c.add(Incomplete, code)
	}
}

func (c check) require(ok bool, code string) {
	if !ok {
		c.add(Contradictory, code)
	}
}

func (c check) flag(actual *bool, want bool, code string) {
	if actual == nil {
		c.add(Incomplete, code)
		return
	}
	c.require(*actual == want, code)
}

func (c check) text(actual, want, code string) {
	if actual == "" || want == "" {
		c.add(Incomplete, code)
		return
	}
	c.require(actual == want, code)
}

func (c check) ordered(start, end *stamp, code string) {
	if !start.IsValid() || !end.IsValid() {
		c.add(Incomplete, code)
		return
	}
	c.require(!end.AsTime().Before(start.AsTime()), code)
}

func digestOK(value string) bool {
	const hexSize = 2 * sha256.Size
	_, err := hex.DecodeString(value)
	return len(value) == hexSize && err == nil && value == strings.ToLower(value)
}

func complete(names ...string) bool {
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return false
		}
	}
	return true
}

func objectIDs(values ...string) bool {
	const sha1Hex = 40
	for _, value := range values {
		if len(value) != sha1Hex && len(value) != 2*sha256.Size {
			return false
		}
		if _, err := hex.DecodeString(value); err != nil {
			return false
		}
	}
	return true
}

func componentOK(component *fv.FleetComponent) bool {
	return component.GetVersion() != "" && digestOK(component.GetSha256())
}

func machineOK(machine *fv.FleetMachine) bool {
	return complete(machine.GetMachineId(), machine.GetIncarnation())
}

func (c check) pins(pins *fv.FleetPins) {
	code, manifest := pins.GetCodeRevision(), pins.GetDeclaration()
	c.need(objectIDs(code.GetCommit(), code.GetTree(), manifest.GetCommit(), manifest.GetTree(), manifest.GetBlob()) &&
		complete(pins.GetProfile(), pins.GetToolEntry(), pins.GetLockPath()), "declaration-pins")
	c.need(digestOK(manifest.GetSha256()) && digestOK(pins.GetLockSha256()), "declaration-digest")
	c.need(
		componentOK(pins.GetRunner()) && componentOK(pins.GetCapabilities()) && componentOK(pins.GetPolicy()),
		"components",
	)
	c.need(pins.GetDeclarationVersion() != 0, "declaration-version")
	switch pins.GetSource() {
	case fv.FleetSource_FLEET_SOURCE_PROJECT:
		c.text(manifest.GetCommit(), code.GetCommit(), "manifest-base")
		c.text(manifest.GetTree(), code.GetTree(), "manifest-tree")
	case fv.FleetSource_FLEET_SOURCE_INSTALLED:
		c.need(pins.GetDeclarationRef() != "", "installed-ref")
	default:
		c.require(false, "undeclared-work")
	}
}

func (c check) deployment(tuple *v1.ProofTuple) {
	c.need(componentOK(tuple.GetInstallation()) && componentOK(tuple.GetDeployment()) &&
		digestOK(tuple.GetScenarioSha256()), "deployment-fingerprint")
	c.need(len(tuple.GetReleases()) != 0, "releases")
	seen := map[string]bool{}
	for _, release := range tuple.GetReleases() {
		id := release.GetChangeId()
		c.need(complete(id) && objectIDs(release.GetDeliveredCommit(), release.GetDeployedCommit()) &&
			componentOK(release.GetRelease()), "release-fingerprint")
		c.require(!seen[id], "duplicate-change")
		seen[id] = true
	}
}

func (c check) profiles(tuple *v1.ProofTuple) map[string]*v1.ProofProfile {
	profiles := map[string]*v1.ProofProfile{}
	slots, projects := map[string]string{}, map[string]string{}
	for _, profile := range tuple.GetProfiles() {
		id, slot, project := profile.GetWorkloadId(), profile.GetSlot(), profile.GetProjectId()
		c.where.WorkloadID = id
		c.need(complete(id, slot, project, profile.GetPlatform()) && len(profile.GetTools()) > 0, "profile")
		c.need(digestOK(profile.GetInvocationSha256()) && digestOK(profile.GetWorktreeSha256()) &&
			digestOK(profile.GetInputSha256()), "profile-digests")
		c.require(profiles[id] == nil, "duplicate-workload")
		c.require(
			(slots[slot] == "" || slots[slot] == project) && (projects[project] == "" || projects[project] == slot),
			"project-alias",
		)
		c.pins(profile.GetPins())
		profiles[id], slots[slot], projects[project] = profile, project, slot
	}
	c.need(len(projects) >= projectCount, "four-projects")
	c.require(len(projects) <= projectCount, "extra-project")
	return profiles
}

// Compare checks all installed bindings, not only release names or versions.
func (Verifier) Compare(exercised, current *v1.ProofTuple) Verdict {
	verdict := Verdict{Outcome: Proven}
	check{verdict: &verdict}.compare(exercised, current)
	return verdict
}

func (c check) compare(exercised, current *v1.ProofTuple) map[string]*v1.ProofProfile {
	c.deployment(exercised)
	c.need(current != nil, "current-deployment")
	if current != nil && exercised != nil {
		c.require(proto.Equal(exercised, current), "stale-deployment")
	}
	return c.profiles(exercised)
}

type audit struct {
	check
	exercise                                        *v1.FleetExercise
	requests                                        map[string]*request
	attempts                                        []*attempt
	grants, effects, work                           map[string]bool
	remote, denial, correction, partial, superseded bool
	packed, waited, preserved, stalled, gpu         bool
	outcomes                                        map[fv.FleetOutcome]bool
}

type request struct {
	check
	history  *v1.ProofHistory
	profile  *v1.ProofProfile
	records  map[string]*record
	retired  map[string]bool
	runs     map[string]*attempt
	accepted int
}

type attempt struct {
	*request
	start, lease, release, result, sample *record
	facts                                 []*observation
	execution                             *v1.ProofDestination
	instance                              string
	cleanup, late, accepted               *observation
}

// Common verifies the complete mixed exercise without consulting any adapter.
func (Verifier) Common(trace Trace) Verdict {
	ex := trace.Exercise
	verdict := Verdict{Outcome: Proven}
	audit := &audit{
		check:    check{verdict: &verdict},
		exercise: ex,
		requests: map[string]*request{},
		grants:   map[string]bool{},
		effects:  map[string]bool{},
		work:     map[string]bool{},
		outcomes: make(map[fv.FleetOutcome]bool),
	}
	audit.envelope(trace.Ref)
	audit.index(audit.compare(ex.GetExercised(), trace.Current))
	audit.observations()
	for _, run := range audit.attempts {
		audit.inspect(run)
	}
	audit.competition()
	audit.lifecycle()
	audit.coverage()
	return verdict
}

func (a *audit) envelope(ref *v1.FleetReceiptRef) {
	ex := a.exercise
	a.need(ex != nil && ref != nil && digestOK(ref.GetSha256()), "receipt")
	a.text(ex.GetReceiptId(), ref.GetReceiptId(), "receipt-id")
	if ex == nil {
		return
	}
	a.require(ex.Version == Version && (ref == nil || ref.Version == Version), "receipt-version")
	a.need(complete(ex.ExerciseId, ex.Scenario.GetScenarioId()) && ex.Scenario.GetVersion() != 0, "scenario")
	a.require(ex.Provenance == v1.ProofProvenance_PROOF_PROVENANCE_LIVE ||
		ex.Provenance == v1.ProofProvenance_PROOF_PROVENANCE_SYNTHETIC, "provenance")
	a.ordered(ex.Started, ex.Ended, "exercise-time")
	a.need(len(ex.GapCodes) == 0, "collection-gap")
}

func (a *audit) index(profiles map[string]*v1.ProofProfile) {
	seen := map[string]bool{}
	queue := ""
	for _, history := range a.exercise.GetHistories() {
		id, name := history.GetRequestId(), history.GetWorkloadId()
		req := &request{history: history, profile: profiles[name], records: map[string]*record{},
			check: check{verdict: a.verdict, where: Finding{WorkloadID: name, RequestID: id}},
			runs:  map[string]*attempt{}, retired: map[string]bool{}}
		req.require(a.requests[id] == nil, "duplicate-request")
		req.require(req.profile != nil, "unknown-workload")
		if history == nil || req.profile == nil {
			continue
		}
		if queue == "" {
			queue = history.QueueId
		}
		req.text(history.QueueId, queue, "queue")
		seen[name] = true
		a.requests[id] = req
		a.admission(req)
		a.journal(req)
	}
	for _, profile := range a.exercise.GetExercised().GetProfiles() {
		a.need(seen[profile.GetWorkloadId()], "missing-workload")
	}
}

func (a *audit) admission(req *request) {
	history, profile := req.history, req.profile
	req.require(history.Source == journal, "journal-source")
	req.ordered(a.exercise.Started, history.Arrived, "arrival")
	req.ordered(history.Observed, a.exercise.Ended, "journal-snapshot")
	req.require(proto.Equal(history.Pins, profile.Pins), "request-pins")
	req.text(history.InvocationSha256, profile.InvocationSha256, "request-invocation")
	req.need(machineOK(history.Origin) && history.OriginOnly != nil, "origin")
	req.need(len(history.Keys) > 0, "work-key")
	for _, key := range history.Keys {
		req.text(key.GetRepository(), profile.ProjectId, "work-project")
		req.need(key.GetWorkId() != "", "work-id")
		_, known := fv.FleetWorkKind_name[int32(key.GetKind())]
		req.require(known && key.GetKind() != 0, "work-kind")
		identity := key.GetRepository() + "\x00" + key.GetKind().String() + "\x00" + key.GetWorkId()
		req.require(!a.work[identity], "duplicate-work")
		a.work[identity] = true
	}
	req.dimensions(history.Minimum)
	req.dimensions(history.Estimate)
}

func (a *audit) coverage() {
	a.need(a.remote, "remote-work")
	a.need(a.denial, "movement-denial")
	a.need(a.packed, "cpu-overlap")
	a.need(a.waited, "exclusive-wait-service")
	a.need(a.preserved, "pressure-relief")
	a.need(a.stalled, "stuck-dump")
	a.need(a.superseded, "superseding-evidence")
	a.need(a.partial, "partial-estimate")
	a.need(a.correction, "estimate-correction")
	a.need(a.gpu, "gpu-measurement")
	a.need(
		a.outcomes[success] && a.outcomes[failed] && (a.outcomes[interrupted] || a.outcomes[lost]),
		"attempt-outcomes",
	)
}

func containsAll(have, want []string) bool {
	for _, item := range want {
		if item == "" || !slices.Contains(have, item) {
			return false
		}
	}
	return true
}
