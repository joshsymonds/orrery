//go:build proofreplay

package integration_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/proof"
)

type cutoverBuild struct {
	daemon, dispatcher string
	pin                *proof.Pin
}

func buildCutover(t *testing.T) cutoverBuild {
	t.Helper()
	dir := t.TempDir()
	build := func(name, pkg string) string {
		path := filepath.Join(dir, name)
		cmd := exec.CommandContext(
			t.Context(),
			"go",
			"build",
			"-tags",
			"sqlite_preupdate_hook,libsqlite3,proofreplay",
			"-o",
			path,
			pkg,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		t.Logf("combined %s sha256=%s", name, traceHash(traceFile(t, path)))
		return path
	}
	pin, _ := reviewedReplayPin(t, "HEAD")
	return cutoverBuild{build("orreryd", "../../cmd/orreryd"), build("proofproject", "../../scripts/proofproject"), pin}
}

// The controlled daemon recipe is a transport for the reviewed dispatcher.
// Its Quota event means only that collection succeeded. The actual assertions
// are judged separately from the dispatcher's immutable outputs.
func captureBatch(
	t *testing.T,
	build cutoverBuild,
	side *ReplaySide,
	c CutoverCase,
	req proof.RecipeRequest,
) (proof.RecipeResult, int) {
	t.Helper()
	// Keep the holder socket below the Unix path limit even for nested subtests.
	root, err := shortRoot()
	traceCheck(t, err)
	t.Cleanup(func() { traceCheck(t, os.RemoveAll(root)) })
	r := &executionReplay{
		root:    root,
		binary:  meterReplay(t, root, req.Artifacts, build.daemon),
		release: map[string]*os.File{},
	}
	r.actor, r.at, r.want = "writer", time.Unix(1730000000, 0), map[string]*proof.Record{}
	r.driver, err = clock.NewDriver(root, r.at)
	traceCheck(t, err)
	r.barrier = executionPipe(t, filepath.Join(root, "started"))
	replayWrite(t, root, "orrery/pools.toml", `[pools.gate]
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
	replayGit(t, repo, "init", "-q", "-b", "main")
	decl := strings.NewReplacer(
		"quotaReplayLegacyAndNativeOnly",
		"Quota",
		`"sh"`,
		`"/bin/sh"`,
		`"events.txt"]}]`,
		`"events.txt"]},{id="other",selector="Other",artifacts=["events.txt"]}]`,
	).Replace(quotaDeclaration)
	data := freezeReplay(req)
	replayWrite(t, root, "request", data)
	script, _, ok := strings.Cut(checkScript, "case ")
	if !ok {
		t.Fatal("missing barrier")
	}
	script += fmt.Sprintf(`
test "$(sha256sum "$ROOT/request" | cut -d' ' -f1)" = %s
export TMPDIR=%s GOCACHE=%s/go GOLANGCI_LINT_CACHE=%s/lint
export LC_ALL=C GORACE=atexit_sleep_ms=0 GOFLAGS= GOWORK=off GOPROXY=off
env -u ORRERY_BOX_CACHE %s run claims < "$ROOT/request" > "$ROOT/result"
printf '{"Action":"pass","Test":"Quota","Output":"%%s"}\n' "$(sha256sum "$ROOT/result" | cut -d' ' -f1)" > events.txt
`, traceHash([]byte(data)), shellReplay(side.Cache), shellReplay(side.Cache), shellReplay(side.Cache), shellReplay(build.dispatcher))
	r.reader = traceProjectAt(t, repo, traceReader, decl, "exercise", script)
	r.producer = r.reader
	r.producer.scope = proto.CloneOf(r.reader.scope)
	r.producer.scope.Change = "manual-7654321/contributor"
	path := filepath.Join(root, "orrery.db")
	st := traceStore(t, path)
	r.beginChecks(t, st)
	r.seed(t, st, r.reader, []string{"shared"})
	if c.Input.Pair {
		r.seed(t, st, r.producer, []string{"peer"})
	}
	traceCheck(t, st.Close())
	r.ledger = traceDB(t, path)
	t.Cleanup(func() {
		if r.child != nil {
			r.kill(t)
		}
	})
	r.startDaemon(t)
	r.expect(t, "done resume")
	measureAdmission(t, r, req.Artifacts)
	n := 1
	if c.Input.Pair {
		n++
		r.send(t, "offer peer quota")
		r.expect(t, "done offer peer quota")
	}
	if len(r.starts(t)) != 1 || r.count(t, "grants") != 1 ||
		r.count(t, "proof_run_consumers WHERE work_id='shared-request' AND detached=0") != n {
		t.Fatal("wrong admission or ownership")
	}
	r.allow(t, "shared")
	for range n {
		line := <-r.lines
		if line != "review shared" && line != "review peer" {
			t.Fatalf("unexpected %s", line)
		}
		r.send(t, "file")
	}
	r.expect(t, "done offer shared quota")
	traceCheck(t, r.input.Close())
	traceCheck(t, r.child.Wait())
	r.child = nil
	raw := traceFile(t, filepath.Join(root, "result"))
	calls := auditBatch(t, r, n, traceHash(raw))
	var result proof.RecipeResult
	traceCheck(t, json.Unmarshal(raw, &result))
	return result, calls
}

func shellReplay(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

// Measure offer through start at the external FIFO boundary. This includes
// admission and dispatch, and overlaps the daemon envelope.
func measureAdmission(t *testing.T, r *executionReplay, dir string) {
	t.Helper()
	cmd := exec.CommandContext(
		t.Context(),
		"bash",
		"-c",
		`TIMEFORMAT='%R'; time { printf x; read -r signal; test "$signal" = started; }`,
	)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	input, err := cmd.StdinPipe()
	traceCheck(t, err)
	output, err := cmd.StdoutPipe()
	traceCheck(t, err)
	var elapsed bytes.Buffer
	cmd.Stderr = &elapsed
	traceCheck(t, cmd.Start())
	defer func() {
		traceCheck(t, input.Close())
		traceCheck(t, cmd.Wait())
		replayWrite(t, dir, "admission", elapsed.String())
	}()
	_, err = io.ReadFull(output, make([]byte, 1))
	traceCheck(t, err)
	r.launch(t, "offer shared quota")
	_, err = fmt.Fprintln(input, "started")
	traceCheck(t, err)
}

func auditBatch(t *testing.T, r *executionReplay, n int, resultHash string) int {
	t.Helper()
	event := fmt.Sprintf("{\"Action\":\"pass\",\"Test\":\"Quota\",\"Output\":\"%s\"}\n", resultHash)
	reviews := map[string]string{}
	var source string
	calls := 0
	r.records(t, "proof_records", func(data []byte) {
		rec, err := proof.Decode(data)
		traceCheck(t, err)
		if obs := rec.GetObservation(); obs != nil {
			if source != "" || len(obs.Members) != 1 || len(obs.Members[0].Outputs) != 1 ||
				obs.Members[0].Outputs[0].Sha256 != traceHash([]byte(event)) {
				t.Fatal("unverified batch digest", obs)
			}
			source = rec.Id
		}
		if d := rec.GetDecision(); d.GetApplicability() != nil || d.GetReview() != nil {
			calls++
		}
		if v := rec.GetResult().GetReview(); v != nil {
			if v.Execution.Outcome != traceOK || v.Assertion.Outcome != traceOK ||
				len(v.Assertion.ObservationIds) != 1 {
				t.Fatal(v)
			}
			reviews[v.Receiver.ConsumerId] = v.Assertion.ObservationIds[0]
		}
	})
	if source == "" || reviews["shared"] != source || len(reviews) != n || n == 2 && reviews["peer"] != source ||
		len(r.starts(t)) != 1 || r.count(t, "evidence_runs WHERE state='ended'") != 1 || r.count(t, "grants") != 0 {
		t.Fatal("lost shared observation", reviews)
	}
	t.Logf(
		"scripted capacity=admit requests=%d physical batch starts=1 grants=1 collector decisions=%d run links=%v",
		n,
		calls,
		reviews,
	)
	return calls
}

type reducedCommand struct {
	work        string
	argv, tests []string
}

func reducedPlan(c CutoverCase, packages []string) []reducedCommand {
	test := func(args, tests []string) reducedCommand {
		return reducedCommand{"test", append([]string{"go", "test", "-race", "-count=1", "-v"}, args...), tests}
	}
	lint := reducedCommand{"lint", []string{"golangci-lint", "run", "./..."}, nil}
	switch c.Input.Variant {
	case "merge-compile":
		return []reducedCommand{{"compile", []string{"go", "build", "./subject"}, nil}}
	case "merge-lint":
		lint.argv[2] = "./subject"
		if c.ID == "unique-lint" {
			lint.argv = append(lint.argv[:2], packages...)
			return []reducedCommand{lint, test([]string{"./internal/hostexec"}, []string{"TestHostSeam"})}
		}
		return []reducedCommand{lint}
	case "fleet":
		return []reducedCommand{
			test(
				[]string{"./...", "-run", "^TestFleetR6_ControllerRecovery$"},
				[]string{"TestFleetR6_ControllerRecovery"},
			),
		}
	case "android":
		return []reducedCommand{test([]string{"./quota"}, []string{"TestQuotaSource"})}
	}
	tests := []string{"TestHostSeam"}
	for _, pkg := range c.Input.Scope {
		tests = append(tests, "Test"+strings.ToUpper(pkg[:1])+pkg[1:])
	}
	if c.Input.Pair {
		return []reducedCommand{lint, test([]string{"-covermode=atomic", "-coverpkg=./...", "./..."}, tests)}
	}
	lint.argv = append(lint.argv[:2], packages...)
	plan := []reducedCommand{lint, test([]string{"./internal/hostexec"}, tests[:1])}
	for i, pkg := range c.Input.Scope {
		plan = append(plan, test([]string{"./" + pkg}, tests[i+1:i+2]))
	}
	return plan
}
