//go:build proofreplay

package integration_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type androidHistory struct {
	Base, Path, Later, Blob string
	Tests                   []string
	Snapshots               []struct {
		Commit, Parent, Tree string
		Present              *bool
	}
}

const changedClaim = "Quota replay rejects a withdrawn account."
const quotaClaim = "Quota replay uses the account limit."
const quotaDeclaration = `version=1
[[recipes]]
id="quota"
argv=["sh","exercise"]
directory="."
members=[{id="quota",selector="quotaReplayLegacyAndNativeOnly",artifacts=["events.txt"]}]
[[obligations]]
id="account"
recipe="quota"
scope={required=true,phases=["green","release"]}
witnesses=[{id="limit",member="quota",artifact="events.txt",assertion="Replay enforces the configured limit"}]
`

const quotaCommand = `set -eu
printf 'compile\n' >> "$STARTS"
cc -o replay main.c
printf 'lint\n' >> "$STARTS"
cc -Wall -Werror -fsyntax-only main.c
printf 'test\n' >> "$STARTS"
./replay
if test -f "$WITNESS"; then
 grep -qx 'quotaReplayLegacyAndNativeOnly' "$WITNESS"
 test "$(./replay quota)" = 42
 echo 'quota pass' > events.txt
else
 echo 'smoke pass' > events.txt
fi
`

type reuseReplay struct {
	traceReplay
	history    androidHistory
	root, path string
	service    enginehost.ProofApplicability
	authority  proof.RunAuthority
	seq        int64
	control    map[string]string
}

func (r *reuseReplay) AuthorizeProof(
	_ context.Context,
	p proof.Principal,
	s *v1.ProofRecord_Scope,
	_ *v1.ProofRecord_Output,
) error {
	if p.ID != r.actor || s.Repository != r.reader.dir {
		return proof.ErrForbidden
	}
	return nil
}

func (r *reuseReplay) begin(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	s := r.service.Store
	traceCheck(
		t,
		s.ApplyEngine(ctx, []store.EngineOp{store.EngineAdd{ID: r.actor, Dir: r.reader.dir, State: "idle"}}, r.at),
	)
	traceCheck(
		t,
		s.CreateDesign(ctx, store.Design{ID: traceDesign, Title: "Quota", Conversation: r.actor, Created: r.at}),
	)
	spec := traceContract(r.reader, "R1", "R2")
	spec.Intent, spec.Requirements[0].Text, spec.Title = quotaClaim, quotaClaim, "Quota"
	spec.Requirements[1].Text = changedClaim
	for _, requirement := range spec.Requirements {
		requirement.Item.Conclusion = requirement.Text
	}
	data, err := protojson.Marshal(spec)
	traceCheck(t, err)
	change := &v1.DeliveryChange{
		Id:            spec.Id,
		Repository:    spec.Repository,
		Title:         spec.Title,
		Host:          testHost,
		Base:          spec.Base,
		Target:        "main",
		Reason:        "Verify quota",
		Owns:          []string{"R1", "R2"},
		Specification: string(data),
	}
	spec.Id = evidenceKillAgreement
	body, err := protojson.Marshal(spec)
	traceCheck(t, err)
	traceCheck(
		t,
		s.ProposeContractInDesign(
			ctx,
			traceDesign,
			spec.Id,
			store.ContractVersion{
				Title:      spec.Title,
				Repository: spec.Repository,
				Body:       string(body),
				Writer:     r.actor,
				At:         r.at.Unix(),
			},
		),
	)
	stage := func(context.Context, string, []string) (store.AcceptedOpen, error) { return store.AcceptedOpen{}, nil }
	req := &v1.DeliveryDecideRequest{
		Contract: spec.Id,
		Version:  1,
		Action:   "plan",
		Reason:   "Replay",
		Proposed: &v1.DeliveryPlan{Changes: []*v1.DeliveryChange{change}},
	}
	_, err = s.DecideDelivery(ctx, req, "director", r.actor, r.at, nil, stage)
	traceCheck(t, err)
	row := store.ChangeRow{
		ID:         change.Id,
		Repository: spec.Repository,
		Title:      spec.Title,
		Base:       spec.Base,
		Host:       testHost,
		Phase:      "accepted",
		Created:    r.at,
		Changed:    r.at,
		ProofPin:   &r.reader.pin,
		Requirements: []store.ChangeRequirement{
			store.RequirementOf(spec.Requirements[0]),
			store.RequirementOf(spec.Requirements[1]),
		},
	}
	row.Workflow.Name = store.DefaultWorkflowName
	req.Action, req.Proposed, req.Plan = "begin", nil, 1
	_, err = s.DecideDelivery(ctx, req, "owner", "", r.at, []store.ChangeRow{row}, stage)
	traceCheck(t, err)
	r.task(t, r.reader)
}

func newReuseReplay(t *testing.T) *reuseReplay {
	t.Helper()
	r := &reuseReplay{root: t.TempDir(), control: map[string]string{}}
	traceCheck(t, json.Unmarshal(traceFile(t, "testdata/proof-reuse/android.json"), &r.history))
	r.actor, r.at, r.want = "writer", time.Unix(101, 0), map[string]*proof.Record{}
	r.path = filepath.Join(r.root, "store.db")
	repo := t.TempDir()
	stepReadoptGit(t, repo, "init", "-q", "-b", "main")
	stepReadoptWrite(
		t,
		filepath.Join(repo, "main.c"),
		"#include <stdio.h>\n#include \"quota.h\"\nint main(int n,char **v){if(n>1)printf(\"%d\\n\",LIMIT);return 0;}\n",
	)
	stepReadoptWrite(t, filepath.Join(repo, "quota.h"), "#include \"limit.h\"\n")
	stepReadoptWrite(t, filepath.Join(repo, "limit.h"), "#define LIMIT 42\n")
	stepReadoptWrite(t, filepath.Join(repo, "README"), "quota")
	r.reader = traceProjectAt(t, repo, traceReader, quotaDeclaration, "exercise", quotaCommand)
	r.authority = proof.RunAuthority{
		Isolation: repo,
		Access:    proof.Access{Principal: proof.Principal{Kind: "session", ID: r.actor}, Authorizer: r},
	}
	r.service.Store = traceStore(t, r.path)
	t.Cleanup(func() { traceCheck(t, r.service.Store.Close()) })
	r.db = traceDB(t, r.path)
	r.begin(t)
	return r
}

func (r *reuseReplay) inspect(t *testing.T) proof.InspectInputs {
	t.Helper()
	return func(_ context.Context, _ proof.RunAuthority, q proof.InputRequest) (*v1.ProofRecord_Manifest, error) {
		m := proto.CloneOf(q.Requested)
		rev := q.Receiver.Scope.Candidate
		git := func(args ...string) string { return stepReadoptGit(t, r.reader.dir, args...) }
		m.Tree = git("rev-parse", rev+"^{tree}")
		input := func(name, value string) *v1.ProofRecord_Input {
			if override, ok := r.control[name]; ok {
				value = override
			}
			return &v1.ProofRecord_Input{
				Name:       name,
				Identity:   value,
				Sha256:     traceHash([]byte(value)),
				State:      traceOK,
				Provenance: "controlled inventory",
			}
		}
		blob := func(path string) *v1.ProofRecord_Input { return input(path, git("rev-parse", rev+":"+path)) }
		witness := git("ls-tree", rev, "--", r.history.Path)
		if witness == "" {
			witness = "absent"
		}
		m.Sources = []*v1.ProofRecord_Input{
			blob("main.c"),
			blob("exercise"),
			input("test", witness),
			input("generated", "quota-v1"),
		}
		m.SelectionBases = []*v1.ProofRecord_Input{input("base", q.Receiver.Scope.Base)}
		m.Dependencies = []*v1.ProofRecord_Input{blob("quota.h"), blob("limit.h")}
		m.Config = []*v1.ProofRecord_Input{blob(proof.DeclarationPath)}
		m.Environment = []*v1.ProofRecord_Input{input("PATH", os.Getenv("PATH"))}
		m.External = []*v1.ProofRecord_Input{input("external", "fixture"), input("runtime", "local")}
		m.Toolchain = []*v1.ProofRecord_Input{input("toolchain", r.control["cc"])}
		m.ActualOverlays = m.RequestedOverlays
		m.Coverage = &v1.ProofRecord_Coverage{Kind: "member", Basis: "quota recipe", Members: []string{"quota"}}
		return m, nil
	}
}

func (r *reuseReplay) definitionsFor(t *testing.T, c *v1.ProofRecord_Consumer) []*proof.Record {
	t.Helper()
	p := r.reader
	p.scope = c.Scope
	rows := r.definitions(t, p, c.ConsumerId, c)
	rows[3].GetObligation().Claim = quotaClaim
	if c.Requirement == "R2" {
		rows[3].GetObligation().Claim = changedClaim
	}
	want := rows[1].GetManifest()
	if overlay := r.control["overlay"]; overlay != "" {
		want.RequestedOverlays = []*v1.ProofRecord_Overlay{
			{Operation: "replace", Path: "quota.h", Mode: "100644", Sha256: traceHash([]byte(overlay))},
		}
	}
	resolved, err := r.service.Resolver.Resolve(
		t.Context(),
		r.authority,
		proof.InputRequest{Receiver: c, Requested: want},
	)
	traceCheck(t, err)
	rows[1].Payload = &v1.ProofRecord_Manifest_{Manifest: resolved.Actual}
	return rows
}

func (r *reuseReplay) advance(t *testing.T, id, file, data string) *v1.ProofRecord_Consumer {
	t.Helper()
	dir := r.reader.dir
	if file != "" {
		stepReadoptWrite(t, filepath.Join(dir, file), data)
	}
	stepReadoptGit(t, dir, "add", "-A")
	stepReadoptGit(t, dir, "commit", "-qm", id, "--allow-empty")
	rev := stepReadoptGit(t, dir, "rev-parse", "HEAD")
	_, err := r.db.ExecContext(t.Context(), "UPDATE epic_tasks SET revision=?,green_run=''", rev)
	traceCheck(t, err)
	_, err = r.db.ExecContext(t.Context(), "UPDATE epics SET candidate=?", rev)
	traceCheck(t, err)
	c := proto.CloneOf(traceConsumer(r.reader, id, "green", 0))
	c.Scope.Candidate = rev
	return c
}

func (r *reuseReplay) record(t *testing.T, id string) *proof.Record {
	t.Helper()
	var data []byte
	traceCheck(t, r.db.QueryRowContext(t.Context(), "SELECT record_pb FROM proof_records WHERE id=?", id).Scan(&data))
	row, err := proof.Decode(data)
	traceCheck(t, err)
	return row
}

func (r *reuseReplay) execute(t *testing.T, c *v1.ProofRecord_Consumer) {
	t.Helper()
	ctx := t.Context()
	work := t.TempDir()
	stepReadoptGit(t, r.reader.dir, "worktree", "add", "-q", "--detach", work, c.Scope.Candidate)
	run := c.ConsumerId + "-run"
	spec := traceItem(r.reader, 0)
	s := r.service.Store
	traceCheck(
		t,
		s.AddEvidenceRun(
			ctx,
			store.EvidenceRun{
				ID:       run,
				Epic:     c.Scope.Change,
				Item:     c.Task,
				Phase:    c.Phase,
				Revision: c.Scope.Candidate,
				Spec:     spec,
				Created:  r.at,
				Source:   "captured",
			},
		),
	)
	cmd := exec.CommandContext(ctx, spec.Capture[0], spec.Capture[1:]...)
	cmd.Dir = work
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + work,
		"WITNESS=" + r.history.Path,
		"STARTS=" + filepath.Join(r.root, "starts"),
	}
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("reduced processes: %v %s", err, log)
	}
	data := traceFile(t, filepath.Join(work, "events.txt"))
	hash := traceHash(data)
	artifact := store.EvidenceArtifact{
		Path:  "events.txt",
		State: "kept",
		Hash:  hash,
		Size:  int64(len(data)),
		Blob:  hash + ".txt",
	}
	stepReadoptWrite(t, filepath.Join(r.root, "evidence", "blobs", artifact.Blob), string(data))
	traceCheck(
		t,
		s.RecordEvidenceCapture(
			ctx,
			run,
			store.EvidenceCapture{Artifacts: []store.EvidenceArtifact{artifact}, At: r.at},
		),
	)
	_, err := r.db.ExecContext(ctx, "UPDATE epic_tasks SET green_run=?", run)
	traceCheck(t, err)
	rows := r.definitionsFor(t, c)
	attempt := r.node(c.Scope, c.ConsumerId+"-attempt", "Measured reduced command")
	attempt.Payload = &v1.ProofRecord_Attempt_{
		Attempt: &v1.ProofRecord_Attempt{
			AttemptId:  attempt.Id,
			Generation: 1,
			ManifestId: rows[1].Id,
			Consumers:  []*v1.ProofRecord_Consumer{c},
			Host:       testHost,
			Run:        run,
		},
	}
	obs := r.node(c.Scope, c.ConsumerId+"-obs", "Captured member report")
	out := &v1.ProofRecord_Output{
		Run:       run,
		Kind:      "artifact",
		Name:      artifact.Path,
		Size:      &artifact.Size,
		Sha256:    hash,
		Integrity: traceOK,
	}
	member := &v1.ProofRecord_Member{Name: "smoke", State: traceOK, Outputs: []*v1.ProofRecord_Output{out}}
	coverage := &v1.ProofRecord_Coverage{Kind: "member", Basis: "events.txt"}
	if string(data) == "quota pass\n" {
		member.Name, member.Witness = "quota", "limit"
	} else if string(data) == "smoke pass\n" {
		coverage.Gaps = []string{r.history.Path + " missing"}
	} else {
		t.Fatal(string(data))
	}
	coverage.Members = []string{member.Name}
	obs.Payload = &v1.ProofRecord_Observation_{
		Observation: &v1.ProofRecord_Observation{
			AttemptId:  attempt.Id,
			ManifestId: rows[1].Id,
			Integrity:  traceOK,
			Members:    []*v1.ProofRecord_Member{member},
			Coverage:   coverage,
			Digest:     hash,
			ExitCode:   proto.Int32(0),
		},
	}
	r.seq = r.append(t, s, run, r.seq, append(rows, attempt, obs)...).Sequence
}

func (r *reuseReplay) counts(t *testing.T, n int) {
	t.Helper()
	data := string(traceFile(t, filepath.Join(r.root, "starts")))
	if data != strings.Repeat("compile\nlint\ntest\n", n) {
		t.Fatal(data)
	}
	t.Logf("measured broad starts compile=%d lint=%d test=%d", n, n, n)
}
