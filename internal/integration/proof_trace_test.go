//go:build proofreplay

package integration_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	engine "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestProofTrace(t *testing.T) {
	t.Run("legacy_resume", traceLegacy)
	r := &traceReplay{
		evidenceKillRig: newEvidenceKillRig(t),
		at:              newClockDriver(t).Now(),
		want:            make(map[string]*proof.Record),
	}
	r.prepare(t)
	r.db = traceDB(t, r.f.dbPath)
	before := r.pin(t, r.producer)
	r.mutate(t)
	r.fileGraph(t)
	stop := r.startReaders(t)
	t.Run("scoped_graph", r.graph)
	t.Run("pinned_config", func(t *testing.T) {
		p := r.producer
		dirty := stepReadoptGit(t, r.repo, "hash-object", proof.DeclarationPath)
		committed := stepReadoptGit(t, p.dir, "rev-parse", p.scope.Candidate+":"+proof.DeclarationPath)
		after := r.pin(t, p)
		if dirty == committed || dirty == p.pin.GitObject || committed == p.pin.GitObject ||
			!bytes.Equal(before, after) {
			t.Fatal("mutation control or pin retention failed")
		}
		reply, err := r.epics().GetEpic(t.Context(), connect.NewRequest(&engine.GetEpicRequest{Id: traceProducer}))
		traceCheck(t, err)
		if !proto.Equal(reply.Msg.Epic.Contract.ProofOverrides, p.pin.Overrides) {
			t.Fatal(reply.Msg.Epic.Contract)
		}
		t.Logf(
			"reviewed base=%s blob=%s sha256=%s checkout=%s candidate=%s blob=%s; pin before=after restart %s; fresh=true -> explicit false, required+always retained; authority=%s",
			p.scope.Base,
			p.pin.GitObject,
			p.pin.SHA256,
			dirty,
			p.scope.Candidate,
			committed,
			traceHash(after),
			p.pin.Authority,
		)
	})
	t.Run("generic_project", func(t *testing.T) {
		p := r.reader
		r.pin(t, p)
		if p.pin.Repository == r.producer.pin.Repository || p.pin.GitObject == r.producer.pin.GitObject {
			t.Fatal("projects alias")
		}
		for _, tr := range r.transports {
			q := &v1.ProofsGetRequest{
				Version:     1,
				Root:        &v1.ProofsGetRequest_Change{Change: traceReader},
				Requirement: "R1",
				PageSize:    100,
			}
			page := tr.read(t, q)
			found := false
			for _, row := range page.Records {
				if row.Scope.Change != traceReader {
					t.Fatal(row)
				}
				found = found || row.Id == "context-result"
			}
			if !found {
				t.Fatal("missing second project judgment")
			}
		}
		t.Logf(
			"second project %s repo=%s origin/main=%s recipe=%s argv=%v no override; R1 scoped public=session",
			p.scope.Change,
			p.scope.Repository,
			p.scope.Base,
			p.pin.Effective.Recipes[0].ID,
			p.pin.Effective.Recipes[0].Argv,
		)
	})
	t.Run("surface_parity", r.parity)
	t.Run("negative_controls", func(t *testing.T) {
		r.bytes(t)
		stop()
		r.refuseWrites(t)
	})
}

func traceLegacy(t *testing.T) {
	r := newEvidenceKillRig(t)
	daemon := r.createEpic(t)
	run := r.runEvidence(t)
	judge := r.awaitJudge(t, run)
	dir := r.stepRow(t, judge).GetWorktree()
	waitUntil(t, func() bool { return fileContains(t, filepath.Join(dir, "fakeclaude.stdin"), evidenceKillConclusion) })
	pid := fakeClaudePID(t, dir)
	killOrreryd(t, daemon)
	// Freeze a genuine live holder and its legacy rows. Remove only the proof
	// migration from this private database, then let daemon startup upgrade it.
	db := traceDB(t, r.f.dbPath)
	ctx := t.Context()
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, os.DirFS("../store/migrations"))
	traceCheck(t, err)
	files, err := filepath.Glob("../store/migrations/*_proof_records.sql")
	traceCheck(t, err)
	if len(files) != 1 {
		t.Fatal(files)
	}
	version, err := goose.NumericComponent(filepath.Base(files[0]))
	traceCheck(t, err)
	_, err = provider.DownTo(ctx, version-1)
	traceCheck(t, err)
	old, err := provider.GetDBVersion(ctx)
	traceCheck(t, err)
	var tables int
	traceCheck(
		t,
		db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name LIKE 'proof_%'`).
			Scan(&tables),
	)
	if tables != 0 || old >= version {
		t.Fatalf("preceding schema %d: %d proof tables", old, tables)
	}
	type legacyIdentity struct{ body, workflow, text, hash, spec, step string }
	identity := func(state string) legacyIdentity {
		var i legacyIdentity
		traceCheck(
			t,
			db.QueryRowContext(ctx, `SELECT c.body,e.workflow,e.workflow_text,e.workflow_sha256,r.spec,r.judge_step
 FROM evidence_runs r JOIN epics e ON r.epic=e.id JOIN contract_versions c ON c.contract=? AND c.version=1
 WHERE r.id=? AND r.epic=? AND r.state=?`, evidenceKillAgreement, run, evidenceKillEpic, state).Scan(&i.body, &i.workflow, &i.text, &i.hash, &i.spec, &i.step),
		)
		return i
	}
	before := identity("judging")
	if before.workflow != evidenceKillWorkflow || before.text != evidenceKillWorkflowText || before.step != judge ||
		strings.Contains(before.body, "proofOverrides") {
		t.Fatal(before)
	}
	daemon = r.f.startOrreryd(t, true, "--holder-scope", r.scope)
	current, err := provider.GetDBVersion(ctx)
	traceCheck(t, err)
	if current < version || identity("judging") != before || r.run(t, run).GetJudgeStep() != judge {
		t.Fatal("in-flight run changed during migration")
	}
	requireProcessRunning(t, pid)
	stepReadoptTouch(t, filepath.Join(dir, "fakeclaude.release"))
	waitUntil(t, func() bool { return r.run(t, run).GetState() == "ended" })
	ended, steps := r.run(t, run), r.judgeSteps(t, run)
	if identity("ended") != before || len(r.runs(t)) != 1 || len(steps) != 1 || steps[0].GetId() != judge ||
		steps[0].GetEnd() != "done" ||
		!ended.GetPassed() ||
		ended.GetVerdict() != "holds" ||
		ended.GetExit() != 0 {
		t.Fatal(ended, steps)
	}
	serve, base := startAPIServe(t, r.f.env, r.f.server)
	registerServeDevices(t, base, exampleLogin)
	public := traceTransport{name: "public", client: orreryv1connect.NewProofsClient(&http.Client{}, base)}
	page := public.read(
		t,
		&v1.ProofsGetRequest{Version: 1, Root: &v1.ProofsGetRequest_Change{Change: evidenceKillEpic}},
	)
	if len(page.Records) != 1 {
		t.Fatal(page)
	}
	row := page.Records[0]
	if row.GetSummary().GetKind() != "legacy_run" || !strings.Contains(row.GetSummary().Title, run) ||
		row.State != v1.ProofRecord_OUTCOME_UNKNOWN ||
		row.Scope.Original != nil ||
		row.Scope.Authorized != nil ||
		len(row.Uncertainties) == 0 {
		t.Fatal(row)
	}
	wantExit(t, serve.stop(t), 0)
	wantExit(t, daemon.stop(t), 0)
	if counts := traceCounts(t, db); counts != [5]int{} {
		t.Fatal(counts)
	}
	r.requireLegacyBody(t)
	t.Logf(
		"schema %d -> %d agreement=%s body=%s workflow=%s/%s unchanged; judging run=%s judge=%s pid=%d -> resumed run=%s judge=%s once, verdict=%s; no declaration, zero pins/writes/records/links/outputs, public legacy_run UNKNOWN: %v",
		old,
		current,
		evidenceKillAgreement,
		traceHash([]byte(before.body)),
		before.workflow,
		before.hash,
		run,
		judge,
		pid,
		ended.Id,
		steps[0].Id,
		ended.Verdict,
		row.Uncertainties,
	)
}

func traceCounts(t *testing.T, db *sql.DB) [5]int {
	t.Helper()
	var n [5]int
	traceCheck(
		t,
		db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM proof_pins),(SELECT count(*) FROM proof_writes),
 (SELECT count(*) FROM proof_records),(SELECT count(*) FROM proof_links),(SELECT count(*) FROM proof_outputs)`).Scan(&n[0], &n[1], &n[2], &n[3], &n[4]),
	)
	return n
}

func (r *traceReplay) pin(t *testing.T, p traceProject) []byte {
	t.Helper()
	var data []byte
	var object, digest string
	traceCheck(
		t,
		r.db.QueryRowContext(t.Context(), `SELECT git_object,sha256,pin_json FROM proof_pins WHERE change_id=? AND version=1`, p.scope.Change).
			Scan(&object, &digest, &data),
	)
	var got proof.Pin
	traceCheck(t, json.Unmarshal(data, &got))
	if object != p.pin.GitObject || digest != p.pin.SHA256 || traceJSON(t, got) != traceJSON(t, p.pin) {
		t.Fatalf("stored %s want %s", data, traceJSON(t, p.pin))
	}
	return data
}

func (r *traceReplay) fileGraph(t *testing.T) {
	t.Helper()
	s := traceStore(t, r.f.dbPath)
	for _, p := range []traceProject{r.producer, r.reader} {
		traceCheck(t, s.PauseEpic(t.Context(), p.scope.Change, store.Maker{By: store.MakerOwner}, r.at))
		r.task(t, p)
	}
	stop := traceConsumer(r.producer, "stop", "green", 0)
	red := traceConsumer(r.reader, "red", "red", 0)
	index := traceConsumer(r.reader, "index", "green", 0)
	context := traceConsumer(r.reader, "context", "green", 1)
	format := traceConsumer(r.reader, "format", "green", 2)
	producer := r.definitions(t, r.producer, "producer", stop)
	manual := r.definitions(t, r.reader, "manual", red, index, context, format)
	requested := proto.CloneOf(producer[1])
	requested.Id, requested.Reason = "requested", "Before resolving candidate tree"
	requested.GetManifest().Tree = ""
	requested.GetManifest().Digest = ""
	requested.GetManifest().Digest = traceHash([]byte(traceJSON(t, requested.GetManifest())))
	r.prior = r.append(t, s, "requested", 0, requested)
	producer[1].SupersedesIds = []string{requested.Id}
	producer = append(producer, r.capture(t, s, r.producer, stop, "producer-manifest", "aa01")...)
	producer = append(producer, r.edge("direct", stop, "stop-claim", "stop-obs"))
	producer = append(
		producer,
		r.review(stop, "sibling", "Sibling recorded controlled grace, QUIT and exit 0", "", traceOK)...)
	r.produced = r.append(t, s, "producer", r.prior.Sequence, producer...)
	for i, c := range []*v1.ProofRecord_Consumer{red, index, context, format} {
		manual = append(manual, r.capture(t, s, r.reader, c, "manual-manifest", fmt.Sprintf("bb0%d", i+1))...)
	}
	manual = append(manual, r.apply(stop, context)...)
	manual = append(
		manual,
		r.review(
			context,
			"context",
			"Context passed but lacks its own grace, signal and exit witness",
			"reuse-result",
			traceMissing,
		)...)
	manual = append(
		manual,
		r.edge("shared", context, "context-claim", "stop-obs"),
		r.edge("local", context, "context-claim", "context-obs"),
	)
	r.append(t, s, "manual", 0, manual...)
	traceCheck(t, s.Close())
}

func (r *traceReplay) stored(t *testing.T, id string) *proof.Record {
	t.Helper()
	var data []byte
	traceCheck(
		t,
		r.db.QueryRowContext(t.Context(), `SELECT record_pb FROM proof_records WHERE id=? AND version=1 AND contract=? AND contract_version=1 AND plan=1`, id, evidenceKillAgreement).
			Scan(&data),
	)
	row := new(proof.Record)
	traceCheck(t, proto.Unmarshal(data, row))
	if !proto.Equal(row, r.want[id]) {
		t.Fatalf("row %s: %v want %v", id, row, r.want[id])
	}
	return row
}

func traceDetail(t *testing.T, tr traceTransport, id, snapshot string) *proof.Record {
	t.Helper()
	q := traceRoot()
	q.Snapshot = snapshot
	q.Selector = &v1.ProofsGetRequest_RecordId{RecordId: id}
	rows := tr.read(t, q).Records
	if len(rows) != 1 || rows[0].Id != id {
		t.Fatalf("%s detail %s: %v", tr.name, id, rows)
	}
	return rows[0]
}

func (r *traceReplay) graph(t *testing.T) {
	if got := traceCounts(t, r.db); got != [5]int{2, 3, len(r.want), 3, 5} {
		t.Fatalf("unexpected graph counts: %v", got)
	}
	for id := range r.want {
		r.stored(t, id)
	}
	for _, tr := range r.transports {
		q := traceRoot()
		q.Snapshot = r.prior.Snapshot
		prior := tr.read(t, q)
		if len(prior.Records) != 1 || prior.Records[0].Id != "requested" ||
			!proto.Equal(traceDetail(t, tr, "requested", prior.Snapshot), r.want["requested"]) {
			t.Fatal(prior)
		}
		q = traceRoot()
		q.PageSize = 6
		seen := make(map[string]bool)
		runs := map[string]string{
			"aa01": traceProducer,
			"bb01": traceReader,
			"bb02": traceReader,
			"bb03": traceReader,
			"bb04": traceReader,
		}
		for {
			page := tr.read(t, q)
			if q.Snapshot != "" && page.Snapshot != q.Snapshot || page.Artifact != nil {
				t.Fatal("snapshot drift or unsolicited bytes")
			}
			q.Snapshot, q.Continuation = page.Snapshot, page.Continuation
			for _, row := range page.Records {
				if seen[row.Id] || row.GetSummary() == nil {
					t.Fatal(row)
				}
				seen[row.Id] = true
				if row.GetSummary().Kind == "legacy_run" {
					run, _, _ := strings.Cut(row.GetSummary().Title, " ")
					if owner, ok := runs[run]; !ok || owner != row.Scope.Change {
						t.Fatal(row)
					}
					delete(runs, run)
					continue
				}
				if !proto.Equal(traceDetail(t, tr, row.Id, q.Snapshot), r.want[row.Id]) {
					t.Fatalf("%s differs from filed %s", tr.name, row.Id)
				}
			}
			if q.Continuation == "" {
				break
			}
		}
		for id := range r.want {
			if !seen[id] {
				t.Fatalf("%s omitted %s", tr.name, id)
			}
		}
		if len(runs) != 0 {
			t.Fatalf("%s missing run summaries: %v", tr.name, runs)
		}
		for _, edge := range []struct {
			anchor  string
			reverse bool
			ids     []string
		}{{"stop-obs", true, []string{"direct", "shared"}}, {"context-claim", false, []string{"local", "shared"}}} {
			q.Selector = &v1.ProofsGetRequest_Links{
				Links: &v1.ProofsGetRequest_Neighborhood{RecordId: edge.anchor, Reverse: edge.reverse},
			}
			links := tr.read(t, q).Records
			if len(links) != 2 || !proto.Equal(links[0], r.want[edge.ids[0]]) ||
				!proto.Equal(links[1], r.want[edge.ids[1]]) {
				t.Fatal(links)
			}
		}
		t.Logf(
			"%s = SQL: %d records, 5 run summaries; snapshot %s requested -> current %s resolved supersedes requested, many-to-many direct/shared/local",
			tr.name,
			len(r.want),
			traceHash([]byte(prior.Snapshot))[:12],
			traceHash([]byte(q.Snapshot))[:12],
		)
	}
	for change, want := range map[string][3]string{traceProducer: {"", "aa01", ""}, traceReader: {"bb01", "bb02", "/bb03,bb04"}} {
		var slots [3]string
		traceCheck(
			t,
			r.db.QueryRowContext(t.Context(), `SELECT red_run,green_run,proof_runs FROM epic_tasks WHERE epic=? AND seq=1`, change).
				Scan(&slots[0], &slots[1], &slots[2]),
		)
		if slots != want {
			t.Fatalf("%s primary and additional run pointers %v want %v", change, slots, want)
		}
	}
	for _, id := range []string{"stop", "red", "index", "context", "format"} {
		a := r.stored(t, id+"-attempt").GetAttempt()
		c := a.Consumers[0]
		var run, phase, change, target string
		traceCheck(
			t,
			r.db.QueryRowContext(t.Context(), `SELECT r.id,r.phase,d.change_id,d.target FROM evidence_runs r JOIN delivery_proofs d ON r.id=d.run
 JOIN proof_outputs o ON o.run=r.id WHERE o.observation_id=? AND r.epic=d.change_id AND r.item='T1' AND d.requirement='R1' AND d.task=1 AND r.revision=?`, id+"-obs", c.Scope.Candidate).
				Scan(&run, &phase, &change, &target),
		)
		if run != a.Run || phase != c.Phase || change != c.Scope.Change || target != "main" || c.Slot == nil {
			t.Fatal(a)
		}
		m := r.stored(t, a.ManifestId).GetManifest()
		t.Logf(
			"%s %s/%s v%d try=%d slot=%d phase=%s %s/%s run=%s manifest=%s tree=%s cost=unknown actor=%s target=%s original/effective/authorized=1:1",
			change,
			c.Requirement,
			c.Task,
			c.TaskVersion,
			c.TaskTry,
			c.GetSlot(),
			phase,
			c.Obligation,
			c.Expectation,
			run,
			m.Digest[:12],
			m.Tree,
			r.actor,
			target,
		)
	}
	t.Run("mixed_members", r.mixed)
}

func traceArtifact() *v1.ProofsGetRequest {
	q := traceRoot()
	q.Selector = &v1.ProofsGetRequest_Artifact{
		Artifact: &v1.ProofsGetRequest_ArtifactSelector{
			ObservationId: "stop-obs",
			Output:        &v1.ProofRecord_Output{Run: "aa01", Kind: "artifact", Name: "events.txt"},
		},
	}
	return q
}

func (r *traceReplay) mixed(t *testing.T) {
	data := r.events
	// Independent of both the judgment input and the observation's member array.
	var events = map[string][]string{}
	for line := range strings.Lines(string(data)) {
		member, event, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			t.Fatal(line)
		}
		events[member] = append(events[member], event)
	}
	if len(events) != 2 || strings.Join(events["context"], " ") != "start run pause continue inspect done pass" ||
		strings.Join(
			events["sibling"],
			" ",
		) != "start run pause continue inspect grace=controlled:1 signal=QUIT exit=0 done pass" {
		t.Fatal(events)
	}
	t.Logf("command aa01: 14 routine events, context=%v sibling=%v", events["context"], events["sibling"])
	check := func(name string, get func(string) *proof.Record) {
		attempt := get("stop-attempt").GetAttempt()
		obs := get("stop-obs").GetObservation()
		if attempt.Run != "aa01" || obs.AttemptId != attempt.AttemptId || obs.ExitCode == nil ||
			obs.GetExitCode() != 0 ||
			obs.Cost != nil ||
			len(obs.Members) != 2 ||
			obs.Digest != traceHash(data) {
			t.Fatal(attempt, obs)
		}
		for i, member := range []string{"context", "sibling"} {
			m := obs.Members[i]
			id, witness, outcome := "context", "", traceMissing
			if i == 1 {
				id, witness, outcome = "stop", "quit", traceOK
			}
			exp := get(id + "-expect").GetExpectation()
			pair := get(id + "-result").GetResult().GetReview()
			if m.Name != member || m.State != traceOK || m.Witness != witness || exp.Member != member ||
				!proto.Equal(pair.Receiver, exp.Consumer) ||
				pair.Execution.Outcome != traceOK ||
				pair.Assertion.Outcome != outcome ||
				!slices.Equal(pair.Assertion.ObservationIds, []string{"stop-obs"}) ||
				!slices.Equal(pair.Assertion.ExpectationIds, []string{id + "-expect"}) {
				t.Fatal(m, exp, pair)
			}
			t.Logf(
				"%s run=%s observation=stop-obs exit=%d %s pass witness=%q expected=%s/%s slot=%d %s execution=%s assertion=%s: %s",
				name,
				attempt.Run,
				obs.GetExitCode(),
				member,
				m.Witness,
				exp.Consumer.Scope.Change,
				exp.Witness,
				exp.Consumer.GetSlot(),
				exp.Assertion,
				pair.Execution.Outcome,
				pair.Assertion.Outcome,
				pair.Assertion.Reason,
			)
		}
	}
	check("store", func(id string) *proof.Record { return r.stored(t, id) })
	for _, tr := range r.transports {
		page := tr.read(t, traceArtifact())
		if !bytes.Equal(page.Artifact, data) {
			t.Fatal("artifact differs from command")
		}
		check(tr.name, func(id string) *proof.Record { return traceDetail(t, tr, id, page.Snapshot) })
	}
}

func (r *traceReplay) refuseWrites(t *testing.T) {
	t.Helper()
	s := traceStore(t, r.f.dbPath)
	before := traceCounts(t, r.db)
	c := r.want["stop-expect"].GetExpectation().Consumer
	good := r.edge("partial", c, "stop-expect", "stop-obs")
	bad := r.edge("forged", c, "context-claim", "stop-obs")
	for _, tc := range []struct {
		id      string
		prev    int64
		records []*proof.Record
		want    error
	}{
		{"stale-write", r.prior.Sequence, []*proof.Record{good}, proof.ErrStale},
		{"forged-link", r.produced.Sequence, []*proof.Record{good, bad}, proof.ErrForbidden},
	} {
		receipt, err := s.AppendProofs(
			t.Context(),
			proof.Append{
				Version:  1,
				Actor:    r.actor,
				Scope:    c.Scope,
				Previous: tc.prev,
				WriteID:  tc.id,
				Records:  tc.records,
			},
		)
		after := traceCounts(t, r.db)
		if !errors.Is(err, tc.want) || receipt.Sequence != 0 || before != after {
			t.Fatal(tc.id, receipt, err, after)
		}
		t.Logf("%s refused: %v; pins/writes/records/links/outputs %v -> %v", tc.id, err, before, after)
	}
	traceCheck(t, s.Close())
}

func (r *traceReplay) bytes(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	pub, private := r.transports[0], r.transports[1]
	denied := func(label string, err error) {
		t.Helper()
		if connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("%s: %v", label, err)
		}
		t.Logf("unauthorized bytes %s refused: %v", label, err)
	}
	_, err := private.client.Get(ctx, traceSession(traceArtifact(), r.foreign))
	denied("session foreign", err)
	forged := guardedRequest(traceArtifact())
	forged.Header().Set(protocol.HeaderOwnerLogin, exampleLogin)
	_, err = private.client.Get(ctx, forged)
	denied("session forged owner", err)
	for _, tr := range r.transports {
		q := traceArtifact()
		q.GetArtifact().Output.Run = "bb01"
		req := guardedRequest(q)
		if tr.caller != "" {
			req = traceSession(q, r.actor)
		}
		_, err = tr.client.Get(ctx, req)
		denied(tr.name+" forged run", err)
	}
	stranger := guardedRequest(traceArtifact())
	stranger.Header().Set(server.HeaderLogin, strangerLogin)
	_, err = pub.client.Get(ctx, stranger)
	denied("public foreign", err)
	old := &engine.GetEvidenceArtifactRequest{Run: "aa01", Name: "events.txt"}
	allowed, err := r.evidence().GetEvidenceArtifact(ctx, traceSession(old, r.actor))
	traceCheck(t, err)
	legacy := orreryv1connect.NewEvidenceClient(&http.Client{}, r.url)
	key := &v1.EvidenceArtifactRequest{Run: old.Run, Name: old.Name}
	public, err := legacy.Artifact(ctx, guardedRequest(key))
	traceCheck(t, err)
	if !bytes.Equal(allowed.Msg.Data, r.events) || !bytes.Equal(public.Msg.Data, allowed.Msg.Data) {
		t.Fatal("legacy output mismatch")
	}
	t.Logf(
		"allowed bytes public=session=legacy routes=command: %d sha256=%s",
		len(public.Msg.Data),
		traceHash(public.Msg.Data),
	)
	_, err = r.evidence().GetEvidenceArtifact(ctx, traceSession(old, r.foreign))
	denied("legacy session foreign", err)
	other := guardedRequest(key)
	other.Header().Set(server.HeaderLogin, strangerLogin)
	_, err = legacy.Artifact(ctx, other)
	denied("legacy public foreign", err)
	forgedOld := guardedRequest(old)
	forgedOld.Header().Set(protocol.HeaderOwnerLogin, exampleLogin)
	_, err = r.evidence().GetEvidenceArtifact(ctx, forgedOld)
	denied("legacy session forged owner", err)
	old.Name, key.Name = "other.txt", "other.txt"
	_, err = r.evidence().GetEvidenceArtifact(ctx, traceSession(old, r.actor))
	denied("legacy session forged name", err)
	_, err = legacy.Artifact(ctx, guardedRequest(key))
	denied("legacy public forged name", err)
}

func (r *traceReplay) parity(t *testing.T) {
	env := append(slices.Clone(r.f.env), protocol.EnvSession+"="+r.actor)
	check := func(label, text string) {
		page := new(v1.ProofsGetResponse)
		traceCheck(t, protojson.Unmarshal([]byte(text), page))
		if page.Version != 1 || page.Snapshot == "" || len(page.Records) != 1 ||
			!proto.Equal(page.Records[0], r.want["context-result"]) {
			t.Fatal(label, page)
		}
		t.Logf("%s = stored context-result, protocol v%d execution succeeded, assertion missing", label, page.Version)
	}
	out := runCommand(t, "orrery", "", env, "plan", "trace", "--change", traceReader, "--record-id", "context-result")
	wantExit(t, out, 0)
	check("CLI plan trace", out.stdout)
	args := map[string]string{"change": traceReader, "recordId": "context-result"}
	out = runCommand(t, "orrery", traceJSON(t, args), env, "tool", "proof_get")
	wantExit(t, out, 0)
	check("CLI tool proof_get", out.stdout)
	for _, argv := range [][]string{{"mcp"}, {"mcp", "--step"}} {
		cmd := exec.CommandContext(t.Context(), orreryPath(), argv...)
		cmd.Env = env
		client := mcp.NewClient(&mcp.Implementation{Name: "trace", Version: "1"}, nil)
		session, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
		traceCheck(t, err)
		result, callErr := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "proof_get", Arguments: args})
		traceCheck(t, session.Close())
		traceCheck(t, callErr)
		if result.IsError || len(result.Content) != 1 {
			t.Fatal(result)
		}
		text, ok := result.Content[0].(*mcp.TextContent)
		if !ok {
			t.Fatal(result)
		}
		check("MCP "+strings.Join(argv, " ")+" proof_get", text.Text)
	}
	desc := traceRoot().ProtoReflect().Descriptor()
	methods := desc.ParentFile().Services().ByName("Proofs").Methods()
	get := methods.ByName("Get")
	path := orreryv1connect.ProofsGetProcedure
	if methods.Len() != 1 || get.Input() != desc ||
		get.Output() != new(v1.ProofsGetResponse).ProtoReflect().Descriptor() ||
		path != "/orrery.v1.Proofs/Get" ||
		desc.Fields().ByName("artifact").Number() != 12 ||
		!get.Output().Fields().ByName("artifact").HasPresence() {
		t.Fatal(get)
	}
	source := func(file string, terms ...string) {
		t.Helper()
		body := string(traceFile(t, filepath.Join("../..", file)))
		for _, term := range terms {
			if !strings.Contains(body, term) {
				t.Fatalf("%s lacks %q", file, term)
			}
		}
	}
	source(
		"web/src/gen/orrery/v1/proofs_pb.ts",
		"orrery.v1.Proofs.Get",
		"input: typeof ProofsGetRequestSchema",
		"output: typeof ProofsGetResponseSchema",
	)
	source("web/src/client.ts", "proofs: createClient(Proofs, transport)")
	source(
		"web/src/client.test.ts",
		path,
		"proofs.get(",
		"Code.PermissionDenied",
		"X-Orrery-Device",
		`continuation: "cursor"`,
	)
	source("web/src/fixtures/transport.ts", "No proof trace for this historical record")
	const android = "android/app/src/"
	const pkg = "io/github/joshsymonds/orrery/"
	const web = "web/src/gen/orrery/v1/proofs_pb.ts"
	for _, msg := range []proto.Message{traceRoot(), new(v1.ProofsGetResponse), new(proof.Record)} {
		d := msg.ProtoReflect().Descriptor()
		java := android + "main/java/" + pkg + "gen/orrery/v1/" + string(d.Name()) + ".java"
		javaFields := make([]string, 0, d.Fields().Len())
		webFields := make([]string, 0, d.Fields().Len())
		for i := range d.Fields().Len() {
			f := d.Fields().Get(i)
			javaFields = append(
				javaFields,
				fmt.Sprintf("%s_FIELD_NUMBER = %d;", strings.ToUpper(string(f.Name())), f.Number()),
			)
			webFields = append(webFields, fmt.Sprintf(" %s = %d;", f.Name(), f.Number()))
		}
		source(java, javaFields...)
		source(web, webFields...)
		t.Logf("%s: %d generated field names and numbers match Go/web/Android", d.FullName(), d.Fields().Len())
	}
	override := new(engine.EpicContract).ProtoReflect().Descriptor().Fields().ByName("proof_overrides")
	if override.Number() != 22 || override.JSONName() != "proofOverrides" ||
		!override.Message().Messages().ByName("Override").Fields().ByName("fresh").HasPresence() {
		t.Fatal(override)
	}
	source(
		android+"main/java/"+pkg+"gen/orrery/v1/ProofsClient.kt",
		path[1:],
		"ProofsGetRequest::class",
		"ProofsGetResponse::class",
	)
	source(
		android+"main/kotlin/"+pkg+"api/OrreryClient.kt",
		"ProofsClient(protocol)",
		"call(write = false) { standard.proofs.get(request, CLIENT_HEADERS) }",
	)
	source(
		android+"test/kotlin/"+pkg+"api/OrreryClientProofsTest.kt",
		path,
		"client.proofs(query)",
		"Code.PERMISSION_DENIED",
		"x-orrery-client",
		`setContinuation("cursor")`,
	)
	source(
		"docs/designs.md",
		"orrery plan trace",
		"--record-id",
		"--observation-id",
		"--links",
		"--reverse",
		"--snapshot",
		"--continuation",
	)
	source("docs/engine-protocol.md", "Both MCP tables", "orrery tool proof_get", "proofs.get", "OrreryClient.proofs")
	source("docs/contract.md", "`orrery.v1.Proofs.Get` is read-only")
	source(
		"docs/proof-records.md",
		".orrery/proofs.toml",
		"proofOverrides",
		"legacy_run",
		"supersedesIds",
		"AuthorizeProofArtifact",
	)
	source("CONTRIBUTING.md", "orrery plan trace", "proof_get", "Proofs.Get")
	t.Logf(
		"generated Go descriptor %s %s -> %s; web and Android generated clients + scoped cursor/header/refusal fixtures match; docs designs/engine-protocol/contract/proof-records/CONTRIBUTING agree",
		path,
		desc.FullName(),
		get.Output().FullName(),
	)
}
