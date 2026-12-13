package enginehost

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

const paperProfile = `version = 1
[profiles.paper]
argv = ["/bin/sh", "check.sh"]
tree = "."
base = "commit"
edits = []
locality = "portable"
routes = [{class="studio", name="build"}]
toolchain = {lock="paper.lock", entry="paper-env", cache="project"}
inputs = {portable=[], site_bound=[]}
outputs = {paths=["report"], max_bytes=65536, return="return", dump="deny"}
capabilities = {platform="linux-amd64", tools=["paper-4"]}
exclusive = {host=false, device=false, resources=[]}
minimum = {cpu_cores=0.5, ram_bytes=4096}
estimate = {cpu_cores=1.25, gpu_count=0}
`

func paperComponent(version string) *fleetv1.FleetComponent {
	return &fleetv1.FleetComponent{Version: version, Sha256: fmt.Sprintf("%x", sha256.Sum256([]byte(version)))}
}

func TestFleetR1_RequestPins(t *testing.T) {
	repo := stepGitTestRepo(t)
	marker := filepath.Join(t.TempDir(), "started")
	code := stepGitTestCommit(
		t,
		repo,
		map[string]string{"paper.lock": "code-only", "check.sh": fmt.Sprintf("touch %q\n", marker)},
	)
	installed := stepGitTestCommit(
		t,
		repo,
		map[string]string{fleet.DeclarationPath: paperProfile, "paper.lock": "wrong"},
	)
	stepGitTestRun(t, repo, "update-ref", fleet.InstalledRef, installed)
	in := FleetInputs{
		Selection: fleet.Selection{
			Repository:      repo,
			CommonDir:       filepath.Join(repo, ".git"),
			CodeCommit:      code,
			InstalledCommit: installed,
			RequiredSource:  fleetv1.FleetSource_FLEET_SOURCE_INSTALLED,
			RequiredProfile: "paper",
		},
		RequestID: "gate-request",
		Origin:    &fleetv1.FleetMachine{MachineId: "origin", Incarnation: "boot-7"},
		Runner: paperComponent(
			"runner-1",
		),
		Capabilities: paperComponent("capabilities-2"),
		Policy:       paperComponent("policy-3"),
	}
	arrived := time.Unix(100, 0)
	gate := store.EpicGate{Name: "check", Argv: []string{"/bin/sh", "check.sh"}, Limit: 10, Cores: 2}
	binding, err := in.Gate("gate-run-17", arrived, gate)
	if err != nil {
		t.Fatal(err)
	}
	request := bindPaper(t, binding)
	if request.Keys[0].Kind != fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE || request.Keys[0].WorkId != "gate-run-17" ||
		request.RequestId != in.RequestID || !request.Arrived.AsTime().Equal(arrived) || request.OriginOnly ||
		request.Minimum.GetCpuCores() != 2 || request.Minimum.GetRamBytes() != 4096 || request.Estimate.GetCpuCores() != 1.25 ||
		request.Estimate.GpuCount == nil || request.Estimate.GetGpuCount() != 0 || request.Estimate.RamBytes != nil {
		t.Fatal("missing gate occurrence, floor or estimate presence")
	}
	assertPaperPins(t, in, request.Pins)
	t.Logf("gate %s: installed profile on old code without runner: %v", request.Keys[0].WorkId, request.Pins)
	testEvidencePins(t, in, arrived, request)
	testChangedPins(t, binding, request)
	testOriginRequest(t, in, arrived, marker)
	stepGitTestRun(t, repo, "update-ref", fleet.InstalledRef, code)
	if err = (fleet.LocalBinder{}).Revalidate(
		t.Context(),
		binding,
		request,
	); err == nil ||
		!strings.Contains(err.Error(), "stale") {
		t.Fatalf("moved installation revalidated: %v", err)
	}
	t.Logf("pin-change refusal: %v", err)
	if _, err = os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("work started or start marker unavailable: %v", err)
	}
	t.Log("zero starts: neither gate, evidence nor undeclared command touched the execution marker")
}

func bindPaper(t *testing.T, binding fleet.Binding) *fleetv1.FleetRequest {
	t.Helper()
	var binder fleet.Binder = fleet.LocalBinder{}
	request, err := binder.Bind(t.Context(), binding)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func assertPaperPins(t *testing.T, in FleetInputs, pins *fleetv1.FleetPins) {
	t.Helper()
	sel := in.Selection
	if pins.CodeRevision.Commit != sel.CodeCommit || pins.Declaration.Commit != sel.InstalledCommit ||
		pins.Declaration.Sha256 != fmt.Sprintf(
			"%x",
			sha256.Sum256([]byte(paperProfile)),
		) || len(pins.CodeRevision.Sha256) != 64 ||
		pins.Declaration.Blob != stepGitTestRun(
			t,
			sel.Repository,
			"rev-parse",
			sel.InstalledCommit+":"+fleet.DeclarationPath,
		) ||
		pins.Source != sel.RequiredSource || pins.DeclarationRef != fleet.InstalledRef || pins.DeclarationVersion != fleet.Version ||
		pins.Profile != "paper" || pins.LockPath != "paper.lock" || pins.LockSha256 != paperComponent("code-only").Sha256 ||
		pins.ToolEntry != "paper-env" || !proto.Equal(pins.Runner, in.Runner) || !proto.Equal(pins.Capabilities, in.Capabilities) || !proto.Equal(pins.Policy, in.Policy) {
		t.Fatal("incorrect code, installed, lock, runner, capability or policy pins")
	}
}

func testEvidencePins(t *testing.T, in FleetInputs, arrived time.Time, gate *fleetv1.FleetRequest) {
	t.Helper()
	in.RequestID = "evidence-request"
	run := store.EvidenceRun{ID: "evidence-4", Revision: in.Selection.CodeCommit, Created: arrived,
		Spec: evidence.Item{Capture: gate.Argv, Artifacts: []string{"report"}}}
	binding, err := in.Evidence(run)
	if err != nil {
		t.Fatal(err)
	}
	request := bindPaper(t, binding)
	if request.Keys[0].Kind != fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN || request.Keys[0].WorkId != run.ID ||
		!proto.Equal(request.Pins, gate.Pins) || request.Minimum.GetCpuCores() != 0.5 {
		t.Fatal("evidence provenance not bound independently")
	}
	t.Logf("evidence run %s provenance: %v", run.ID, request.Pins)
	in.RequestID = "reproduction-request"
	check := store.NodeCheck{ID: "repeat-1", Revision: run.Revision, Created: arrived, Argv: gate.Argv}
	binding, err = in.Reproduction(check, run)
	if err != nil {
		t.Fatal(err)
	}
	repro := bindPaper(t, binding)
	if repro.Keys[0].Kind != fleetv1.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION ||
		!proto.Equal(repro.Reproduces, request.Keys[0]) {
		t.Fatal("missing original evidence link")
	}
	in.RequestID = "capture-request"
	row := store.Capture{ID: "capture-5", Repository: in.Selection.Repository, Commit: run.Revision, Created: arrived,
		Argv: run.Spec.Capture, Files: run.Spec.Artifacts, Briefs: []string{"brief-6", "brief-7"}}
	args := CaptureArgs{Commit: row.Commit, Argv: row.Argv, Files: row.Files, Briefs: row.Briefs}
	binding, err = in.Capture(row, args)
	if err != nil {
		t.Fatal(err)
	}
	capture := bindPaper(t, binding)
	binding.Files = []string{"unlisted"}
	refuseBinding(t, binding, "artifact outside")
	if len(capture.Keys) != 3 || capture.Keys[0].Kind != fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE ||
		capture.Keys[0].WorkId != row.ID || capture.Keys[1].WorkId != "brief-6" || capture.Keys[2].WorkId != "brief-7" ||
		!proto.Equal(capture.Pins, gate.Pins) {
		t.Fatal("missing grouped capture provenance")
	}
	t.Logf(
		"capture %s bound both evidence keys; reproduction %s links to %s",
		row.ID,
		repro.Keys[0].WorkId,
		repro.Reproduces.WorkId,
	)
}

func testChangedPins(t *testing.T, binding fleet.Binding, request *fleetv1.FleetRequest) {
	t.Helper()
	binder := fleet.LocalBinder{}
	if err := binder.Revalidate(t.Context(), binding, request); err != nil {
		t.Fatal(err)
	}
	for label, change := range map[string]func(*fleetv1.FleetRequest){
		"code commit":        func(r *fleetv1.FleetRequest) { r.Pins.CodeRevision.Commit = r.Pins.Declaration.Commit },
		"code digest":        func(r *fleetv1.FleetRequest) { r.Pins.CodeRevision.Sha256 = r.Pins.Declaration.Sha256 },
		"declaration digest": func(r *fleetv1.FleetRequest) { r.Pins.Declaration.Sha256 = r.Pins.CodeRevision.Sha256 },
		"blob":               func(r *fleetv1.FleetRequest) { r.Pins.Declaration.Blob = "" },
		"tool entry":         func(r *fleetv1.FleetRequest) { r.Pins.ToolEntry = "other" },
		"lock":               func(r *fleetv1.FleetRequest) { r.Pins.LockSha256 = r.Pins.Policy.Sha256 },
		"origin":             func(r *fleetv1.FleetRequest) { r.Origin.Incarnation = "replacement" },
		"occurrence":         func(r *fleetv1.FleetRequest) { r.Keys[0].WorkId = "other" },
		"estimate presence":  func(r *fleetv1.FleetRequest) { r.Estimate.GpuCount = nil },
	} {
		changed := proto.CloneOf(request)
		change(changed)
		if err := binder.Revalidate(t.Context(), binding, changed); err == nil {
			t.Fatalf("accepted changed %s", label)
		} else {
			t.Logf("pin-change refusal (%s): %v", label, err)
		}
	}
	for _, pin := range []*fleetv1.FleetComponent{binding.Runner, binding.Capabilities, binding.Policy} {
		saved := pin.Sha256
		pin.Sha256 = strings.Repeat("f", 64)
		if err := binder.Revalidate(t.Context(), binding, request); err == nil {
			t.Fatalf("accepted changed trusted %s", pin.Version)
		} else {
			t.Logf("trusted %s pin-change refusal: %v", pin.Version, err)
		}
		pin.Sha256 = saved
	}
}

func testOriginRequest(t *testing.T, in FleetInputs, arrived time.Time, marker string) {
	t.Helper()
	in.RequestID = "command-request"
	row := store.CommandRun{
		ID:         55,
		Repository: in.Selection.Repository,
		Argv:       []string{"touch", marker},
		Run:        []string{"not-argv"},
		Created:    arrived,
	}
	binding, err := in.Command(row)
	if err != nil {
		t.Fatal(err)
	}
	refuseBinding(t, binding, "missing required command")
	binding.Selection.RequiredProfile = "absent"
	refuseBinding(t, binding, "missing required fleet profile")
	binding.Selection.RequiredProfile = ""
	binding.Selection.RequiredSource = 0
	binding.Selection.InstalledCommit = ""
	request := bindPaper(t, binding)
	if request.Keys[0].WorkId != "55" || request.Keys[0].Kind != fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND ||
		!request.OriginOnly || !proto.Equal(request.Origin, in.Origin) || !slices.Equal(request.Argv, row.Argv) ||
		request.Pins.Source != fleetv1.FleetSource_FLEET_SOURCE_LEGACY_ORIGIN_ONLY || request.Pins.Declaration != nil ||
		request.Pins.CodeRevision.Commit != in.Selection.CodeCommit || !proto.Equal(request.Pins.Policy, in.Policy) {
		t.Fatal("unconfigured work did not produce a constrained request")
	}
	t.Logf(
		"unconfigured command %s: constrained Warden request %s origin_only=%t",
		request.Keys[0].WorkId,
		request.Pins.Source,
		request.OriginOnly,
	)
	binding.Selection.CodeCommit = stepGitTestCommit(
		t,
		row.Repository,
		map[string]string{fleet.DeclarationPath: "version=99"},
	)
	refuseBinding(t, binding, "incompatible")
}

func refuseBinding(t *testing.T, binding fleet.Binding, reason string) {
	t.Helper()
	request, err := (fleet.LocalBinder{}).Bind(t.Context(), binding)
	if request != nil || err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("want blocked %q with no request, got %v", reason, err)
	}
	t.Logf("blocked without fallback: %v", err)
}
