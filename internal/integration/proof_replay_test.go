//go:build proofreplay

package integration_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestProofReplay(t *testing.T) {
	build := buildCutover(t)
	cases := replayManifest(t)
	sources := make([]string, 0, len(cases))
	for _, c := range cases {
		sources = append(sources, c.Input.Source)
	}
	if len(cases) != 23 ||
		strings.Join(sources[1:7], " ") != "16976/16989 17009/17030 17134 17158 17186/17197 17211/17220" {
		t.Fatal(sources)
	}
	t.Logf(
		"baseline %s pinned Go reduction vs assembled %s. Synthetic mutations and scripted model/capacity. External process times only.",
		readCoverageInventory(t).Revision,
		replayGit(t, ".", "rev-parse", "HEAD"),
	)
	for _, id := range []string{"integration", "main-advance", "dependency"} {
		input := ReplayInput{ID: id, Source: "synthetic " + id, Scope: []string{"core", "agent"}}
		core := "TestCore"
		if id == "dependency" {
			core = "!TestCore"
		}
		cases = append(
			cases,
			CutoverCase{
				ID:                id,
				Input:             input,
				Obligations:       []string{"lint", "TestCore", "TestHostSeam", "TestAgent"},
				ExpectedWitnesses: []string{"lint", core, "TestHostSeam", "TestAgent"},
			},
		)
	}
	var combined replayTable
	for _, mode := range []string{"cold", "warm"} {
		t.Run(mode, func(t *testing.T) {
			old, next := newReplaySide(t), newReplaySide(t)
			if mode == "warm" {
				for _, side := range []*ReplaySide{old, next} {
					traceCheck(t, side.Warm(t.Context(), prepareReplay(t, cases[0])))
				}
			}
			var totals replayTable
			var history coreHistory
			for _, input := range cases {
				t.Run(input.ID, func(t *testing.T) {
					a, b := matchedTree(t, input, build.pin), matchedTree(t, input, build.pin)
					if a.Base != b.Base || a.Candidate != b.Candidate ||
						freezeReplay(a.Delivery) != freezeReplay(b.Delivery) ||
						a.Repository == b.Repository {
						t.Fatal("unmatched cases")
					}
					t.Logf(
						"%s %s %s scope=%v candidate=%s delivery=%v",
						mode,
						a.ID,
						a.Input.Source,
						a.Input.Scope,
						a.Candidate,
						a.Delivery,
					)
					oracle := newReplayOracle(a)
					start := len(old.Journal)
					baseline, err := old.RunBaseline(t.Context(), a)
					traceCheck(t, err)
					before := reduceBatch(t, oracle, a, baseline, old.Journal[start:])
					start = len(next.Journal)
					candidate, calls, retained, queue := runBatch(t, next, build, b, &history)
					var after CutoverReduction
					if retained {
						after = compareRetained(t, a, before, candidate, next.Journal[start:], history.link)
					} else {
						after = reduceBatch(t, oracle, a, candidate, next.Journal[start:])
						traceCheck(t, oracle.Compare(a, before, after))
						if a.Input.Pair {
							if after.Launches-after.Overhead != 2 || after.DuplicateStarts != 0 {
								t.Fatal("repeated physical work", after)
							}
							t.Log("two eligible requests shared one expensive race/coverage start and one lint start")
						}
					}
					if a.ID == "partial" {
						if len(after.RunLinks["TestCore"]) != 1 ||
							!slices.Equal(after.Regressions, []string{"!TestAgent"}) {
							t.Fatal(after)
						}
						history.link = after.RunLinks["TestCore"][0]
					}
					totals.add(t, input.ID, before, after, calls, queue)
				})
				if t.Failed() {
					t.FailNow()
				}
			}
			totals.finish(t, mode)
			combined.include(totals)
		})
	}
	combined.report(t, "cold + warm TOTAL")
}

func matchedTree(t *testing.T, input CutoverCase, pin *proof.Pin) CutoverCase {
	t.Helper()
	c := prepareReplay(t, input)
	dir := c.Repository
	replayGit(t, dir, "checkout", "-q", "--detach", c.Base)
	replayWrite(t, dir, proof.DeclarationPath, string(pin.Original))
	replayGit(t, dir, "add", ".")
	replayGit(t, dir, "commit", "-qm", "reviewed recipes")
	c.Base = replayGit(t, dir, "rev-parse", "HEAD")
	replayGit(t, dir, "push", "-q", "origin", "HEAD:main")
	if c.ID == "main-advance" || c.ID == "dependency" {
		replayWrite(t, dir, "README", "unrelated movement")
		replayGit(t, dir, "add", ".")
		replayGit(t, dir, "commit", "-qm", "main advances")
		replayGit(t, dir, "push", "-q", "origin", "HEAD:main")
		old := c.Base
		c.Base = replayGit(t, dir, "rev-parse", "origin/main")
		if old == c.Base {
			t.Fatal("main did not move")
		}
		t.Logf("main advanced %s -> %s; recompose before judgment", old, c.Base)
	}
	replayGit(t, dir, "cherry-pick", c.Candidate)
	switch c.ID {
	case "partial", "retry", "integration", "main-advance", "dependency":
		value := "1"
		if c.ID == "dependency" {
			value = "0"
		}
		replayWrite(t, dir, "limit/value.go", "package limit\nconst Value = "+value+"\n")
		replayWrite(
			t,
			dir,
			"core/value.go",
			"package core\nimport \"example.invalid/replay/limit\"\nconst Value = limit.Value\n",
		)
		replayGit(t, dir, "add", ".")
		replayGit(t, dir, "commit", "-qm", "link core dependency")
	}
	c.Candidate = replayGit(t, dir, "rev-parse", "HEAD")
	for i := range c.Delivery {
		c.Delivery[i].Base = c.Base
		c.Delivery[i].Candidate = c.Candidate
	}
	return c
}

func reduceBatch(
	t *testing.T,
	q *replayOracle,
	c CutoverCase,
	o CutoverObservation,
	j []replayAttempt,
) CutoverReduction {
	t.Helper()
	q.Observe(o.Mode, j)
	for _, a := range j {
		if a.Role == "runner" {
			t.Logf(
				"%s run=%s pid=%s command=%s exit=%d observed=%v",
				o.Mode,
				a.RunID,
				a.ProcessID,
				a.Command,
				a.ExitCode,
				replayVerdicts(a),
			)
			if a.ExitCode != 0 {
				t.Logf("failure %s", a.Output)
			}
		}
	}
	result, err := q.Reduce(c, o)
	traceCheck(t, err)
	t.Logf(
		"%s per-obligation pass=%v failed=%v unresolved=%v links=%v",
		o.Mode,
		o.Witnesses,
		o.Findings,
		o.Uncovered,
		result.RunLinks,
	)
	return result
}

const measureReplay = `set -eu
dir=$1
shift
test "$(git rev-parse HEAD)" = "$1"
shift
test -z "$(git status --porcelain)"
printf '%s %s\n' "$$" "$PPID" >> "$dir/pid"
printf '%s\n' "$*" > "$dir/argv"
set +e
TIMEFORMAT='%R %U %S'
{ time env time -q -f "%M" -o "$dir/rss" "$@" > "$dir/log" 2>&1; } 2>"$dir/elapsed"
status=$?
set -e
echo "$status" > "$dir/status"
echo "command exit $status" >> "$dir/log"
cat "$dir/log"
exit "$status"
`

func runBatch(
	t *testing.T,
	side *ReplaySide,
	build cutoverBuild,
	c CutoverCase,
	h *coreHistory,
) (CutoverObservation, int, bool, int64) {
	t.Helper()
	o := CutoverObservation{CaseID: c.ID, Mode: "candidate", Candidate: c.Candidate, Delivery: c.Delivery}
	plan := reducedPlan(c, selectedPackages(t, side, build, c, &o))
	req := discoverBatch(t, side, build, c, &o, plan)
	var retained bool
	var selections int
	switch c.ID {
	case "retry", "integration", "main-advance", "dependency":
		retained, selections = h.selectCore(t, c, req)
		if retained {
			plan = slices.DeleteFunc(
				plan,
				func(p reducedCommand) bool { return slices.Equal(p.tests, []string{"TestCore"}) },
			)
			req = discoverBatch(t, side, build, c, &o, plan)
		}
	}
	dir := req.Artifacts
	result, calls := captureBatch(t, build, side, c, req)
	obs := result.Observation
	if obs.GetAttemptId() != req.AttemptID || obs.ManifestId != req.Manifest.Digest ||
		len(
			obs.Members,
		) != 1 || obs.Members[0].Name != "accepted-claim" || obs.Members[0].Witness != "accepted-claim" ||
		!slices.Equal(obs.GetCoverage().GetMembers(), []string{"accepted-claim"}) ||
		len(obs.Members[0].Outputs) != len(plan)*len(claimOutputs) {
		t.Fatal("batch mismatch", obs)
	}
	var state v1.ProofRecord_Outcome
	var exit int64
	var childWall, childCPU int64
	for i, p := range plan {
		a := readMeasurement(t, filepath.Join(dir, fmt.Sprint(i)), c, p, i)
		childWall += a.WallNanos
		childCPU += a.UserNanos + a.SystemNanos
		side.Journal = append(side.Journal, a)
		o.Processes = append(o.Processes, a.ProcessMeasurement)
		member := measuredClaim(t, req, obs.Members[0], i, a)
		if i == 0 {
			state = member.State
		} else if state != member.State {
			state = v1.ProofRecord_OUTCOME_MIXED
		}
		if exit == 0 {
			exit = a.ExitCode
		}
		calls += reviewBatch(t, c, req, member, a, p, &o)
		if c.ID == "partial" && slices.Equal(p.tests, []string{"TestCore"}) {
			h.save(c, req, a, member)
		}
	}
	if obs.Integrity != state || obs.Members[0].State != state || obs.ExitCode == nil || int64(*obs.ExitCode) != exit {
		t.Fatalf("batch disagrees with measured claims, want %s exit %d: %v", state, exit, obs)
	}
	parent := readTiming(t, dir)
	parent.Candidate, parent.RunID, parent.Role, parent.WorkID, parent.Command = c.Candidate, req.AttemptID, "overhead", "daemon", "orreryd --proof-replay"
	parent.WallNanos = max(0, parent.WallNanos-childWall)
	parent.UserNanos = max(0, parent.UserNanos+parent.SystemNanos-childCPU)
	parent.SystemNanos = 0
	side.Journal = append(side.Journal, replayAttempt{ProcessMeasurement: parent})
	o.Processes = append(o.Processes, parent)
	admission, err := time.ParseDuration(strings.TrimSpace(replayRead(t, filepath.Join(dir, "admission"))) + "s")
	traceCheck(t, err)
	return o, calls + selections, retained, admission.Nanoseconds()
}

// The dispatcher emits one accepted-claim member with a group of artifacts per command.
// Bind each group to its request and independent measurement before judging or retaining it.
var claimOutputs = [...]string{"claim", "stdout", "stderr", "command"}

func measuredClaim(
	t *testing.T,
	req proof.RecipeRequest,
	batch *v1.ProofRecord_Member,
	i int,
	a replayAttempt,
) *v1.ProofRecord_Member {
	t.Helper()
	claim := req.Claims[i]
	outputs := batch.Outputs[i*len(claimOutputs) : (i+1)*len(claimOutputs)]
	for j, out := range outputs {
		if out.Kind != claimOutputs[j] || out.Run != req.AttemptID || out.Integrity != traceOK ||
			!filepath.IsLocal(out.Name) {
			t.Fatalf("claim %d expected %s, got %v", i, claimOutputs[j], out)
		}
		data := traceFile(t, filepath.Join(req.Artifacts, out.Name))
		if traceHash(data) != out.Sha256 || out.Size == nil || int64(len(data)) != *out.Size {
			t.Fatalf("claim %d damaged output %s", i, out.Name)
		}
		switch out.Kind {
		case "claim":
			if string(data) != traceJSON(t, claim) {
				t.Fatalf("claim %d changed: %s", i, data)
			}
		case "command":
			var command struct {
				Argv []string
				Exit *int64 `json:"exitCode"`
			}
			traceCheck(t, json.Unmarshal(data, &command))
			if !slices.Equal(command.Argv, claim.Argv) || command.Exit == nil || *command.Exit != a.ExitCode {
				t.Fatalf("claim %d invocation mismatch: %s", i, data)
			}
		}
	}
	state := traceOK
	if a.ExitCode != 0 {
		state = v1.ProofRecord_OUTCOME_FAILED
	} else if !claim.Structured.SolutionReport(a.Output) {
		state = traceMissing
	}
	return &v1.ProofRecord_Member{Name: batch.Name, Witness: batch.Witness, State: state, Outputs: outputs}
}

func discoverBatch(
	t *testing.T,
	side *ReplaySide,
	build cutoverBuild,
	c CutoverCase,
	o *CutoverObservation,
	plan []reducedCommand,
) proof.RecipeRequest {
	t.Helper()
	dir := t.TempDir()
	const id = "accepted-claim"
	req := proof.RecipeRequest{
		Version:           proof.Version,
		Pin:               *build.pin,
		DeclarationSHA256: build.pin.SHA256,
		Base:              c.Base,
		Candidate:         c.Candidate,
		Root:              c.Repository,
		Artifacts:         dir,
		Phase:             "claim",
		Expected:          []proof.RecipeExpected{{Obligation: id, Member: id, Witness: id}},
	}

	for i, p := range plan {
		d := filepath.Join(dir, fmt.Sprint(i))
		traceCheck(t, os.Mkdir(d, 0700))
		argv := append([]string{"bash", "-c", measureReplay, "measure", d, c.Candidate}, p.argv...)
		req.Claims = append(
			req.Claims,
			proof.RecipeClaim{
				Agreement:   traceAgreement(),
				Requirement: "R8",
				Phase:       "green",
				Conclusion:  p.work,
				Argv:        argv,
				Witnesses:   p.tests,
				Structured:  &proof.ClaimExpectation{Tests: p.tests},
			},
		)
	}
	d := dispatchDiscovery(t, side, build, c, o, req, "claims")
	req.Manifest, req.AttemptID, req.Recheck = d.Manifest, c.ID+"/batch", req.Expected
	return req
}

func selectedPackages(
	t *testing.T,
	side *ReplaySide,
	build cutoverBuild,
	c CutoverCase,
	o *CutoverObservation,
) []string {
	t.Helper()
	if len(c.Input.Scope) == 0 && c.ID != "unique-lint" {
		return nil
	}
	req := proof.RecipeRequest{
		Version:           proof.Version,
		Pin:               *build.pin,
		DeclarationSHA256: build.pin.SHA256,
		Base:              c.Base,
		Candidate:         c.Candidate,
		Root:              c.Repository,
		Artifacts:         t.TempDir(),
		Phase:             "check-changed",
	}
	for _, name := range []string{"selected-lint", "selected-race"} {
		req.Expected = append(req.Expected, proof.RecipeExpected{Member: name, Witness: name, Obligation: name})
	}
	result := dispatchDiscovery(t, side, build, c, o, req, "go-selected")
	packages := result.Expected[0].Packages
	if !slices.Equal(packages, result.Expected[1].Packages) || len(packages) == 0 {
		t.Fatal("asymmetric scope", result.Expected)
	}
	for _, pkg := range c.Input.Scope {
		if !slices.Contains(packages, "./"+pkg) {
			t.Fatal("lost changed package", pkg, packages)
		}
	}
	t.Logf("go-selected measured reverse imports and scope %v", packages)
	return packages
}

func dispatchDiscovery(
	t *testing.T,
	side *ReplaySide,
	build cutoverBuild,
	c CutoverCase,
	o *CutoverObservation,
	req proof.RecipeRequest,
	recipe string,
) proof.RecipeResult {
	t.Helper()
	dir := req.Artifacts
	file := filepath.Join(dir, "discover")
	replayWrite(t, dir, "discover", freezeReplay(req))
	raw, err := side.Launch(
		t.Context(),
		c,
		o,
		fmt.Sprintf("%s/discover/%d", c.ID, len(o.Processes)),
		"selection",
		"overhead",
		"bash",
		"-c",
		`exec env -u ORRERY_BOX_CACHE "$1" discover "$3" < "$2"`,
		"discover",
		build.dispatcher,
		file,
		recipe,
	)
	traceCheck(t, err)
	var d proof.RecipeResult
	if err = json.Unmarshal([]byte(raw), &d); err != nil {
		t.Fatalf("discover %v %s", err, raw)
	}
	traceCheck(t, proof.SealRecipe(d.Manifest))
	if d.Manifest.Tree != replayGit(t, c.Repository, "rev-parse", "HEAD^{tree}") ||
		len(d.Expected) != len(req.Expected) {
		t.Fatal("wrong discovery")
	}
	t.Logf("discovery digest=%s tree=%s risks=%v", d.Manifest.Digest, d.Manifest.Tree, d.Manifest.Coverage.Gaps)
	if len(d.Manifest.Coverage.Gaps) > 0 {
		t.Fatal("incomplete discovery", recipe)
	}
	return d
}

func compareRetained(
	t *testing.T,
	c CutoverCase,
	before CutoverReduction,
	o CutoverObservation,
	j []replayAttempt,
	link string,
) CutoverReduction {
	t.Helper()
	// The process oracle requires the current SHA for every launch. Check the
	// fresh partition there, then join only the already verified source link.
	fresh := c
	core := func(name string) bool { return name == "TestCore" }
	fresh.Obligations = slices.DeleteFunc(slices.Clone(c.Obligations), core)
	fresh.ExpectedWitnesses = slices.DeleteFunc(slices.Clone(c.ExpectedWitnesses), core)
	after := reduceBatch(t, newReplayOracle(fresh), fresh, o, j)
	after.Members = append(after.Members, "TestCore")
	slices.Sort(after.Members)
	if !slices.Equal(before.Members, after.Members) || len(before.MissingMetrics)+len(after.MissingMetrics) != 0 ||
		link == "" ||
		len(after.RunLinks["TestCore"]) != 0 {
		t.Fatal("bad retained coverage", after)
	}
	after.RunLinks["TestCore"] = []string{link}
	t.Logf("combined verified members=%v links=%v (retained cost charged at source)", after.Members, after.RunLinks)
	return after
}

func readTiming(t *testing.T, dir string) ProcessMeasurement {
	t.Helper()
	read := func(name string) string { return strings.TrimSpace(replayRead(t, filepath.Join(dir, name))) }
	m := ProcessMeasurement{Generation: 1}
	fields := strings.Fields(read("pid"))
	if len(fields) != 2 {
		t.Fatal("missing or repeated start", fields)
	}
	m.ProcessID, m.ParentID = fields[0], fields[1]
	times := strings.Fields(read("elapsed"))
	if len(times) != 3 {
		t.Fatal(times)
	}
	for i, p := range []*int64{&m.WallNanos, &m.UserNanos, &m.SystemNanos} {
		duration, err := time.ParseDuration(times[i] + "s")
		traceCheck(t, err)
		*p = duration.Nanoseconds()
	}
	_, err := fmt.Sscan(read("rss"), &m.PeakRSSBytes)
	traceCheck(t, err)
	m.PeakRSSBytes *= 1024
	return m
}

func readMeasurement(t *testing.T, dir string, c CutoverCase, p reducedCommand, i int) replayAttempt {
	t.Helper()
	m := readTiming(t, dir)
	m.Candidate, m.RunID, m.Role, m.WorkID = c.Candidate, fmt.Sprintf("%s/batch/%d", c.ID, i), "runner", p.work
	m.Command = strings.TrimSpace(replayRead(t, filepath.Join(dir, "argv")))
	if m.Command != strings.Join(p.argv, " ") {
		t.Fatal(m.Command)
	}
	_, err := fmt.Sscan(replayRead(t, filepath.Join(dir, "status")), &m.ExitCode)
	traceCheck(t, err)
	return replayAttempt{m, replayRead(t, filepath.Join(dir, "log"))}
}

func meterReplay(t *testing.T, root, dir, binary string) string {
	t.Helper()
	timer, err := exec.LookPath("time")
	traceCheck(t, err)
	replayWrite(t, root, "meter", fmt.Sprintf(`#!/usr/bin/env bash
set -eu
export LC_ALL=C
dir=%s
echo "$$ $PPID" > "$dir/pid"
TIMEFORMAT='%%R %%U %%S'
{ time %s -q -f '%%M' -o "$dir/rss" %s "$@" 2>&3; } 3>&2 2>"$dir/elapsed"
`, shellReplay(dir), shellReplay(timer), shellReplay(binary)))
	path := filepath.Join(root, "meter")
	traceCheck(t, os.Chmod(path, 0700))
	return path
}
