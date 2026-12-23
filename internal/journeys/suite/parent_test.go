package suite

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/childproc"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
	"github.com/joshsymonds/orrery/internal/journeys/sandbox"
)

func selectCases(proof string, explicit bool) ([]journeys.Scenario, error) {
	// Keep the comparison report's historical name for direct calls and
	// the private pack. Group selections run the smoke greeting once.
	greeting := proposal
	if explicit && (proof == "private-delivery" || proof == "ordinary-delivery" || proof == "case-ordinary-delivery") {
		greeting = ordinaryDelivery
	}
	all := []journeys.Scenario{
		session("claude"),
		session("codex"),
		fleetJoin(),
		fleetWork(),
		cutLaunch().scenario(), cutEffect().scenario(), cutHeld().scenario(),
		resumeCase(),
		nativeRolesRoute(nativeRolesDelivery()),
		remoteCase(),
		blockedproofCase(),
		findingCase(),
		jointCase(),
		fanoutCase(),
		countTests(greeting()),
		countTests(offeredDelivery()),
		countTests(blueprintDelivery()),
		countTests(blueprintEngineer()),
		countTests(blueprintObservation()),
		countGoWork(blueprintReturn(), blueprintReturnTests()),
		blueprintMismatch(),
		blueprintCorrection(),
		countTests(blueprintRestart()),
		countTests(blueprintImage()),
		countGoWork(deliveryRoster(), map[string]int{"direct": 3, "recipe": 4, "gate": 2, "checkout": 1}),
		deliveryPolicy(false),
		deliveryPolicy(true),
		countGoWork(
			ordinaryParsimony(),
			map[string]int{"direct": 3, "recipe": 4, "whole": 2, "changed": 2, "checkout": 1},
		),
		commissionCase(),
		destinationCase(), queuedCase(),
		publishCut(false), publishCut(true),
		witnessRetry(),
		witnessCommand(false),
		witnessCommand(true),
		directCase("witness-direct"),
		directCase("witness-token"),
		directCase("witness-forged"),
		directCase("witness-ambiguous"),
		directCase("witness-pause"),
		splitWaitCase(),
		extractCase(),
		deliveryDetour(detourHappy),
		deliveryDetour(detourRestart),
		deliveryDetour(detourRequired),
		deliveryDetour(detourDailyRequired),
		deliveryDetour(detourLong),
		deliveryDetour(detourRepairs),
		deliverySibling(false), deliverySibling(true),
		deliveryPaired(), deliveryPairedDelegated(), deliveryPairedTwo(false), deliveryPairedTwo(true),
		deliveryPairedNeighbor(),
		deliveryRegression(),
		deliveryStalled(detourStalled, ""), deliveryStalled(detourStalledAll, ""),
		deliveryStalled(detourStalled, retrySame), deliveryStalled(detourStalled, retrySample),
		witnessOmitted(),
		witnessGateDoubt(),
		queryCase(),
		overlapCase(),
		observationgapDelivery(),
		groupHoldCase(),
		groupedCase(),
		correctedCase(),
		correctedComparison(false), correctedComparison(true),
		deliveryMultiple(),
		groupfailCase(),
		citationScenario(),
		ordinaryRefusal(),
		ordinaryMove(false),
		ordinaryMove(true),
		ordinaryMoveAgain(),
		deliveryUpstream(),
		advanceRestart(),
		upstreamConflict(false), upstreamConflict(true),
		ordinarySatisfied(),
		ordinaryControls(),
		refusedDelivery(true),
		proofRestartCase(),
		adoption(),
		dialog("happy"),
		dialog("dropped-stream"),
		dialog("misdelivery"),
	}
	all = slices.Concat(all, mixedCases(), routes(), partitionCases(), contentionCases(),
		legacyRoute(historicalReviewer))
	for i := range all {
		if slices.Contains(all[i].Groups, "delivery-interruption") {
			requireInterruptionWork(&all[i])
		}
		if slices.Contains(all[i].Groups, "fleet") {
			requireWardenWork(&all[i])
		}
	}
	if explicit && proof == "delivery-fulfillment" {
		return registry.Select(all, []string{
			"commission-grouped", "commission-overlap", commissionCLI, citationCase,
			"delivery-observation", "delivery-destination", "delivery-corrected", queuedName,
		})
	}
	if explicit && proof == "delivery-publication" {
		return registry.Select(all, []string{
			"commission-grouped", "commission-overlap", commissionCLI, "delivery-group-hold",
			groupfailName, publishCutCase, publishLostCase,
		})
	}
	if explicit && proof == "delivery-paired" {
		return registry.Select(
			all,
			[]string{pairedCase, pairedDelegatedCase, pairedTwoCase, pairedRepairCase, pairedNeighborCase},
		)
	}
	if explicit && proof == "delivery-base" {
		return registry.Select(all, []string{
			string(detourRestart), siblingCase, siblingConflict,
			upstreamCase, upstreamCase + "-restart", upstreamCase + "-conflict", upstreamCase + "-conflict-restart",
			ordinaryMoveCase, brokenMergeCase,
		})
	}
	if explicit && proof == "delivery-evidence" {
		return registry.Select(all, []string{
			"delivery-comparison",
			"delivery-comparison-control",
			"delivery-comparison-forged",
			multipleCase,
			"delivery-comparison-pinned",
			"delivery-comparison-preservation",
			"delivery-comparison-skipped",
			"delivery-comparison-uncompiled",
			"delivery-comparison-zero",
			correctionCase,
			correctionMovedCase,
			"delivery-mixed",
			"delivery-mixed-preservation",
			"delivery-mixed-corrected",
			"delivery-mixed-skipped",
			"delivery-mixed-uncompiled",
			"delivery-mixed-control",
			"delivery-mixed-zero",
			string(detourStalled) + retrySame,
			string(detourStalled) + retrySample,
			"witness-retry",
		})
	}
	if explicit && proof == "delivery-rebuild" {
		return registry.Select(all, []string{
			string(detourHappy), string(detourDailyRequired), "delivery-detour-extract", string(detourLong),
			string(detourRepairs), string(detourRequired), string(detourRestart), policyCase, policyCase + "-retry",
			string(detourStalled), string(detourStalledAll), string(detourStalled) + retrySame,
			string(detourStalled) + retrySample, "witness-retry",
		})
	}
	if explicit && proof == "private-delivery" {
		return registry.Select(all, []string{
			"ordinary-delivery", parsimonyCase, ordinaryMoveCase, brokenMergeCase, moveAgainCase, ordinaryRestartCase,
		})
	}
	if explicit {
		// Both public selectors share a single interrupted review in combined packs.
		if proof == "case-"+restartName {
			proof = "case-" + ordinaryRestartCase
		}
		return registry.Pack(all, proof)
	}
	return registry.Select(all, nil)
}

type runner struct {
	revision string
	cfg      sandbox.Config
}

func prepare(t *testing.T) runner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	revision, err := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("identify tested revision: %v", err)
	}
	changes, statusErr := exec.CommandContext(t.Context(), "git", "status", "--porcelain", "--untracked-files=normal").
		Output()
	if statusErr != nil {
		t.Fatalf("identify uncommitted inputs: %v", statusErr)
	}
	if len(changes) > 0 {
		revision = []byte(strings.TrimSpace(string(revision)) + "-dirty")
	}
	bin := t.TempDir()
	build := exec.CommandContext(
		t.Context(),
		"go",
		"build",
		"-o",
		bin+"/",
		"../../../cmd/orrery",
		"../../../cmd/orreryd",
	)
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := childproc.Run(build); err != nil {
		t.Fatalf("build journey binaries: %v", err)
	}
	return runner{revision: strings.TrimSpace(string(revision)), cfg: sandbox.Config{
		Runner: exe, CLI: filepath.Join(bin, "orrery"), Daemon: filepath.Join(bin, "orreryd"),
		Tools: os.Getenv("ORRERY_JOURNEY_TOOLS"), Closure: os.Getenv("ORRERY_JOURNEY_CLOSURE"),
	}}
}

// Both names of the greeting must preserve its independent review, Director
// assessments and exact physical work, including the name used for reports.
func TestDeliveryProposalUsesIntegratedReview(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"delivery-proposal", "ordinary-delivery"} {
		cases, err := selectCases("case-"+name, true)
		if err != nil || len(cases) != 1 {
			t.Fatalf("select %s: %v", name, err)
		}
		sc := cases[0]
		if sc.Name != name || sc.Smoke != (name == "delivery-proposal") {
			t.Errorf("selected %s as %s (smoke %v)", name, sc.Name, sc.Smoke)
		}
		for _, required := range []string{"ordinary-acceptance", "ordinary-decisions", "assessment-reads", "delivery-work", "verification-work", "owner-conversation", "go-test-invocations"} {
			if !slices.Contains(sc.Required, required) {
				t.Errorf("%s missing %s", name, required)
			}
		}
		events := []journeys.Event{{Source: "owner", Name: "ordinary-acceptance", Kind: journeys.Protocol}}
		for kind, n := range map[string]int{"direct": 3, "recipe": 4, "gate": 1, "checkout": 1} {
			for range n {
				events = append(events, journeys.Event{Source: "go-tests", Kind: journeys.Command, Name: kind})
			}
		}
		for _, check := range []string{"ordinary-acceptance", "go-test-invocations"} {
			passes := func() bool {
				return slices.ContainsFunc(
					sc.Verdict(events),
					func(c journeys.Check) bool { return c.Name == check && c.Pass },
				)
			}
			if !passes() {
				t.Errorf("%s rejected %s", name, check)
			}
			events[0].Source = "director"
			events = append(events, journeys.Event{Source: "go-tests", Kind: journeys.Command, Name: "recipe"})
			if passes() {
				t.Errorf("%s accepted substituted %s", name, check)
			}
			events = events[:len(events)-1]
			events[0].Source = "owner"
		}
	}
}

func TestPrivateControllerComparison(t *testing.T) {
	t.Parallel()
	got, err := selectCases("private-delivery", true)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(got))
	for _, sc := range got {
		names = append(names, sc.Name)
	}
	slices.Sort(names)
	if !slices.Equal(
		names,
		[]string{
			"ordinary-delivery",
			"ordinary-move",
			"ordinary-move-again",
			"ordinary-move-failure",
			"ordinary-parsimony",
			"ordinary-restart",
		},
	) {
		t.Fatalf("unexpected private comparison %v", names)
	}
}

func TestDeliveryRosterSelection(t *testing.T) {
	t.Parallel()
	for _, pack := range []string{"all", "happy", "delivery", "proof", "remaining"} {
		cases, err := selectCases(pack, true)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, sc := range cases {
			switch sc.Name {
			case "ordinary-delivery", "delivery-proposal", "delivery-roster":
				names = append(names, sc.Name)
			}
			if sc.Name == "delivery-roster" {
				for _, check := range []string{
					"default-reviewers", "release-credits", "ordinary-acceptance", "assessment-reads",
					"delivery-work", "verification-work", "go-test-invocations", "owner-conversation",
				} {
					if !slices.Contains(sc.Required, check) {
						t.Errorf("%s missing %s", sc.Name, check)
					}
				}
			}
		}
		want := []string{"delivery-proposal", "delivery-roster"}
		if pack == "remaining" {
			want = want[1:]
		}
		if !slices.Equal(names, want) {
			t.Errorf("%s runs %v, want %v", pack, names, want)
		}
	}
}

func TestDeliveryRebuildSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("delivery-rebuild", true)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(cases))
	for _, sc := range cases {
		names = append(names, sc.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{
		"delivery-detour", "delivery-detour-daily-required", "delivery-detour-extract", "delivery-detour-long",
		"delivery-detour-repairs", "delivery-detour-required", "delivery-detour-restart",
		"delivery-policy", "delivery-policy-retry", "delivery-stalled", "delivery-stalled-all",
		"delivery-stalled-remeasure", "delivery-stalled-retry", "witness-retry",
	}) {
		t.Errorf("incomplete delivery rebuild comparison %v", names)
	}
}

func TestDeliveryEvidenceSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("delivery-evidence", true)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(cases))
	for _, sc := range cases {
		names = append(names, sc.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{
		"delivery-comparison",
		"delivery-comparison-control",
		"delivery-comparison-corrected",
		"delivery-comparison-corrected-moved",
		"delivery-comparison-forged",
		"delivery-comparison-multiple",
		"delivery-comparison-pinned",
		"delivery-comparison-preservation",
		"delivery-comparison-skipped",
		"delivery-comparison-uncompiled",
		"delivery-comparison-zero",
		"delivery-mixed",
		"delivery-mixed-control",
		"delivery-mixed-corrected",
		"delivery-mixed-preservation",
		"delivery-mixed-skipped",
		"delivery-mixed-uncompiled",
		"delivery-mixed-zero",
		"delivery-stalled-remeasure",
		"delivery-stalled-retry",
		"witness-retry",
	}) {
		t.Errorf("incomplete delivery evidence comparison %v", names)
	}
}

func TestDeliveryBaseSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("delivery-base", true)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(cases))
	for _, sc := range cases {
		names = append(names, sc.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{
		"delivery-detour-restart", "delivery-sibling", "delivery-sibling-conflict",
		"delivery-upstream", "delivery-upstream-conflict", "delivery-upstream-conflict-restart",
		"delivery-upstream-restart", "ordinary-move", "ordinary-move-failure",
	}) {
		t.Errorf("incomplete moving-base comparison %v", names)
	}
}

func TestFulfillmentSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("delivery-fulfillment", true)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(cases))
	for _, sc := range cases {
		names = append(names, sc.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{
		"commission-cli", "commission-grouped", "commission-overlap", "delivery-citations",
		"delivery-corrected", "delivery-destination", "delivery-observation", "delivery-queued",
	}) {
		t.Errorf("incomplete fulfillment comparison %v", names)
	}
}
