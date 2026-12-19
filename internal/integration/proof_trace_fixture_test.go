//go:build proofreplay

package integration_test

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"connectrpc.com/connect"
	"github.com/BurntSushi/toml"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/evidence"
	engine "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	traceDesign   = "shutdown-report"
	traceProducer = "evidence-0123456/producer"
	traceReader   = "manual-7654321/reader"
	traceClaim    = "The report distinguishes context shutdown from explicit stop."
	traceOK       = v1.ProofRecord_OUTCOME_SUCCEEDED
	traceMissing  = v1.ProofRecord_OUTCOME_MISSING
)

const shutdownDeclaration = `version=1
[[recipes]]
id="shutdown"
argv=["sh","exercise"]
directory="."
members=[{id="sibling",selector="explicit-stop",artifacts=["events.txt"]},{id="context",selector="context-end",artifacts=["events.txt"]}]
[[obligations]]
id="stop"
recipe="shutdown"
scope={required=true,always=true,fresh=true,phases=["green"]}
witnesses=[{id="quit",member="sibling",artifact="events.txt",assertion="Explicit stop records controlled grace, QUIT only and clean exit"}]
[[obligations]]
id="distinguish"
recipe="shutdown"
scope={required=true,phases=["claim"]}
witnesses=[{id="context-stop",member="context",artifact="events.txt",assertion="The report distinguishes context shutdown from explicit stop"}]
`

const manualDeclaration = `version=1
[[recipes]]
id="publish"
argv=["sh","check-manual"]
directory="."
members=[
 {id="index",selector="index",artifacts=["events.txt"]},
 {id="context",selector="context-end",artifacts=["events.txt"]},
 {id="format",selector="format",artifacts=["events.txt"]}
]
[[obligations]]
id="links"
recipe="publish"
scope={required=true,phases=["red","green"]}
witnesses=[{id="published",member="index",artifact="events.txt",assertion="Manual links the shutdown report"}]
[[obligations]]
id="report"
recipe="publish"
scope={required=true,phases=["claim","green"]}
witnesses=[{id="cancel",member="context",artifact="events.txt",assertion="Context end has its own controlled grace, signal and exit record"}]
[[obligations]]
id="layout"
recipe="publish"
scope={required=true,phases=["green"]}
witnesses=[{id="heading",member="format",artifact="events.txt",assertion="Manual has a report heading"}]
`

// Synthetic T9 replay: fourteen routine events across two passing members. Only
// the explicit stop runs the instrumented path. Grace is a logical step, not a sleep.
const shutdownCommand = `set -eu
{
 for member in context sibling; do
   for event in start run pause continue inspect; do printf '%s %s\n' "$member" "$event"; done
   if test "$member" = sibling; then
     read -r start end
     test "$end" -gt "$start"
     printf 'sibling grace=controlled:%s\n' "$((end-start))"
     sh -c 'trap "printf \"sibling signal=QUIT\\n\"; exit 0" QUIT; kill -s QUIT "$$"; exit 1'
     printf 'sibling exit=%s\n' "$?"
   fi
   printf '%s done\n%s pass\n' "$member" "$member"
 done
} >events.txt
`

func traceCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func traceHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func traceJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	traceCheck(t, err)
	return string(data)
}

func traceFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	traceCheck(t, err)
	return data
}

func traceDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db := pgtest.Admin(t, path)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func traceStore(t *testing.T, path string) *store.Store {
	t.Helper()
	storetest.Seed(t, path)
	s, err := store.Open(t.Context(), path, storetest.NoSync())
	traceCheck(t, err)
	return s
}

func traceSession[T any](msg *T, id string) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set(protocol.HeaderSession, id)
	return req
}

type traceTransport struct {
	name   string
	client orreryv1connect.ProofsClient
	caller string
}

func (tr traceTransport) read(t *testing.T, q *v1.ProofsGetRequest) *v1.ProofsGetResponse {
	t.Helper()
	req := guardedRequest(q)
	if tr.caller != "" {
		req = traceSession(q, tr.caller)
	}
	resp, err := tr.client.Get(t.Context(), req)
	if err != nil {
		t.Fatalf("%s Get %v: %v", tr.name, q, err)
	}
	if resp.Msg.Version != 1 || resp.Msg.State != traceOK || resp.Msg.Snapshot == "" {
		t.Fatal(resp.Msg)
	}
	return resp.Msg
}

func traceRoot() *v1.ProofsGetRequest {
	return &v1.ProofsGetRequest{Version: 1, Root: &v1.ProofsGetRequest_Contract{Contract: traceAgreement()}}
}

func traceAgreement() *v1.ProofRecord_Agreement {
	return &v1.ProofRecord_Agreement{Contract: evidenceKillAgreement, Version: 1, Plan: 1}
}

type traceProject struct {
	scope   *v1.ProofRecord_Scope
	pin     proof.Pin
	command string
	dir     string
}

type traceReplay struct {
	*evidenceKillRig
	actor, foreign, url string
	at                  time.Time
	producer, reader    traceProject
	db                  *sql.DB
	transports          []traceTransport
	want                map[string]*proof.Record
	prior, produced     proof.Receipt
	events              []byte
}

func traceProjectAt(t *testing.T, repo, id, declaration, file, script string) traceProject {
	t.Helper()
	stepReadoptWrite(t, filepath.Join(repo, proof.DeclarationPath), declaration)
	stepReadoptWrite(t, filepath.Join(repo, file), script)
	stepReadoptGit(t, repo, "add", "-A")
	stepReadoptGit(t, repo, "commit", "-qm", "review")
	remote := filepath.Join(t.TempDir(), "origin.git")
	stepReadoptGit(t, repo, "init", "--bare", "-q", "-b", "main", remote)
	stepReadoptGit(t, repo, "remote", "add", "origin", remote)
	stepReadoptGit(t, repo, "push", "-qu", "origin", "main")
	base := stepReadoptGit(t, repo, "rev-parse", "origin/main")
	pin := proof.Pin{
		Version:    1,
		Repository: repo,
		Host:       testHost,
		Base:       base,
		Original:   []byte(declaration),
		Authority:  "reviewed execution contract " + id,
		GitObject:  stepReadoptGit(t, repo, "rev-parse", base+":"+proof.DeclarationPath),
	}
	pin.SHA256 = traceHash(pin.Original)
	_, err := toml.Decode(declaration, &pin.Effective)
	traceCheck(t, err)
	if id == traceProducer {
		pin.Overrides = &proof.Overrides{
			Version:           1,
			DeclarationSha256: pin.SHA256,
			Entries: []*engine.EpicContract_ProofOverrides_Override{{
				Obligation: "stop", Fresh: proto.Bool(false), Reason: "Permit inspection of the same shutdown report",
			}},
		}
		pin.Effective.Obligations[0].Scope.Fresh = false
	}
	scope := &v1.ProofRecord_Scope{
		Original:   traceAgreement(),
		Effective:  traceAgreement(),
		Authorized: traceAgreement(),
		Design:     traceDesign,
		Change:     id,
		Repository: repo,
		Target:     "main",
		Base:       base,
		Candidate:  base,
	}
	return traceProject{scope: scope, pin: pin, command: script, dir: repo}
}

func traceContract(p traceProject, ids ...string) *engine.EpicContract {
	c := &engine.EpicContract{
		Id:             p.scope.Change,
		Repository:     p.scope.Repository,
		Title:          "Shutdown report",
		Intent:         traceClaim,
		Care:           "severe",
		Base:           p.scope.Base,
		ProofOverrides: p.pin.Overrides,
	}
	for _, id := range ids {
		claim := traceClaim
		if id == "R2" {
			claim = "Expose explicit stop events."
		}
		c.Requirements = append(c.Requirements, &engine.EpicRequirement{
			Id: id, Text: claim, Item: verifierTest("test-report", claim),
		})
	}
	return c
}

func (r *traceReplay) prepare(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	other := filepath.Join(r.f.root, "manual")
	stepReadoptGit(t, r.f.root, "clone", "-q", r.repo, other)
	stepReadoptGit(t, other, "remote", "remove", "origin")
	// The producer's test supplies the same logical clock ticks as the replay capture.
	stepReadoptWrite(t, filepath.Join(r.repo, "test-report"), `set -eu
echo '0 1' | sh exercise
grep -Fx 'sibling signal=QUIT' events.txt
grep -Fx 'context pass' events.txt
`)
	stepReadoptWrite(t, filepath.Join(other, "test-report"), "sh check-manual && cat events.txt\n")
	stepReadoptWrite(t, filepath.Join(other, proof.StagePolicyPath), evidenceStages+`[[bindings]]
stage="task-baseline"
scope={required=true, phases=["red"]}
`)
	r.producer = traceProjectAt(t, r.repo, traceProducer, shutdownDeclaration, "exercise", shutdownCommand)
	stepReadoptWrite(t, filepath.Join(other, "README"), "# Shutdown\n[report](events.txt)\n")
	r.reader = traceProjectAt(t, other, traceReader, manualDeclaration, "check-manual", `set -eu
grep -qF '[report](events.txt)' README
grep -q '^# Shutdown$' README
printf 'index pass\nformat pass\n' >events.txt
`)
	daemon := r.f.startOrreryd(t, true, "--holder-scope", r.scope)
	r.actor = r.f.start(t, r.repo, "hello")
	r.f.waitForBlock(t, r.actor, "fake reply 1")
	wantExit(t, daemon.stop(t), 0)
	s := traceStore(t, r.f.dbPath)
	traceCheck(
		t,
		s.CreateDesign(ctx, store.Design{ID: traceDesign, Title: "Report", Conversation: r.actor, Created: r.at}),
	)
	c := traceContract(r.producer, "R1", "R2")
	c.Id, c.ProofOverrides = evidenceKillAgreement, nil
	body, err := protojson.Marshal(c)
	traceCheck(t, err)
	traceCheck(
		t,
		s.ProposeContractInDesign(
			ctx,
			traceDesign,
			c.Id,
			store.ContractVersion{Repository: r.repo, Title: c.Title, Care: c.Care,
				Body: string(body), Writer: r.actor, At: r.at.Unix()},
		),
	)
	traceCheck(t, s.Close())
	daemon = r.f.startOrreryd(t, true, "--holder-scope", r.scope)
	wantExit(t, r.f.untilHeld(t, "session", "say", r.actor, "again"), 0)
	r.f.waitForBlock(t, r.actor, "fake reply 2")
	plan := &v1.DeliveryPlan{}
	for _, spec := range []*engine.EpicContract{traceContract(r.producer, "R1", "R2"), traceContract(r.reader, "R1")} {
		data, marshalErr := protojson.Marshal(spec)
		traceCheck(t, marshalErr)
		change := &v1.DeliveryChange{
			Id:            spec.Id,
			Title:         spec.Title,
			Repository:    spec.Repository,
			Base:          spec.Base,
			Target:        "main",
			Reason:        "Document shutdown",
			Workflow:      evidenceKillWorkflow,
			Specification: string(data),
			Owns:          []string{"R1"},
		}
		if spec.Id == traceProducer {
			change.Owns, change.Contributes = []string{"R2"}, []string{"R1"}
		}
		plan.Changes = append(plan.Changes, change)
	}
	private := orreryv1connect.NewDeliveryClient(r.f.client, cli.SessionBaseURL)
	proposal, err := private.Decide(ctx, traceSession(&v1.DeliveryDecideRequest{Action: "plan", Reason: traceClaim,
		Contract: c.Id, Version: 1, Proposed: plan}, r.actor))
	traceCheck(t, err)
	if proposal.Msg.Record.Plan.Revision != 1 {
		t.Fatal(proposal.Msg.Record)
	}
	r.beginDelivery(t, private, 1)
	wantExit(t, daemon.stop(t), 0)
}

func (r *traceReplay) mutate(t *testing.T) {
	t.Helper()
	p := &r.producer
	p.dir = filepath.Join(r.f.root, "candidate")
	stepReadoptGit(t, r.repo, "worktree", "add", "-q", "--detach", p.dir, p.scope.Base)
	path := proof.DeclarationPath
	stepReadoptWrite(t, filepath.Join(p.dir, path), "version=99\n")
	stepReadoptGit(t, p.dir, "commit", "-qam", "candidate changes recipe")
	p.scope.Candidate = stepReadoptGit(t, p.dir, "rev-parse", "HEAD")
	stepReadoptWrite(t, filepath.Join(r.repo, path), "version=88\n")
}

func (r *traceReplay) startReaders(t *testing.T) func() {
	t.Helper()
	daemon := r.f.startOrreryd(t, true, "--holder-scope", r.scope)
	wantExit(t, r.f.untilHeld(t, "session", "say", r.actor, "inspect"), 0)
	r.f.waitForBlock(t, r.actor, "fake reply 3")
	dir := r.f.sessionDir(t, "outsider")
	r.foreign = r.f.start(t, dir, "unrelated")
	r.f.waitForBlock(t, r.foreign, "fake reply 1")
	serve, base := startAPIServe(t, r.f.env, r.f.server)
	registerServeDevices(t, base, exampleLogin)
	r.url = base
	r.transports = []traceTransport{{"public", orreryv1connect.NewProofsClient(&http.Client{}, base), ""},
		{"session", orreryv1connect.NewProofsClient(r.f.client, cli.SessionBaseURL), r.actor}}
	return func() {
		wantExit(t, serve.stop(t), 0)
		r.f.stopScoped(t, r.foreign, dir)
		r.f.stopScoped(t, r.actor, r.repo)
		wantExit(t, daemon.stop(t), 0)
	}
}

func (r *traceReplay) node(scope *v1.ProofRecord_Scope, id, reason string) *proof.Record {
	return &proof.Record{
		Version:            1,
		Id:                 id,
		Scope:              scope,
		Actor:              r.actor,
		Reason:             reason,
		State:              traceOK,
		RecordedUnixMicros: r.at.UnixMicro(),
	}
}

func (r *traceReplay) definitions(
	t *testing.T,
	p traceProject,
	prefix string,
	consumers ...*v1.ProofRecord_Consumer,
) []*proof.Record {
	t.Helper()
	pin := p.pin
	decl := r.node(p.scope, prefix+"-declaration", "Reviewed project and explicit contract choices")
	d := &v1.ProofRecord_Declaration{
		SchemaVersion: 1,
		OriginalToml:  pin.Original,
		GitObject:     pin.GitObject,
		Sha256:        pin.SHA256,
		Authority:     pin.Authority,
		EffectiveJson: traceJSON(t, pin.Effective),
	}
	if pin.Overrides != nil {
		d.OverridesJson = traceJSON(t, pin.Overrides)
	}
	decl.Payload = &v1.ProofRecord_Declaration_{Declaration: d}
	recipe := pin.Effective.Recipes[0]
	manifest := r.node(p.scope, prefix+"-manifest", "Resolved command at candidate; declaration from reviewed tree")
	tree := stepReadoptGit(t, p.dir, "rev-parse", p.scope.Candidate+"^{tree}")
	m := &v1.ProofRecord_Manifest{
		Recipe:            recipe.ID,
		Argv:              recipe.Argv,
		Directory:         ".",
		Tree:              tree,
		DeclarationSha256: pin.SHA256,
		Sources: []*v1.ProofRecord_Input{
			{Name: recipe.Argv[1], Identity: p.scope.Candidate, Sha256: traceHash([]byte(p.command)), State: traceOK},
		},
		Config: []*v1.ProofRecord_Input{
			{Name: proof.DeclarationPath, Identity: pin.GitObject, Sha256: pin.SHA256, State: traceOK},
		},
		Coverage: &v1.ProofRecord_Coverage{Gaps: []string{"No external dependency discovery"}},
	}
	m.Digest = traceHash([]byte(traceJSON(t, m)))
	manifest.Payload = &v1.ProofRecord_Manifest_{Manifest: m}
	nodes := make([]*proof.Record, 0, 2+2*len(consumers))
	nodes = append(nodes, decl, manifest)
	for _, c := range consumers {
		ob := pin.Effective.Obligations[c.GetSlot()]
		w := ob.Witnesses[0]
		exp := r.node(p.scope, c.ConsumerId+"-expect", w.Assertion)
		exp.Payload = &v1.ProofRecord_Expectation_{
			Expectation: &v1.ProofRecord_Expectation{
				Consumer:  c,
				Witness:   w.ID,
				Member:    w.Member,
				Artifact:  w.Artifact,
				Assertion: w.Assertion,
			},
		}
		claim := r.node(p.scope, c.ConsumerId+"-claim", "Project obligation for R1")
		claim.Payload = &v1.ProofRecord_Obligation_{
			Obligation: &v1.ProofRecord_Obligation{
				Consumer:       c,
				Claim:          traceClaim,
				Recipe:         recipe.ID,
				Required:       ob.Scope.Required,
				Always:         ob.Scope.Always,
				Fresh:          ob.Scope.Fresh,
				DeclarationId:  decl.Id,
				ExpectationIds: []string{exp.Id},
			},
		}
		nodes = append(nodes, exp, claim)
	}
	return nodes
}

func traceConsumer(p traceProject, id, phase string, slot uint32) *v1.ProofRecord_Consumer {
	ob := p.pin.Effective.Obligations[slot]
	return &v1.ProofRecord_Consumer{
		Scope:       p.scope,
		Requirement: "R1",
		Task:        "T1",
		TaskVersion: 1,
		TaskTry:     1,
		Slot:        &slot,
		Phase:       phase,
		ConsumerId:  id,
		Obligation:  ob.ID,
		Expectation: ob.Witnesses[0].ID,
	}
}

func traceItem(p traceProject, slot int) evidence.Item {
	return evidence.Item{Capture: p.pin.Effective.Recipes[0].Argv, Artifacts: []string{"events.txt"}, Limit: 60,
		Conclusion: p.pin.Effective.Obligations[slot].Witnesses[0].Assertion, Judge: evidenceKillAgent}
}

// Only seed the scheduler's task and slot pointers. Delivery owns run links;
// the trusted run and proof writers own captures, records and reverse indexes.
func (r *traceReplay) task(t *testing.T, p traceProject) {
	t.Helper()
	var extra []evidence.Item
	for i := 1; i < len(p.pin.Effective.Obligations); i++ {
		extra = append(extra, traceItem(p, i))
	}
	pgtest.Exec(t, r.db,
		`INSERT INTO epic_tasks(epic,seq,turn,title,deliverable,evidence,additional_evidence,attempt,base,revision)
 VALUES ($1,1,1,'T1','Document shutdown',$2,$3,1,$4,$5)`,
		p.scope.Change,
		traceJSON(t, traceItem(p, 0)),
		traceJSON(t, extra),
		p.scope.Base,
		p.scope.Candidate,
	)
	pgtest.Exec(t, r.db, `INSERT INTO epic_task_requirements VALUES ($1,1,1,'R1')`, p.scope.Change)
}

func (r *traceReplay) capture(
	t *testing.T,
	s *store.Store,
	p traceProject,
	c *v1.ProofRecord_Consumer,
	manifest, run string,
) []*proof.Record {
	t.Helper()
	ctx := t.Context()
	spec := traceItem(p, int(c.GetSlot()))
	traceCheck(
		t,
		s.AddEvidenceRun(ctx, store.EvidenceRun{ID: run, Epic: p.scope.Change, Item: "T1", Revision: p.scope.Candidate,
			Phase: c.Phase, Source: "captured", Spec: spec, Created: r.at}),
	)
	work := t.TempDir()
	stepReadoptGit(t, p.dir, "worktree", "add", "-q", "--detach", work, p.scope.Candidate)
	if string(traceFile(t, filepath.Join(work, spec.Capture[1]))) != p.command {
		t.Fatal("command source mismatch")
	}
	cmd := exec.CommandContext(ctx, spec.Capture[0], spec.Capture[1:]...)
	cmd.Dir, cmd.Env = work, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + work}
	if p.scope.Change == traceProducer {
		driver := newClockDriver(t)
		start := driver.Now().Unix()
		traceCheck(t, driver.Advance(time.Second))
		cmd.Stdin = strings.NewReader(fmt.Sprintf("%d %d\n", start, driver.Now().Unix()))
	}
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", run, err, log)
	}
	data := traceFile(t, filepath.Join(work, "events.txt"))
	hash, size := traceHash(data), int64(len(data))
	artifact := store.EvidenceArtifact{Path: "events.txt", State: "kept", Hash: hash, Size: size, Blob: hash + ".txt"}
	stepReadoptWrite(t, filepath.Join(r.stateDir, "evidence", "blobs", artifact.Blob), string(data))
	exit := cmd.ProcessState.ExitCode()
	traceCheck(
		t,
		s.RecordEvidenceCapture(
			ctx,
			run,
			store.EvidenceCapture{Exit: exit, Artifacts: []store.EvidenceArtifact{artifact}, At: r.at},
		),
	)
	members := []*v1.ProofRecord_Member{{Name: "index", State: traceOK}, {Name: "format", State: traceOK}}
	verdict := store.EvidenceVerdict{
		Verdict: "holds",
		Passed:  true,
		Reason:  "Manual index and heading passed",
		At:      r.at,
	}
	if p.scope.Change == traceProducer {
		r.events = data
		members = []*v1.ProofRecord_Member{
			{Name: "context", State: traceOK},
			{Name: "sibling", State: traceOK, Witness: "quit"},
		}
		verdict.Reason = "Explicit stop recorded QUIT"
	} else {
		if string(data) != "index pass\nformat pass\n" {
			t.Fatalf("manual: %q", data)
		}
		switch c.Expectation {
		case "published":
			members[0].Witness = "published"
		case "heading":
			members[1].Witness = "heading"
		case "cancel":
			verdict.Verdict, verdict.Passed, verdict.Reason = "fails", false, "Index alone has no context report"
		}
	}
	traceCheck(t, s.RecordEvidenceVerdict(ctx, run, verdict))
	build := store.TaskBuild{Stage: c.Phase, ProofPos: int64(c.GetSlot())}
	traceCheck(
		t,
		r.db.QueryRowContext(ctx, `SELECT red_run,green_run,proof_runs FROM epic_tasks WHERE epic=$1 AND seq=1`, p.scope.Change).
			Scan(&build.RedRun, &build.GreenRun, &build.ProofRuns),
	)
	build.KeepProof(run)
	pgtest.Exec(t, r.db, `UPDATE epic_tasks SET red_run=$1,green_run=$2,proof_runs=$3 WHERE epic=$4 AND seq=1`,
		build.RedRun, build.GreenRun, build.ProofRuns, p.scope.Change)
	attempt := r.node(p.scope, c.ConsumerId+"-attempt", "Executed pinned command in isolated worktree")
	attempt.Payload = &v1.ProofRecord_Attempt_{
		Attempt: &v1.ProofRecord_Attempt{AttemptId: attempt.Id, ManifestId: manifest, Generation: 1,
			Consumers: []*v1.ProofRecord_Consumer{c}, Host: p.pin.Host, Run: run},
	}
	obs := r.node(p.scope, c.ConsumerId+"-obs", "Member events; resource costs not measured")
	out := &v1.ProofRecord_Output{
		Kind:      "artifact",
		Run:       run,
		Name:      artifact.Path,
		Size:      &size,
		Sha256:    hash,
		Integrity: traceOK,
	}
	obs.Payload = &v1.ProofRecord_Observation_{
		Observation: &v1.ProofRecord_Observation{
			AttemptId:  attempt.Id,
			ManifestId: manifest,
			Integrity:  traceOK,
			ExitCode:   proto.Int32(int32(exit)),
			Members:    members,
			Outputs:    []*v1.ProofRecord_Output{out},
			Digest:     hash,
		},
	}
	return []*proof.Record{attempt, obs}
}

func (r *traceReplay) edge(id string, c *v1.ProofRecord_Consumer, from, to string) *proof.Record {
	e := r.node(c.Scope, id, "Cite report for this obligation")
	e.Payload = &v1.ProofRecord_Link_{Link: &v1.ProofRecord_Link{Receiver: c, FromId: from, ToId: to, Relation: "cite"}}
	return e
}

func (r *traceReplay) operation(c *v1.ProofRecord_Consumer, id, reason string) (req, decision, result *proof.Record) {
	req = r.node(c.Scope, id+"-request", reason)
	decision = r.node(c.Scope, id+"-decision", reason)
	result = r.node(c.Scope, id+"-result", reason)
	req.RequestId, decision.RequestId, result.RequestId = req.Id, req.Id, req.Id
	return req, decision, result
}

func (r *traceReplay) apply(source, receiver *v1.ProofRecord_Consumer) []*proof.Record {
	req, decision, result := r.operation(
		receiver,
		"reuse",
		"Manual cites the producer's shutdown event stream, not its judgment",
	)
	app := &v1.ProofRecord_Applicability{
		Source:             source,
		ObservationId:      "stop-obs",
		SourceManifestId:   "producer-manifest",
		ReceiverManifestId: "manual-manifest",
	}
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  receiver,
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: app},
		},
	}
	choice := &v1.ProofRecord_ApplicabilityDecision{
		Receiver:      receiver,
		ObservationId: app.ObservationId,
		Applicable:    traceOK,
	}
	decision.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation:       &v1.ProofRecord_Decision_Applicability{Applicability: choice},
		},
	}
	applied := &v1.ProofRecord_Applied{Receiver: receiver, ObservationIds: []string{app.ObservationId}}
	result.Payload = &v1.ProofRecord_Result_{
		Result: &v1.ProofRecord_Result{
			DecisionId: decision.Id,
			Operation:  &v1.ProofRecord_Result_Applicability{Applicability: applied},
		},
	}
	return []*proof.Record{req, decision, result}
}

func (r *traceReplay) review(
	c *v1.ProofRecord_Consumer,
	member, reason, applied string,
	outcome v1.ProofRecord_Outcome,
) []*proof.Record {
	req, decision, result := r.operation(c, c.ConsumerId, reason)
	review := &v1.ProofRecord_Review{
		ExpectationIds:  []string{c.ConsumerId + "-expect"},
		ObservationIds:  []string{"stop-obs"},
		ApplicabilityId: applied,
	}
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{Receiver: c, Operation: &v1.ProofRecord_Request_Review{Review: review}},
	}
	pair := &v1.ProofRecord_Verdicts{
		Receiver: c,
		Execution: &v1.ProofRecord_Verdict{
			Actor:          r.actor,
			Outcome:        traceOK,
			ObservationIds: review.ObservationIds,
			Reason:         "Command exited zero; both members passed",
		},
		Assertion: &v1.ProofRecord_Verdict{
			Actor:          r.actor,
			Outcome:        outcome,
			Reason:         reason,
			Members:        []string{member},
			ExpectationIds: review.ExpectationIds,
			ObservationIds: review.ObservationIds,
		},
	}
	decision.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation:       &v1.ProofRecord_Decision_Review{Review: pair},
		},
	}
	result.Payload = &v1.ProofRecord_Result_{
		Result: &v1.ProofRecord_Result{DecisionId: decision.Id, Operation: &v1.ProofRecord_Result_Review{Review: pair}},
	}
	result.State = outcome
	return []*proof.Record{req, decision, result}
}

func (r *traceReplay) append(
	t *testing.T,
	s *store.Store,
	id string,
	prev int64,
	nodes ...*proof.Record,
) proof.Receipt {
	t.Helper()
	for _, n := range nodes {
		r.want[n.Id] = proto.CloneOf(n)
	}
	out, err := s.AppendProofs(
		t.Context(),
		proof.Append{Version: 1, Scope: nodes[0].Scope, Actor: r.actor, WriteID: id, Previous: prev, Records: nodes},
	)
	if err != nil {
		t.Fatalf("append %s: %v", id, err)
	}
	return out
}
