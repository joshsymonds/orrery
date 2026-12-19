package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

const skewMember = "example-member"

func skewReleaseSteps(t *testing.T, st *store.Store, id string) {
	t.Helper()
	steps := []store.EpicReleaseStep{
		{Step: "update", Kind: releasestep.KindCommand, Params: releasestep.Params{On: releasestep.OnControllerValue}},
		{Step: "hosts", Kind: releasestep.KindCommand, Params: releasestep.Params{On: releasestep.OnControllerValue}},
		{Step: "member", Kind: releasestep.KindCommand},
	}
	if err := st.ReplaceReleaseSteps(t.Context(), id, steps, "updated"); err != nil {
		t.Fatal(err)
	}
}

func passSkewStep(t *testing.T, p *productionStages, row store.ChangeRow, position int64) interpret.ReleaseRequest {
	t.Helper()
	req := productionRequest(t, p, row)
	if err := p.st.RecordRelease(t.Context(), row.ID, store.ReleaseRun{
		Part: store.ReleasePartStep, Attempt: 1, Position: position, Start: req.Candidate,
		Head: req.Candidate, End: "done", Passed: true, At: routingNow(),
	}); err != nil {
		t.Fatal(err)
	}
	return productionRequest(t, p, row)
}

func checkSkewEvidence(t *testing.T, p *productionStages, row store.ChangeRow,
	script *proofStepScript, placement *groupPlacement, report string) {
	t.Helper()
	ctx := t.Context()
	req := productionRequest(t, p, row)
	check := func(drive bool) error {
		return interpret.CheckReleaseProof(ctx, p, req, row.ProofStages.Original, row, drive)
	}
	// The first publication still needs the member. Only the controller
	// answers after its update, until the hosts step finishes.
	if err := check(true); err != nil {
		t.Fatal(err)
	}
	req = passSkewStep(t, p, row, 1)
	p.hosts = hostexec.Map{noticesWiringHost: hostexec.NewLocal()}
	for _, drive := range []bool{true, false} {
		if err := check(drive); err != nil {
			t.Fatalf("hosts step, drive %t: %v", drive, err)
		}
	}
	plan, err := p.ResolveRelease(ctx, req)
	if err != nil || plan.Spec.Host != skewMember {
		t.Fatalf("lost release authority on %q: %v", plan.Spec.Host, err)
	}
	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var changed proof.RecipeResult
	if err = json.Unmarshal(data, &changed); err != nil {
		t.Fatal(err)
	}
	changed.Manifest.Environment[0].Identity = "different environment"
	changed.Manifest.Digest, err = proof.ManifestDigest(changed.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	other, err := json.Marshal(changed)
	if err != nil {
		t.Fatal(err)
	}
	writeRoutingFile(t, report, string(other))
	if err = check(false); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("queued step accepted changed controller inputs: %v", err)
	}
	if err = check(true); !errors.Is(err, hostexec.ErrUnknownHost) {
		t.Fatalf("replacement proof did not require its own member: %v", err)
	}
	checkReleaseCounts(t, 2, placement, script, 1, proofStepCounts{selection: 1, assessment: 2})
	writeRoutingFile(t, report, string(data))
	req = passSkewStep(t, p, row, 2)
	if err = check(true); !errors.Is(err, hostexec.ErrUnknownHost) {
		t.Fatalf("member step used the controller: %v", err)
	}
}

func TestReleaseMergeGateProtocolSkew(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p, pin, stages, _ := productionFixture(t)
	p.host.stopFlow()
	<-p.host.flowDone
	repo := pin.Repository
	writeRoutingFile(t, filepath.Join(repo, ".orrery", "project.toml"), `[gates.check]
argv=["scripts/check"]
limit=60
always=true
`)
	buildWiringGit(t, repo, "add", ".orrery")
	buildWiringGit(t, repo, "commit", "-qm", "require project gate")
	pin.Base = buildWiringGit(t, repo, "rev-parse", "HEAD")
	stages.Base = pin.Base
	pin.Host, stages.Host = skewMember, skewMember
	row := beginActivation(t, p, pin, stages, stages, nil, []string{"check"}, false)
	skewReleaseSteps(t, p.st, row.ID)
	tip, origin, head := productionMerge(t, repo, false)
	row = releaseIntegratedTip(t, p.st, row.ID, tip)
	recordMergeReturn(t, p.st, row, origin, head)
	req := selectProductionHead(t, p, row, tip, origin, head)
	p.hosts = hostexec.Map{noticesWiringHost: hostexec.NewLocal()}
	if _, err := p.ResolveRelease(ctx, req); !errors.Is(err, hostexec.ErrUnknownHost) {
		t.Fatalf("first boundary did not require the member: %v", err)
	}
	req = passSkewStep(t, p, row, 1)
	if _, err := p.ResolveRelease(ctx, req); !errors.Is(err, store.ErrNoNodeCheck) {
		t.Fatalf("controller must resolve the project gate and demand its original receipt: %v", err)
	}
	req.Host = noticesWiringHost
	if _, err := p.ResolveRelease(ctx, req); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("substituted release host: %v", err)
	}
}
