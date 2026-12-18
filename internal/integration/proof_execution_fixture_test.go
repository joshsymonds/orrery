//go:build proofreplay

package integration_test

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

const checkScript = `set -eu
printf '%s %s %s\n' "$WORK" "$SELECTION" "$PWD" >> "$ROOT/starts"
printf '%s %s\n' "$WORK" "$SELECTION" > "$ROOT/started"
read -r signal < "$ROOT/$WORK"
test "$signal" = go
case "$SELECTION" in
 other) echo '{"Action":"pass","Test":"Other"}' ;;
 *) printf '{"Action":"pass","Test":"Quota","Output":"%s"}\n' "$WORK" ;;
esac > events.txt
`

type executionReplay struct {
	traceReplay
	inventory    *v1.ProofRecord_Manifest
	driver       *clock.Driver
	root, binary string
	ledger       *sql.DB
	child        *exec.Cmd
	input        io.WriteCloser
	lines        chan string
	barrier      *os.File
	release      map[string]*os.File
	mu           sync.Mutex
	judgments    map[string]int
}

func executionPipe(t *testing.T, path string) *os.File {
	t.Helper()
	traceCheck(t, syscall.Mkfifo(path, 0600))
	f, err := os.OpenFile(path, os.O_RDWR, 0600)
	traceCheck(t, err)
	t.Cleanup(func() { traceCheck(t, f.Close()) })
	return f
}

func newExecutionReplay(t *testing.T) *executionReplay {
	t.Helper()
	root, err := os.MkdirTemp("", "pr-")
	traceCheck(t, err)
	t.Cleanup(func() { traceCheck(t, os.RemoveAll(root)) })
	dir := os.Getenv(binDirEnv)
	r := &executionReplay{root: root, binary: filepath.Join(dir, "proof-orreryd"), release: map[string]*os.File{}}
	r.actor, r.at, r.want = "writer", time.Unix(1730000000, 0), map[string]*proof.Record{}
	r.driver, err = clock.NewDriver(root, r.at)
	traceCheck(t, err)
	build := exec.CommandContext(
		t.Context(),
		"go",
		"build",
		"-tags",
		"sqlite_preupdate_hook,libsqlite3,proofreplay",
		"-o",
		r.binary,
		"../../cmd/orreryd",
	)
	if out, buildErr := build.CombinedOutput(); buildErr != nil {
		t.Fatalf("build replay daemon %v %s", buildErr, out)
	}
	r.barrier = executionPipe(t, filepath.Join(root, "started"))
	traceCheck(t, os.Mkdir(filepath.Join(root, "orrery"), 0700))
	stepReadoptWrite(t, filepath.Join(root, "orrery", "pools.toml"), `[pools.gate]
host="synthetic-host"
cap=2
members=["one","two"]
wake=["wake"]
wake_limit=60
status=["status"]
status_limit=60
admit=["admit"]
admit_limit=60
`)
	repo := t.TempDir()
	stepReadoptGit(t, repo, "init", "-q", "-b", "main")
	decl := strings.Replace(quotaDeclaration, "quotaReplayLegacyAndNativeOnly", "Quota", 1)
	decl = strings.Replace(decl, `"sh"`, `"/bin/sh"`, 1)
	decl = strings.Replace(
		decl,
		`"events.txt"]}]`,
		`"events.txt"]},{id="other",selector="Other",artifacts=["events.txt"]}]`,
		1,
	)
	r.reader = traceProjectAt(t, repo, traceReader, decl, "exercise", checkScript)
	r.producer = r.reader
	r.producer.scope = proto.CloneOf(r.reader.scope)
	r.producer.scope.Change = "manual-7654321/contributor"
	path := filepath.Join(root, "orrery.db")
	s := traceStore(t, path)
	r.beginChecks(t, s)
	r.seed(t, s, r.reader, []string{"shared", "parallel", "mixed", "policy", "isolated", "restore"})
	r.seed(t, s, r.producer, []string{"dissent", "cancel", "late"})
	traceCheck(t, s.Close())
	r.ledger = traceDB(t, path)
	t.Cleanup(func() {
		if r.child != nil {
			r.kill(t)
		}
	})
	return r
}

func (r *executionReplay) beginChecks(t *testing.T, s *store.Store) {
	t.Helper()
	ctx := t.Context()
	traceCheck(
		t,
		s.ApplyEngine(ctx, []store.EngineOp{store.EngineAdd{ID: r.actor, Dir: r.reader.dir, State: "idle"}}, r.at),
	)
	traceCheck(
		t,
		s.CreateDesign(ctx, store.Design{ID: traceDesign, Title: "Checks", Conversation: r.actor, Created: r.at}),
	)
	spec := traceContract(r.reader, "R1", "R2")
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
				Repository: spec.Repository,
				Title:      spec.Title,
				Body:       string(body),
				Writer:     r.actor,
				At:         r.at.Unix(),
			},
		),
	)
	req := &v1.DeliveryDecideRequest{
		Contract: spec.Id,
		Version:  1,
		Action:   "plan",
		Reason:   "Check both Changes",
		Proposed: &v1.DeliveryPlan{},
	}
	var rows []store.ChangeRow
	for i, p := range []traceProject{r.reader, r.producer} {
		sub := traceContract(p, "R1", "R2")
		if i == 0 {
			sub.Requirements = sub.Requirements[:1]
		}
		data, marshalErr := protojson.Marshal(sub)
		traceCheck(t, marshalErr)
		change := &v1.DeliveryChange{
			Id:            sub.Id,
			Repository:    p.dir,
			Title:         sub.Title,
			Host:          testHost,
			Base:          sub.Base,
			Target:        "main",
			Reason:        "Measure quota",
			Specification: string(data),
			Owns:          []string{"R1"},
		}
		if i == 1 {
			change.Owns = []string{"R2"}
			change.Contributes = []string{"R1"}
		}
		req.Proposed.Changes = append(req.Proposed.Changes, change)
		row := store.ChangeRow{
			ID:           change.Id,
			Repository:   p.dir,
			Title:        sub.Title,
			Base:         sub.Base,
			Host:         testHost,
			Phase:        "accepted",
			Created:      r.at,
			Changed:      r.at,
			ProofPin:     &p.pin,
			Requirements: []store.ChangeRequirement{store.RequirementOf(sub.Requirements[0])},
		}
		if i == 1 {
			row.Requirements = append(row.Requirements, store.RequirementOf(sub.Requirements[1]))
		}
		row.Workflow.Name = store.DefaultWorkflowName
		rows = append(rows, row)
	}
	stage := func(context.Context, string, []string) (store.AcceptedOpen, error) { return store.AcceptedOpen{}, nil }
	_, err = s.DecideDelivery(ctx, req, "director", r.actor, r.at, nil, stage)
	traceCheck(t, err)
	req.Action, req.Proposed, req.Plan = "begin", nil, 1
	_, err = s.DecideDelivery(ctx, req, "owner", "", r.at, rows, stage)
	traceCheck(t, err)
}

func (r *executionReplay) save(t *testing.T, id string, msg proto.Message) {
	t.Helper()
	data, err := proto.Marshal(msg)
	traceCheck(t, err)
	traceCheck(t, os.WriteFile(filepath.Join(r.root, id), data, 0600))
}

func (r *executionReplay) seed(t *testing.T, s *store.Store, p traceProject, names []string) {
	t.Helper()
	var seq int64
	for _, id := range names {
		c := traceConsumer(p, id, "green", 0)
		c.Task, c.TaskVersion, c.TaskTry = "", 0, 0
		r.save(t, id, c)
		nodes := r.definitions(t, p, id, c)
		m := nodes[1].GetManifest()
		m.Coverage = &v1.ProofRecord_Coverage{
			Kind:    "suite",
			Basis:   "project members",
			Members: []string{"quota", "other"},
		}
		for _, list := range [][]*v1.ProofRecord_Input{m.Sources, m.Config} {
			list[0].Provenance = "fixture git"
		}
		for name, inv := range map[string]*[]*v1.ProofRecord_Input{"base": &m.SelectionBases, "dependencies": &m.Dependencies, "tools": &m.Toolchain, "env": &m.Environment, "external": &m.External} {
			*inv = []*v1.ProofRecord_Input{
				{
					Name:       name,
					Identity:   p.scope.Base,
					Sha256:     traceHash([]byte(name)),
					State:      traceOK,
					Provenance: "controlled fixture",
				},
			}
		}
		digest, err := proof.ManifestDigest(m)
		traceCheck(t, err)
		m.Digest = digest
		r.inventory = proto.CloneOf(m)
		r.save(t, "inventory", m)
		seq = r.append(t, s, id, seq, nodes...).Sequence
		r.release[id] = executionPipe(t, filepath.Join(r.root, id+"-request"))
	}
}

func (r *executionReplay) startDaemon(t *testing.T) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), r.binary, "--proof-replay", r.root)
	cmd.Env = scrubbedEnv("XDG_CONFIG_HOME=" + r.root)
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	traceCheck(t, err)
	out, err := cmd.StdoutPipe()
	traceCheck(t, err)
	traceCheck(t, cmd.Start())
	r.child, r.input = cmd, input
	lines := make(chan string, 32)
	r.lines = lines
	go func() {
		defer close(lines)
		scan := bufio.NewScanner(out)
		for scan.Scan() {
			// Count calls before filing. A killed reviewer and a withdrawn
			// consumer both cost a call even though neither files a verdict.
			if key, ok := strings.CutPrefix(scan.Text(), "judgment "); ok {
				r.mu.Lock()
				if r.judgments == nil {
					r.judgments = make(map[string]int)
				}
				r.judgments[key]++
				r.mu.Unlock()
				continue
			}
			lines <- scan.Text()
		}
		if err := scan.Err(); err != nil {
			lines <- err.Error()
		}
	}()
}
func (r *executionReplay) kill(t *testing.T) {
	t.Helper()
	child := r.child
	r.child = nil
	traceCheck(t, child.Process.Kill())
	if err := child.Wait(); err == nil ||
		!child.ProcessState.Exited() && child.ProcessState.String() != "signal: killed" {
		t.Fatal("kill", err)
	}
}
func (r *executionReplay) send(t *testing.T, cmd string) {
	t.Helper()
	_, err := fmt.Fprintln(r.input, cmd)
	traceCheck(t, err)
}

// watchRulings observes commits in the private replay database. Timer
// lengths cannot identify a particular ruling when another look is due first.
func (r *executionReplay) watchRulings(t *testing.T) func(string) {
	t.Helper()
	db := pgtest.Admin(t, filepath.Join(r.root, "orrery.db"))
	t.Cleanup(func() { traceCheck(t, db.Close()) })
	conn, err := db.Conn(t.Context())
	traceCheck(t, err)
	t.Cleanup(func() { traceCheck(t, conn.Close()) })
	const watch = `
	CREATE FUNCTION replay_ruling() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		PERFORM pg_notify('replay_ruling', TG_ARGV[0]);
		RETURN NEW;
	END $$;
	CREATE TRIGGER replay_loss AFTER UPDATE OF acknowledged_by ON fleet_reasons
	FOR EACH ROW WHEN (NEW.reason_id LIKE 'loss:%' AND NEW.acknowledged_by IS NOT NULL)
	EXECUTE FUNCTION replay_ruling('loss');
	CREATE TRIGGER replay_hold AFTER INSERT ON fleet_warden_holds
	FOR EACH ROW WHEN (NEW.hold_id = 'pause') EXECUTE FUNCTION replay_ruling('hold');
	LISTEN replay_ruling`
	_, err = conn.ExecContext(t.Context(), watch)
	traceCheck(t, err)
	return func(want string) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		guard, stop := waittest.Guard(t)
		defer stop()
		done := make(chan error, 1)
		go func() {
			done <- conn.Raw(func(driver any) error {
				pg, ok := driver.(*stdlib.Conn)
				if !ok {
					return fmt.Errorf("unexpected PostgreSQL driver %T", driver)
				}
				note, readErr := pg.Conn().WaitForNotification(ctx)
				if readErr != nil {
					return fmt.Errorf("wait for %s ruling: %w", want, readErr)
				}
				if note.Payload != want {
					return fmt.Errorf("committed %q, want %q", note.Payload, want)
				}
				return nil
			})
		}()
		select {
		case waitErr := <-done:
			traceCheck(t, waitErr)
		case <-guard:
			t.Fatalf("waiting for committed %s ruling", want)
		}
	}
}
func (r *executionReplay) expect(t *testing.T, want string) {
	t.Helper()
	if got := <-r.lines; got != want {
		t.Fatalf("daemon got %q want %q", got, want)
	}
}
func (r *executionReplay) launch(t *testing.T, cmd string) {
	t.Helper()
	r.send(t, cmd)
	id := strings.Fields(cmd)[1]
	r.expect(t, `waiting proof:"`+id+`-request":1`)
	r.send(t, "admit")
	r.awaitStart(t, id, strings.Join(strings.Fields(cmd)[2:], ","))
}
func (r *executionReplay) awaitStart(t *testing.T, id, selection string) {
	t.Helper()
	started := make(chan string, 1)
	go func() {
		line, err := bufio.NewReader(r.barrier).ReadString('\n')
		if err != nil {
			started <- err.Error()
			return
		}
		started <- strings.TrimSpace(line)
	}()
	select {
	case line := <-r.lines:
		t.Fatalf("before barrier %q", line)
	case got := <-started:
		if got != id+"-request "+selection {
			t.Fatal(got)
		}
	}
}
func (r *executionReplay) allow(t *testing.T, id string) {
	t.Helper()
	_, err := fmt.Fprintln(r.release[id], "go")
	traceCheck(t, err)
}
func (r *executionReplay) count(t *testing.T, q string) int {
	t.Helper()
	var n int
	traceCheck(t, r.ledger.QueryRowContext(t.Context(), "SELECT count(*) FROM "+q).Scan(&n))
	return n
}

func (r *executionReplay) finish(t *testing.T, cmd string) {
	t.Helper()
	id := strings.Fields(cmd)[1]
	r.allow(t, id)
	r.expect(t, "review "+id)
	r.send(t, "file")
	r.expect(t, "done "+cmd)
}

func (r *executionReplay) starts(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.root, "starts"))
	traceCheck(t, err)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}
func (r *executionReplay) checkOverlap(t *testing.T, id string) {
	t.Helper()
	starts := r.starts(t)
	a, b := strings.Fields(starts[0]), strings.Fields(starts[len(starts)-1])
	if a[0] != "shared-request" || b[0] != id+"-request" || a[2] == b[2] || r.count(t, "grants") != 2 ||
		r.count(t, "evidence_captures WHERE state='running'") != 2 {
		t.Fatal(starts, r.count(t, "grants"))
	}
	t.Log("FIFO barrier overlap, same revision isolated report directories", a, b)
}

func (r *executionReplay) records(t *testing.T, table string, read func([]byte)) {
	t.Helper()
	rows, err := r.ledger.QueryContext(t.Context(), "SELECT record_pb FROM "+table)
	traceCheck(t, err)
	defer func() { traceCheck(t, rows.Close()) }()
	for rows.Next() {
		var b []byte
		traceCheck(t, rows.Scan(&b))
		read(b)
	}
	traceCheck(t, rows.Err())
}
func (r *executionReplay) checkJudgments(t *testing.T) {
	t.Helper()
	want := map[string]int{"recovery": 1}
	for _, id := range []string{"shared", "dissent", "late", "policy", "isolated", "restore", "parallel"} {
		want["applicability "+id] = 1
		want["review "+id] = 1
	}
	want["review restore"]++ // Killed at the filing barrier.
	r.mu.Lock()
	defer r.mu.Unlock()
	if !maps.Equal(r.judgments, want) {
		t.Fatalf("judgment calls %v, want %v", r.judgments, want)
	}
	t.Logf("judgment calls %v", r.judgments)
}

func (r *executionReplay) audit(t *testing.T, n, observations, reviews int) {
	t.Helper()
	grants := map[string]bool{}
	byWork := map[string]int{}
	attempts := map[string]string{}
	ended := map[string]string{}
	results := 0
	r.records(t, "fleet_records", func(b []byte) {
		var f fv.FleetRecord
		traceCheck(t, proto.Unmarshal(b, &f))
		if a := f.GetAttempt(); a != nil {
			if grants[a.GrantId] || a.GrantId == "" {
				t.Fatal(a)
			}
			grants[a.GrantId] = true
			attempts[f.RecordId] = f.RequestId
			byWork[f.RequestId]++
		}
		if f.GetResult() != nil {
			results++
			ended[f.GetResult().AttemptId] = f.RequestId
		}
	})
	for id, req := range attempts {
		if ended[id] != req {
			t.Fatal("unaccounted attempt", id, req)
		}
	}
	sources := map[string]string{}
	verdicts := map[string]string{}
	obs := 0
	r.records(t, "proof_records", func(b []byte) {
		rec, err := proof.Decode(b)
		traceCheck(t, err)
		if rec.GetObservation() != nil {
			obs++
			sources[rec.Id] = rec.RequestId
		}
		if v := rec.GetResult().GetReview(); v != nil {
			id := v.Receiver.ConsumerId
			want := traceOK
			if id == "dissent" {
				want = v1.ProofRecord_OUTCOME_FAILED
			}
			if verdicts[id] != "" || v.Execution.Outcome != traceOK || v.Assertion.Outcome != want || id == "cancel" ||
				id == "late" {
				t.Fatal(v)
			}
			verdicts[id] = v.Assertion.ObservationIds[0]
		}
	})
	starts := r.starts(t)
	for id, obsID := range verdicts {
		source := id
		if id == "dissent" {
			source = "shared"
		}
		if sources[obsID] != source+"-request" {
			t.Fatal("wrong report", id, obsID)
		}
	}
	for _, line := range starts {
		fields := strings.Fields(line)
		generation := 1
		if fields[1] == "other" {
			generation = 2
		}
		req := fmt.Sprintf("proof:%q:%d", fields[0], generation)
		byWork[req]--
	}
	for req, balance := range byWork {
		if balance != 0 {
			t.Fatal("unmatched grant", req, balance)
		}
	}
	t.Logf(
		"physical starts=%d distinct grants=%d accounted results=%d observations=%d receiver verdicts=%d shared PASS dissent FAIL (same observation %s), cancelled and late reviews=0",
		len(starts),
		len(grants),
		results,
		obs,
		len(verdicts),
		verdicts["shared"],
	)
	if len(starts) != n || len(grants) != n || results != n || obs != observations ||
		obs != r.count(t, "proof_placements") ||
		obs != r.count(t, "evidence_runs WHERE state='ended'") ||
		len(verdicts) != reviews ||
		verdicts["shared"] == "" ||
		verdicts["shared"] != verdicts["dissent"] ||
		r.count(t, "proof_run_consumers WHERE detached=1") != 2 ||
		r.count(t, "grants") != 0 {
		t.Fatal("accounting or verdict mismatch")
	}
}

func (r *executionReplay) checkRecovery(t *testing.T) {
	t.Helper()
	costs := map[string]bool{}
	var selected, partial, retried bool
	r.records(t, "proof_records", func(b []byte) {
		rec, err := proof.Decode(b)
		traceCheck(t, err)
		if choice := rec.GetDecision().GetRecovery(); choice != nil {
			selected = choice.Action == "replace" && choice.ExpectedGeneration == 1 &&
				rec.Reason == "Report omitted Other"
		}
		if obs := rec.GetObservation(); obs != nil {
			if costs[obs.AttemptId] || obs.Cost == nil {
				t.Fatal("duplicate accounting", obs)
			}
			costs[obs.AttemptId] = true
			if rec.RequestId == "mixed-request" {
				states := map[string]v1.ProofRecord_Outcome{}
				for _, m := range obs.Members {
					states[m.Name] = m.State
				}
				partial = obs.Integrity == v1.ProofRecord_OUTCOME_MIXED && states["quota"] == traceOK &&
					states["other"] == v1.ProofRecord_OUTCOME_MISSING
			}
			if strings.HasSuffix(rec.RequestId, "/replacement") {
				retried = len(obs.Members) == 1 && obs.Members[0].Name == "other" && obs.Members[0].State == traceOK
			}
		}
	})
	if r.count(t, "(SELECT DISTINCT hash FROM evidence_artifacts WHERE state='kept' AND path='events.txt')") != 7 {
		t.Fatal("report collision")
	}
	if !selected || !partial || !retried || len(costs) != 7 ||
		r.count(t, "proof_run_results WHERE work_id='mixed-request' AND generation=2 AND member='quota'") != 0 {
		t.Fatal(selected, partial, retried, costs)
	}
	t.Log(
		"partial report retained quota and missing other, model selected only other for generation 2, no partial or late credit, distinct accounting",
		costs,
	)
}

func (r *executionReplay) restoreVerdicts(t *testing.T) int {
	t.Helper()
	applications, verdicts := 0, 0
	r.records(t, "proof_records", func(b []byte) {
		rec, err := proof.Decode(b)
		traceCheck(t, err)
		a := rec.GetResult().GetApplicability()
		if a.GetReceiver().GetConsumerId() == "restore" && rec.State == traceOK {
			applications++
		}
		if rec.GetResult().GetReview().GetReceiver().GetConsumerId() == "restore" {
			verdicts++
		}
	})
	if applications != 1 {
		t.Fatalf("restore applications=%d", applications)
	}
	return verdicts
}

func (r *executionReplay) driftRuntime(t *testing.T) {
	t.Helper()
	live := proto.CloneOf(r.inventory)
	live.External[0].Sha256 = traceHash([]byte("changed runtime"))
	digest, err := proof.ManifestDigest(live)
	traceCheck(t, err)
	live.Digest = digest
	r.save(t, "inventory", live)
}
