package fleetproof

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Model the independent whole-trace verdict. These tests exercise the
// additional contribution obligations, not provider or deployment checks.
type contributionCommon struct{ common, compare Outcome }

func (cc contributionCommon) Common(Trace) Verdict { return Verdict{Outcome: cc.common} }
func (cc contributionCommon) Compare(*v1.ProofTuple, *v1.ProofTuple) Verdict {
	return Verdict{Outcome: cc.compare}
}

type contributionFixture struct {
	Trace
	common                                         contributionCommon
	oracle, strict, check, suite, probe            *v1.ProofHistory
	gpu, source, device, execution, accept, denial *v1.ProofObservation
}

func (fixture *contributionFixture) verify(selector string) Verdict {
	return (Contributions{Checks: fixture.common}).Contribution(fixture.Trace, selector)
}

func contributionDigest(label string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(label))) }

func newContributionFixture(t *testing.T) *contributionFixture {
	t.Helper()
	exercise := prooftest.FourSlots(t)
	fixture := &contributionFixture{
		Trace:  Trace{Exercise: exercise},
		common: contributionCommon{Proven, Proven},
		oracle: exercise.Histories[0],
		strict: exercise.Histories[1],
	}
	for _, obs := range exercise.Observations {
		switch {
		case obs.GetDevice() != nil:
			fixture.device = obs
		case obs.GetDestination() != nil && obs.RequestId == fixture.oracle.RequestId:
			fixture.execution = obs
		case obs.GetAcceptance() != nil && obs.RequestId == fixture.strict.RequestId:
			fixture.accept = obs
		case obs.GetWorkload() != nil && obs.RequestId == fixture.oracle.RequestId:
			fixture.gpu = obs
		case obs.GetWorkload() != nil && obs.RequestId == fixture.strict.RequestId:
			fixture.source = obs
		}
	}
	fixture.device.GetDevice().FreeBytes = proto.Int64(0)
	fixture.check = fixture.addGate("oracle-check", 0)
	fixture.suite = fixture.addGate("strict-suite", 1)
	fixture.probe = fixture.addGate("relocation", 1)
	fixture.addRefusal()
	for _, hist := range exercise.Histories {
		board := hist.Records[0].GetBoard()
		board.RequestIds = append(
			board.RequestIds,
			fixture.check.RequestId,
			fixture.suite.RequestId,
			fixture.probe.RequestId,
		)
		if err := ValidateLinks(hist); err != nil {
			t.Fatal(err)
		}
	}
	fixture.Current = proto.CloneOf(exercise.Exercised)
	return fixture
}

func (fixture *contributionFixture) addGate(role string, index int) *v1.ProofHistory {
	exercise := fixture.Exercise
	profile := proto.CloneOf(exercise.Exercised.Profiles[index])
	profile.WorkloadId, profile.InvocationSha256, profile.Pins.Profile = role, contributionDigest(role), role
	profile.DeviceFamily, profile.Icd, profile.ForkSha256 = "", "", ""
	profile.RequiredHeapBytes, profile.ExclusiveResources = nil, nil
	profile.SiteBound = proto.Bool(role == "relocation")
	exercise.Exercised.Profiles = append(exercise.Exercised.Profiles, profile)
	template := exercise.Histories[2]
	hist := proto.CloneOf(template)
	hist.WorkloadId, hist.RequestId, hist.Pins, hist.InvocationSha256 = role, "request-"+role, proto.CloneOf(
		profile.Pins,
	), profile.InvocationSha256
	hist.Keys[0].Repository, hist.Keys[0].WorkId = profile.ProjectId, role
	exercise.Histories = append(exercise.Histories, hist)
	for _, record := range hist.Records {
		record.RequestId = hist.RequestId
		if lease := record.GetLease(); lease != nil {
			lease.GrantId, lease.HolderId = "grant-"+role, "holder-"+role
		}
		if attempt := record.GetAttempt(); attempt != nil {
			attempt.GrantId, attempt.HolderId = "grant-"+role, "holder-"+role
		}
	}
	if role == "relocation" {
		return hist
	}
	report := hist.Records[5].Evidence[0]
	report.ArtifactId, report.Sha256 = "report-"+role, contributionDigest("report-"+role)
	for _, original := range exercise.Observations {
		if original.RequestId != template.RequestId {
			continue
		}
		obs := proto.CloneOf(original)
		obs.RequestId, obs.ObservationId = hist.RequestId, obs.ObservationId+"-"+role
		obs.GrantId, obs.HolderId = "grant-"+role, "holder-"+role
		switch {
		case obs.GetDestination() != nil:
			dest := obs.GetDestination()
			dest.Pins, dest.BaseCommit, dest.InvocationSha256 = proto.CloneOf(
				profile.Pins,
			), profile.Pins.CodeRevision.Commit, profile.InvocationSha256
			dest.InputSha256, dest.WorktreeSha256 = profile.InputSha256, profile.WorktreeSha256
			dest.CacheId, dest.ProcessId = "cache-"+role, "process-"+role
		case obs.GetWorkload() != nil:
			obs.GetWorkload().InvocationSha256, obs.GetWorkload().Report = profile.InvocationSha256, proto.CloneOf(
				report,
			)
		case obs.GetArtifact() != nil:
			obs.GetArtifact().Evidence = proto.CloneOf(report)
		case obs.GetAcceptance() != nil:
			obs.GetAcceptance().EffectId = "effect-" + role
		}
		exercise.Observations = append(exercise.Observations, obs)
	}
	return hist
}

func (fixture *contributionFixture) addRefusal() {
	probe := fixture.probe
	probe.Records = probe.Records[:2]
	ruling := probe.Records[1]
	ruling.RecordId = "refusal"
	ruling.GetRuling().Decision = fv.FleetDecision_FLEET_DECISION_DECLINE
	ruling.GetRuling().Explanation = "site-bound"
	fixture.denial = &v1.ProofObservation{
		ObservationId: "refused",
		Source:        v1.ProofSource_PROOF_SOURCE_POLICY,
		Provenance:    fixture.Exercise.Provenance,
		RequestId:     probe.RequestId,
		RecordId:      ruling.RecordId,
		Observed:      proto.CloneOf(ruling.Recorded),
		Fact: &v1.ProofObservation_Denial{Denial: &v1.ProofDenial{
			RelocationId:        probe.RequestId,
			PolicySha256:        probe.Pins.Policy.Sha256,
			SiteBound:           proto.Bool(true),
			SyntheticInput:      proto.Bool(true),
			RelocationRequested: proto.Bool(true),
			Denied:              proto.Bool(true),
			Fallback:            proto.Bool(false),
			Transferred:         proto.Bool(false),
			OutputEscaped:       proto.Bool(false),
			DumpEscaped:         proto.Bool(false),
		}},
	}
	fixture.Exercise.Observations = append(fixture.Exercise.Observations, fixture.denial)
}

type contributionDamage struct {
	name, code string
	damage     func(*contributionFixture)
}

func rejectDamage(t *testing.T, selector string, cases []contributionDamage) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newContributionFixture(t)
			tc.damage(fixture)
			verdict := fixture.verify(selector)
			if verdict.Outcome == Proven ||
				!slices.ContainsFunc(verdict.Findings, func(finding Finding) bool { return finding.Code == tc.code }) {
				t.Fatalf("want rejection %s; got %+v", tc.code, verdict)
			}
			t.Logf("denied: %s", tc.code)
		})
	}
}

func TestFleetR10_OracleEvidence(t *testing.T) {
	fixture := newContributionFixture(t)
	if verdict := fixture.verify("R10"); verdict.Outcome != Proven {
		t.Fatal(verdict)
	}
	device := fixture.device.GetDevice()
	t.Logf(
		"oracle passed=%d heap=%s usable_bytes=%d free_bytes=%d verified fork=%t",
		fixture.gpu.GetWorkload().GetPassed(),
		device.HeapKind,
		device.GetUsableBytes(),
		device.GetFreeBytes(),
		device.GetForkVerified(),
	)
	device.HeapKind = "dedicated"
	if verdict := fixture.verify("R10"); verdict.Outcome != Proven {
		t.Fatal(verdict)
	}
	rejectDamage(t, "R10", []contributionDamage{
		{"wrong-device", "oracle-device", func(f *contributionFixture) { f.gpu.GetWorkload().DeviceId = "other" }},
		{
			"wrong-fork",
			"oracle-driver",
			func(f *contributionFixture) { f.device.GetDevice().ForkSha256 = contributionDigest("other") },
		},
		{"unverified", "oracle-driver", func(f *contributionFixture) { f.device.GetDevice().ForkVerified = nil }},
		{
			"unauthorized",
			"oracle-driver",
			func(f *contributionFixture) { f.device.GetDevice().Authorized = proto.Bool(false) },
		},
		{"wrong-icd", "oracle-driver", func(f *contributionFixture) { f.device.GetDevice().Icd = "other" }},
		{"wrong-family", "oracle-driver", func(f *contributionFixture) { f.device.GetDevice().Family = "other" }},
		{
			"insufficient-usable",
			"oracle-heap",
			func(f *contributionFixture) { f.device.GetDevice().UsableBytes = proto.Int64(1) },
		},
		{"unknown-free", "oracle-heap", func(f *contributionFixture) { f.device.GetDevice().FreeBytes = nil }},
		{
			"stale-device",
			"device-fence",
			func(f *contributionFixture) { f.device.ValidUntil = proto.CloneOf(f.device.Observed) },
		},
		{"wrong-boot", "device-fence", func(f *contributionFixture) { f.device.Machine.Incarnation = "other" }},
		{"conflicting-lease", "conflicting-lease", func(f *contributionFixture) {
			lease := f.strict.Records[2].GetLease()
			lease.Machine = proto.CloneOf(f.device.Machine)
			lease.DeviceIds = []string{f.device.GetDevice().DeviceId}
		}},
		{
			"no-cache-isolation",
			"oracle-cache",
			func(f *contributionFixture) { f.execution.GetDestination().CacheIsolated = nil },
		},
		{"wrong-lock", "destination-pins", func(f *contributionFixture) {
			f.execution.GetDestination().Pins.LockSha256 = contributionDigest("other")
		}},
		{"zero-tests", "test-counts", func(f *contributionFixture) { f.gpu.GetWorkload().Passed = proto.Uint64(0) }},
		{"game-data", "test-mode", func(f *contributionFixture) { f.gpu.GetWorkload().GameFree = proto.Bool(false) }},
		{"missing-check", "missing-accepted-gate", func(f *contributionFixture) { f.check.WorkloadId = "other" }},
		{
			"wrong-check-project",
			"wrong-gate-key",
			func(f *contributionFixture) { f.check.Keys[0].Repository = "other" },
		},
		{"wrong-grant", "report-fence", func(f *contributionFixture) { f.gpu.GrantId = "other" }},
		{
			"reused-report",
			"unbound-report",
			func(f *contributionFixture) { f.gpu.GetWorkload().Report = f.source.GetWorkload().Report },
		},
	})
}

func TestFleetR11_StrictSourceEvidence(t *testing.T) {
	fixture := newContributionFixture(t)
	if verdict := fixture.verify("R11"); verdict.Outcome != Proven {
		t.Fatal(verdict)
	}
	tests := fixture.source.GetWorkload()
	t.Logf(
		"strict passed=%d failed=%d skipped=%d; site-bound relocation denied=%t",
		tests.GetPassed(),
		tests.GetFailed(),
		tests.GetSkipped(),
		fixture.denial.GetDenial().GetDenied(),
	)
	rejectDamage(t, "R11", []contributionDamage{
		{
			"non-strict-success",
			"test-mode",
			func(f *contributionFixture) { f.source.GetWorkload().Strict = proto.Bool(false) },
		},
		{"zero-tests", "test-counts", func(f *contributionFixture) { f.source.GetWorkload().Passed = proto.Uint64(0) }},
		{"skipped", "test-counts", func(f *contributionFixture) { f.source.GetWorkload().Skipped = proto.Uint64(1) }},
		{"failed", "test-counts", func(f *contributionFixture) { f.source.GetWorkload().Failed = proto.Uint64(1) }},
		{"wrong-tools", "test-invocation", func(f *contributionFixture) { f.source.GetWorkload().Tools = nil }},
		{
			"wrong-platform",
			"test-invocation",
			func(f *contributionFixture) { f.source.GetWorkload().Platform = "other" },
		},
		{"wrong-invocation", "test-invocation", func(f *contributionFixture) {
			f.source.GetWorkload().InvocationSha256 = f.gpu.GetWorkload().InvocationSha256
		}},
		{"cross-attempt", "missing-tests", func(f *contributionFixture) { f.source.AttemptId = "other" }},
		{
			"late",
			"invalid-acceptance",
			func(f *contributionFixture) { f.accept.GetAcceptance().Late = proto.Bool(true) },
		},
		{
			"wrong-declaration",
			"journal-binding",
			func(f *contributionFixture) { f.strict.Pins.Declaration.Blob = "other" },
		},
		{"wrong-code", "journal-binding", func(f *contributionFixture) { f.suite.Pins.CodeRevision.Commit = "other" }},
		{"missing-suite", "missing-accepted-gate", func(f *contributionFixture) { f.suite.WorkloadId = "other" }},
		{
			"failed-suite",
			"unsuccessful-result",
			func(f *contributionFixture) { f.suite.Records[5].GetResult().ExitStatus = proto.Int32(1) },
		},
		{
			"unrelated-refusal",
			"unrelated-refusal",
			func(f *contributionFixture) { f.denial.GetDenial().RelocationId = "other" },
		},
		{
			"wrong-policy",
			"unrelated-refusal",
			func(f *contributionFixture) { f.denial.GetDenial().PolicySha256 = contributionDigest("other") },
		},
		{
			"not-requested",
			"not-denied",
			func(f *contributionFixture) { f.denial.GetDenial().RelocationRequested = nil },
		},
		{
			"not-synthetic",
			"not-denied",
			func(f *contributionFixture) { f.denial.GetDenial().SyntheticInput = proto.Bool(false) },
		},
		{"missing-decline", "missing-decline", func(f *contributionFixture) { f.probe.Records = f.probe.Records[:1] }},
		{
			"fallback",
			"relocation-movement",
			func(f *contributionFixture) { f.denial.GetDenial().Fallback = proto.Bool(true) },
		},
		{
			"off-site-transfer",
			"relocation-movement",
			func(f *contributionFixture) { f.denial.GetDenial().Transferred = proto.Bool(true) },
		},
		{
			"local-output",
			"relocation-movement",
			func(f *contributionFixture) { f.denial.GetDenial().OutputEscaped = proto.Bool(true) },
		},
		{
			"dump",
			"relocation-movement",
			func(f *contributionFixture) { f.denial.GetDenial().DumpEscaped = proto.Bool(true) },
		},
		{"contrary-transfer-record", "relocation-movement", func(f *contributionFixture) {
			artifact := proto.CloneOf(f.Exercise.Observations[2])
			artifact.RequestId = f.probe.RequestId
			f.Exercise.Observations = append(f.Exercise.Observations, artifact)
		}},
	})
}

func TestContributionSelectors(t *testing.T) {
	for _, selector := range []string{"R10", "R11", "R12", ""} {
		fixture := newContributionFixture(t)
		if verdict := fixture.verify(selector); verdict.Outcome != Proven {
			t.Fatal(selector, verdict)
		}
		fixture.common.common = Incomplete
		if verdict := fixture.verify(selector); verdict.Outcome != Incomplete {
			t.Fatal(selector, verdict)
		}
		fixture.common.compare = Contradictory
		if verdict := fixture.verify(selector); verdict.Outcome != Contradictory {
			t.Fatal(selector, verdict)
		}
	}
	rejectDamage(t, "R12", []contributionDamage{
		{"needs-oracle", "oracle-driver", func(f *contributionFixture) { f.device.GetDevice().Authorized = nil }},
		{"needs-strict", "test-mode", func(f *contributionFixture) { f.source.GetWorkload().Strict = nil }},
		{"stale", "stale-installation", func(f *contributionFixture) { f.Current.Profiles[0].Slot = "other" }},
	})
}
