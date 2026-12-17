package enginehost

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/gates"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const projectProof = `# Archive project, exact reviewed bytes.
version = 1
[[recipes]]
id = "archive"
argv = ["./verify-archive"]
inputs = [{kind="config",name="formats",path="README",required=true}]
members = [{id="open",selector="reads_old"}]
[[obligations]]
id = "compatibility"
recipe = "archive"
scope = {required=true,always=true,fresh=true,phases=["green"]}
witnesses = [{id="fixture",member="open",assertion="Reads old fixture"}]
`

func archiveOverrides() *proof.Overrides {
	return &proof.Overrides{
		Version:           1,
		DeclarationSha256: fmt.Sprintf("%x", sha256.Sum256([]byte(projectProof))),
		Entries: []*enginev1.EpicContract_ProofOverrides_Override{
			{
				Obligation:   "compatibility",
				Reason:       "Use matching archive evidence",
				Fresh:        proto.Bool(false),
				AfterRelease: proto.Bool(true),
			},
		},
	}
}

func reviewProof(t *testing.T, change *v1.DeliveryChange, overrides *proof.Overrides) {
	t.Helper()
	spec, err := store.DeliverySpecification(change)
	if err != nil {
		t.Fatal(err)
	}
	spec.Base = "main"
	spec.ProofOverrides = overrides
	data, err := protojson.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	change.Specification, change.Base = string(data), spec.Base
}

func TestProofPinAtReviewedObject(t *testing.T) {
	t.Run("checkout_and_candidate", func(t *testing.T) {
		fixture := newDeliveryFixture(t, false)
		change := fixture.proposal.Proposed.Changes[1]
		repo := change.Repository
		base := stepGitTestCommit(t, repo, map[string]string{proof.DeclarationPath: projectProof})
		object := stepGitTestRun(t, repo, "rev-parse", base+":"+proof.DeclarationPath)
		reviewProof(t, change, archiveOverrides())
		begin := fixture.plan(t)
		stepGitTestCommit(t, repo, map[string]string{proof.DeclarationPath: "version = 9"})
		stepGitTestWrite(t, repo, proof.DeclarationPath, "checkout")
		if _, err := fixture.owner.Decide(t.Context(), connect.NewRequest(begin)); err != nil {
			t.Fatal(err)
		}
		if record := fixture.prepare(t); record.GetState() != "active" {
			t.Fatal(record.Judgment)
		}
		row, err := fixture.store.Epic(t.Context(), change.Id)
		pin := row.ProofPin
		if err != nil || row.Phase != store.PhaseHeld || pin == nil || pin.Base != base || pin.Host != change.Host ||
			pin.Repository != repo ||
			pin.GitObject != object ||
			string(pin.Original) != projectProof ||
			pin.SHA256 != archiveOverrides().GetDeclarationSha256() ||
			!proto.Equal(pin.Overrides, archiveOverrides()) {
			t.Fatal(pin, row.Phase, err)
		}
	})
	t.Run("explicit_override", func(t *testing.T) {
		st := epicTestStore(t)
		client := newEpicsClient(t, startEpicServer(t, st))
		repo := stepGitTestRepo(t)
		stepGitTestCommit(t, repo, map[string]string{proof.DeclarationPath: projectProof})
		request := fullEpicRequest(repo, epicServiceID)
		request.Contract.ProofOverrides = archiveOverrides()
		createEpicOK(t, st, client, request)
		got := getEpicOK(t, client).GetContract().GetProofOverrides()
		if !proto.Equal(got, archiveOverrides()) {
			t.Fatal(got)
		}
		row, err := st.Epic(t.Context(), epicServiceID)
		if err != nil || row.ProofPin == nil || !strings.Contains(row.ProofPin.Authority, epicServiceID) {
			t.Fatal(row.ProofPin, err)
		}
		scope := row.ProofPin.Effective.Obligations[0].Scope
		if scope.Fresh || !scope.Required || !scope.Always || !scope.AfterRelease {
			t.Fatal(scope)
		}
	})
	t.Run("generic_project", func(t *testing.T) {
		repo := stepGitTestRepo(t)
		base := stepGitTestCommit(t, repo, map[string]string{proof.DeclarationPath: projectProof})
		builder := hostexectest.NewRecorder(hostexec.NewLocal())
		pin, err := proof.Resolve(
			t.Context(),
			proofReader{hosts: hostexec.Map{"builder": builder}},
			proof.ResolveRequest{Repository: repo, Host: "builder", Base: base, Authority: "contract"},
		)
		if err != nil || len(builder.Calls()) == 0 || pin.Version != 1 || pin.Overrides != nil ||
			!pin.Effective.Obligations[0].Scope.Fresh ||
			pin.Effective.Recipes[0].Argv[0] != "./verify-archive" {
			t.Fatal(pin, err)
		}
	})
	t.Run("legacy_absence", func(t *testing.T) {
		fixture := newDeliveryFixture(t, false)
		opted := fixture.proposal.Proposed.Changes[1]
		stepGitTestCommit(t, opted.Repository, map[string]string{proof.DeclarationPath: projectProof})
		reviewProof(t, opted, nil)
		begin := fixture.plan(t)
		change := fixture.proposal.Proposed.Changes[0]
		stepGitTestCommit(t, change.Repository, map[string]string{proof.DeclarationPath: projectProof})
		if _, err := fixture.owner.Decide(t.Context(), connect.NewRequest(begin)); err != nil {
			t.Fatal(err)
		}
		fixture.prepare(t)
		held, readErr := fixture.store.Epic(t.Context(), opted.Id)
		if readErr != nil || held.ProofPin == nil {
			t.Fatal(held.ProofPin, readErr)
		}
		row, err := fixture.store.Epic(t.Context(), change.Id)
		if err != nil || row.ProofPin != nil {
			t.Fatal(row.ProofPin, err)
		}
	})
	t.Run("unsafe_input", testUnsafeProof)
	t.Run("rollback", testProofRollback)
}

func testUnsafeProof(t *testing.T) {
	t.Helper()
	for _, path := range []string{proof.DeclarationPath, "README"} {
		repo := stepGitTestRepo(t)
		stepGitTestWrite(t, repo, proof.DeclarationPath, projectProof)
		name := filepath.Join(repo, path)
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../outside", name); err != nil {
			t.Fatal(err)
		}
		stepGitTestRun(t, repo, "add", ".")
		stepGitTestRun(t, repo, "commit", "-qm", "symlink")
		req := proof.ResolveRequest{
			Repository: repo,
			Host:       "builder",
			Base:       stepGitTestRun(t, repo, "rev-parse", "HEAD"),
			Authority:  "contract",
		}
		if _, err := proof.Resolve(
			t.Context(),
			proofReader{},
			req,
		); err == nil ||
			!strings.Contains(err.Error(), "regular file") {
			t.Fatal(path, err)
		}
	}
}

func testProofRollback(t *testing.T) {
	t.Helper()
	fixture := newDeliveryFixture(t, false)
	for index, change := range fixture.proposal.Proposed.Changes {
		data := projectProof
		if index == 1 {
			data = "[[malformed"
		}
		stepGitTestCommit(t, change.Repository, map[string]string{proof.DeclarationPath: data})
		reviewProof(t, change, nil)
	}
	begin := fixture.plan(t)
	if _, err := fixture.owner.Decide(t.Context(), connect.NewRequest(begin)); err != nil {
		t.Fatal(err)
	}
	record := fixture.prepare(t)
	if record.State != store.DeliveryPreparationFailed || !strings.Contains(record.Judgment, proof.DeclarationPath) {
		t.Fatal(record)
	}
	if rows, err := fixture.store.Epics(t.Context()); err != nil || len(rows) != 0 {
		t.Fatal("partial start", rows, err)
	}
}

func TestCompositionGateParity(t *testing.T) {
	t.Parallel()
	project, err := os.ReadFile("../../.orrery/project.toml")
	if err != nil {
		t.Fatal(err)
	}
	declared, err := gates.ParseProject("project.toml", project)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../" + proof.StagePolicyPath)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := proof.ParseStagePolicy(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, binding := range policy.Bindings {
		for _, check := range binding.Checks {
			if !slices.ContainsFunc(declared, func(g gates.Gate) bool { return implementsCheck(g, check) }) {
				t.Errorf("%s mismatched gate %s", binding.Stage, check.Name)
			}
		}
	}
}
