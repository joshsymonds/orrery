package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewedrecords"
)

// managedFixture is a fixture scheduled with the given members. Its artifacts directory is a temporary one; a test that
// wants the managed stream runs it with runAux at that directory as the mount, so the real reviewed mount is never named.
func managedFixture(t *testing.T, members ...string) *fixture {
	t.Helper()
	f := newFixture(t)
	for _, m := range members {
		f.Expected = append(f.Expected, Expected{Member: m, Witness: m, Obligation: m})
	}
	return f
}

// runAux runs one recipe through the auxiliary reporter with the fixture's command stub, publishing at mount.
func runAux(t *testing.T, f *fixture, mount, id string) (Result, error) {
	t.Helper()
	return auxiliaryAt(f.Context(), f.Request, proof.Recipe{ID: id}, f.exec, mount)
}

// storiesResponder writes the two story catalogs web-stories publishes, so that step is observed.
func storiesResponder(f *fixture) func(Command) error {
	return func(cmd Command) error {
		if slices.Equal(cmd.Argv, []string{"scripts/gen-stories.sh"}) {
			f.write("web/src/catalog/registry.gen.ts", "export const registry = {};\n")
			f.write("web/src/catalog/components.gen.ts", "export const components = {};\n")
		}
		return nil
	}
}

// androidResponder writes the Java and Kotlin bindings android-generate publishes, so that step is observed.
func androidResponder(f *fixture) func(Command) error {
	return func(cmd Command) error {
		if slices.Contains(cmd.Argv, "--template") {
			dir := androidJava + "/io/github/joshsymonds/orrery/gen/"
			f.write(dir+"Api.java", "class Api {}\n")
			f.write(dir+"Api.kt", "class Api\n")
		}
		return nil
	}
}

type streamRecord struct {
	name    string
	payload []byte
}

// readStream returns the records of the one reviewed records file under dir, in stream order.
func readStream(t *testing.T, dir string) []streamRecord {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, reviewedrecords.Name))
	if err != nil {
		t.Fatalf("reviewed records: %v", err)
	}
	var got []streamRecord
	err = reviewedrecords.Walk(data, func(name string, payload []byte) error {
		got = append(got, streamRecord{name: name, payload: bytes.Clone(payload)})
		return nil
	})
	if err != nil {
		t.Fatalf("reviewed records malformed: %v", err)
	}
	return got
}

// requireOnlyStream requires dir to hold the reviewed records file and nothing else.
func requireOnlyStream(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, []string{reviewedrecords.Name}) {
		t.Fatalf("members directory holds %v, want only %s", names, reviewedrecords.Name)
	}
}

// requireStream requires the stream to carry exactly outputs, in publication order. Each record keeps the serial name the
// observation references, and its bytes match the size and digest the observation records.
func requireStream(t *testing.T, dir string, outputs []*v1.ProofRecord_Output) {
	t.Helper()
	records := readStream(t, dir)
	if len(records) != len(outputs) {
		t.Fatalf("stream holds %d records, observation references %d outputs", len(records), len(outputs))
	}
	for i, out := range outputs {
		rec := records[i]
		if want := fmt.Sprintf("%06d-%s", i+1, out.Kind); out.Name != want || rec.name != out.Name {
			t.Fatalf("output %d is %q and record %q, want serial %q", i, out.Name, rec.name, want)
		}
		if out.GetSize() != int64(len(rec.payload)) || out.Sha256 != fmt.Sprintf("%x", sha256.Sum256(rec.payload)) {
			t.Fatalf("record %q does not match its recorded size and digest", rec.name)
		}
	}
}

// requireMemberOutputs requires every output a member references to be a stream output of the observation, or one of
// the inherited outputs the test names. A member keeps its prerequisites' references exactly.
func requireMemberOutputs(t *testing.T, obs *v1.ProofRecord_Observation, inherited []*v1.ProofRecord_Output) {
	t.Helper()
	for _, member := range obs.Members {
		for _, ref := range member.Outputs {
			if slices.Contains(obs.Outputs, ref) || slices.Contains(inherited, ref) {
				continue
			}
			t.Fatalf("member %s references %q, which is neither a stream output nor inherited", member.Name, ref.Name)
		}
	}
}

// requireStreamMode requires the stream to be private to the reporter.
func requireStreamMode(t *testing.T, dir string) {
	t.Helper()
	info, err := os.Stat(filepath.Join(dir, reviewedrecords.Name))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != privateFile {
		t.Fatalf("stream mode %v, want %v", info.Mode().Perm(), os.FileMode(privateFile))
	}
}

// TestManagedModeNeedsTheExactMountAndAnExplicitRecipe checks that the mode is chosen only from the exact managed mount
// and the five explicit variable recipes. Near misses of either keep the local layout.
func TestManagedModeNeedsTheExactMountAndAnExplicitRecipe(t *testing.T) {
	if reportsMembers != "/reports/members" {
		t.Fatalf("managed mount %q, want the sandbox members directory", reportsMembers)
	}
	const mount = "/managed/mount"
	mounted := Request{Artifacts: mount}
	for _, id := range []string{"proto", "generated", "web", "android", "claims"} {
		if !managedMode(mounted, proof.Recipe{ID: id}, mount) {
			t.Fatalf("%s at the managed mount is not managed", id)
		}
	}
	for _, id := range []string{
		"cleanup", "alerts", "scripts", "changed-scripts", "repository",
		"go-whole", "go-selected", "go-scans", "variable-unknown", "proto-lint", "Proto", "claim",
	} {
		if managedMode(mounted, proof.Recipe{ID: id}, mount) {
			t.Fatalf("%s is managed without being an explicit variable recipe", id)
		}
	}
	for _, artifacts := range []string{"/managed/mount/", "/managed/mount/sub", "/managed", "/managed/mountx", "/elsewhere"} {
		if managedMode(Request{Artifacts: artifacts}, proof.Recipe{ID: "proto"}, mount) {
			t.Fatalf("artifacts %q is managed; only the exact mount is", artifacts)
		}
	}
}

// TestManagedPublishNamesItsFailure checks that a failed publish names what failed: the reviewed records stream for a
// managed batch, and the output's serial name for a local one.
func TestManagedPublishNamesItsFailure(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	file, err := openRecords(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	managed := &batch{records: file}
	err = managed.publish("000001-proto", []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "reviewed records") {
		t.Fatalf("managed publish error %v, want one naming the reviewed records", err)
	}
	local := &batch{artifacts: root}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	err = local.publish("000002-stdout", []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "000002-stdout") {
		t.Fatalf("local publish error %v, want one naming the output", err)
	}
}

// TestManagedVariableRecipesPublishOneStream runs each explicit variable recipe through the synthetic reporter at the
// managed mount. Every output must sit in the one private reviewed records file, in serial order, with nothing else in
// the members directory.
func TestManagedVariableRecipesPublishOneStream(t *testing.T) {
	cases := []struct {
		id      string
		member  string
		respond func(*fixture) func(Command) error
	}{
		{id: "proto", member: "proto-lint"},
		{id: "generated", member: "sqlc-diff"},
		{id: "web", member: "web-stories", respond: storiesResponder},
		{id: "android", member: "android-untracked", respond: androidResponder},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			f := managedFixture(t, tc.member)
			if tc.respond != nil {
				f.respond = tc.respond(f)
			}
			result, err := runAux(t, f, f.Artifacts, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			obs := result.Observation
			if len(obs.Members) != 1 || obs.Members[0].State != observed {
				t.Fatalf("member states %v, want one observed member", obs.Members)
			}
			if len(obs.Outputs) == 0 {
				t.Fatal("variable recipe published no outputs")
			}
			requireOnlyStream(t, f.Artifacts)
			requireStreamMode(t, f.Artifacts)
			requireStream(t, f.Artifacts, obs.Outputs)
			requireMemberOutputs(t, obs, nil)
		})
	}
}

// TestManagedPartialRunKeepsEveryRecordItWrote runs a web batch where the typecheck command fails after the story
// catalogs were published. The failure is recorded and the stream keeps every record written before and after it.
func TestManagedPartialRunKeepsEveryRecordItWrote(t *testing.T) {
	f := managedFixture(t, "web-stories", "web-typecheck")
	stories := storiesResponder(f)
	f.respond = func(cmd Command) error {
		if cmd.Argv[0] == "tsc" {
			return recipeExitError(3)
		}
		return stories(cmd)
	}
	result, err := runAux(t, f, f.Artifacts, "web")
	if err != nil {
		t.Fatalf("a failed command is a recorded result, not an error: %v", err)
	}
	obs := result.Observation
	if obs.GetExitCode() != 3 || len(obs.Members) != 2 {
		t.Fatalf("exit %d with %d members, want exit 3 with two members", obs.GetExitCode(), len(obs.Members))
	}
	if obs.Members[0].State != observed || obs.Members[1].State != failed {
		t.Fatalf("member states %v %v, want observed then failed", obs.Members[0].State, obs.Members[1].State)
	}
	requireOnlyStream(t, f.Artifacts)
	requireStream(t, f.Artifacts, obs.Outputs)
	requireMemberOutputs(t, obs, nil)
}

// TestManagedMixedGeneratedCountsStayOneStream runs the generated recipe with Go outputs of one count and web outputs of
// another. The stream holds every generated file and its path record in one serial order, and the member that depends
// on an earlier step keeps that step's references.
func TestManagedMixedGeneratedCountsStayOneStream(t *testing.T) {
	f := managedFixture(t, "go-generate", "web-generate", "go-diff")
	f.respond = func(cmd Command) error {
		if slices.Contains(cmd.Argv, "--template") {
			f.write("web/src/gen/a.ts", "a\n")
			f.write("web/src/gen/b.ts", "b\n")
			return nil
		}
		if slices.Contains(cmd.Argv, "generate") {
			f.write("internal/gen/a.pb.go", "package gen\n")
			f.write("internal/gen/b.pb.go", "package gen\n")
			f.write("internal/gen/c.pb.go", "package gen\n")
			f.write("internal/gen/a.connect.go", "package gen\n")
		}
		return nil
	}
	result, err := runAux(t, f, f.Artifacts, "generated")
	if err != nil {
		t.Fatal(err)
	}
	obs := result.Observation
	counts := map[string]int{}
	for _, out := range obs.Outputs {
		counts[out.Kind]++
	}
	if counts["generated"] != 6 || counts["path"] != 6 {
		t.Fatalf(
			"generated and path records %d and %d, want 6 and 6 for 4 Go and 2 web files",
			counts["generated"],
			counts["path"],
		)
	}
	requireOnlyStream(t, f.Artifacts)
	requireStream(t, f.Artifacts, obs.Outputs)
	requireMemberOutputs(t, obs, nil)
}

// TestManagedRefusesAnExistingRecordsFile checks that the stream is exclusive. An existing file, or a symbolic link to
// one, is refused before any command runs, and it is left exactly as it was.
func TestManagedRefusesAnExistingRecordsFile(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		f := managedFixture(t, "proto-lint")
		existing := filepath.Join(f.Artifacts, reviewedrecords.Name)
		if err := os.WriteFile(existing, []byte("kept"), privateFile); err != nil {
			t.Fatal(err)
		}
		if _, err := runAux(t, f, f.Artifacts, "proto"); err == nil {
			t.Fatal("existing reviewed records file accepted")
		}
		if data, err := os.ReadFile(existing); err != nil || string(data) != "kept" {
			t.Fatalf("existing file changed to %q: %v", data, err)
		}
		if len(f.calls) != 0 {
			t.Fatalf("ran %d commands beside an existing stream", len(f.calls))
		}
	})
	t.Run("symlink", func(t *testing.T) {
		f := managedFixture(t, "proto-lint")
		target := filepath.Join(t.TempDir(), "outside")
		if err := os.WriteFile(target, []byte("outside"), privateFile); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(f.Artifacts, reviewedrecords.Name)); err != nil {
			t.Fatal(err)
		}
		if _, err := runAux(t, f, f.Artifacts, "proto"); err == nil {
			t.Fatal("symbolic link to the stream accepted")
		}
		if data, err := os.ReadFile(target); err != nil || string(data) != "outside" {
			t.Fatalf("link target changed to %q: %v", data, err)
		}
	})
}

// TestManagedEmptyRunPublishesAnEmptyStream checks that an empty stream is valid: the file exists, is empty and holds
// nothing else.
func TestManagedEmptyRunPublishesAnEmptyStream(t *testing.T) {
	f := managedFixture(t)
	result, err := runAux(t, f, f.Artifacts, "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Observation.Outputs) != 0 {
		t.Fatalf("empty run published %d outputs", len(result.Observation.Outputs))
	}
	info, err := os.Stat(filepath.Join(f.Artifacts, reviewedrecords.Name))
	if err != nil || info.Size() != 0 {
		t.Fatalf("empty stream %v, %v", info, err)
	}
	requireOnlyStream(t, f.Artifacts)
}

// breakingResponder answers the git queries of proto-breaking with one merged tag, and fails tar when tarFails is set.
// It records each archive path, so a test can check where the scratch tree was made.
func breakingResponder(archives *[]string, tarFails bool) func(Command) error {
	return func(cmd Command) error {
		switch {
		case slices.Equal(cmd.Argv, []string{"git", "rev-parse", "HEAD"}):
			fmt.Fprintln(cmd.Stdout, "head")
		case slices.Equal(cmd.Argv, []string{"git", "tag", "--list", "--merged", "HEAD", "--sort=-v:refname"}):
			fmt.Fprintln(cmd.Stdout, "v1")
		case slices.Equal(cmd.Argv[:2], []string{"git", "rev-list"}):
			fmt.Fprintln(cmd.Stdout, "old")
		case slices.Equal(cmd.Argv[:2], []string{"git", "archive"}):
			for _, arg := range cmd.Argv {
				if out, ok := strings.CutPrefix(arg, "--output="); ok {
					*archives = append(*archives, out)
				}
			}
		case cmd.Argv[0] == "tar" && tarFails:
			return recipeExitError(2)
		}
		return nil
	}
}

// TestManagedBreakingScratchStaysOutsideMembersAndIsRemoved checks that the proto-breaking scratch tree is never made in
// the members directory, and is removed whether or not the comparison succeeds.
func TestManagedBreakingScratchStaysOutsideMembersAndIsRemoved(t *testing.T) {
	for _, tarFails := range []bool{false, true} {
		t.Run(fmt.Sprintf("tar-fails=%t", tarFails), func(t *testing.T) {
			scratch := t.TempDir()
			t.Setenv("TMPDIR", scratch)
			f := managedFixture(t, "proto-breaking")
			var archives []string
			f.respond = breakingResponder(&archives, tarFails)
			result, err := runAux(t, f, f.Artifacts, "proto")
			if err != nil {
				t.Fatal(err)
			}
			if len(archives) != 1 {
				t.Fatalf("archive made %d times, want once", len(archives))
			}
			if !strings.HasPrefix(archives[0], scratch+string(filepath.Separator)) {
				t.Fatalf("scratch archive %q is not under the scratch directory %q", archives[0], scratch)
			}
			requireOnlyStream(t, f.Artifacts)
			requireStream(t, f.Artifacts, result.Observation.Outputs)
			if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 0 {
				t.Fatalf("scratch directory keeps %v, %v after the batch", entries, err)
			}
		})
	}
}

// TestManagedClaimsKeepInheritedEvidenceReferences runs the claims recipe with one evidence-only claim, whose evidence
// was made by an earlier attempt, and one claim that runs a command. The inherited reference stays exactly as given and
// is not copied into the stream; the new records of this run do go into the stream.
func TestManagedClaimsKeepInheritedEvidenceReferences(t *testing.T) {
	f := newFixture(t)
	prior := []byte("prior proof")
	size := int64(len(prior))
	inherited := &v1.ProofRecord_Output{
		Run:       "earlier",
		Name:      "000007-stdout",
		Kind:      "stdout",
		MediaType: "application/octet-stream",
		Size:      &size,
		Sha256:    fmt.Sprintf("%x", sha256.Sum256(prior)),
		Integrity: observed,
	}
	agreement := &v1.ProofRecord_Agreement{Contract: "contract", Version: 1, Plan: 1}
	f.Claims = []Claim{
		{
			Agreement:   agreement,
			Requirement: "R1",
			Phase:       "green",
			Evidence:    []*v1.ProofRecord_Output{inherited},
			Witnesses:   []string{"000007-stdout"},
		},
		{
			Agreement:   agreement,
			Requirement: "R2",
			Phase:       "green",
			Argv:        []string{"go", "test", "./..."},
			Witnesses:   []string{"TestX"},
		},
	}
	f.respond = func(cmd Command) error {
		if cmd.Argv[0] == "go" {
			fmt.Fprintln(cmd.Stdout, "--- PASS: TestX (0.00s)")
		}
		return nil
	}
	result, err := runAux(t, f, f.Artifacts, "claims")
	if err != nil {
		t.Fatal(err)
	}
	obs := result.Observation
	if len(obs.Members) != 2 || obs.Members[0].State != observed || obs.Members[1].State != observed {
		t.Fatalf("claim members %v, want two observed", obs.Members)
	}
	var kept *v1.ProofRecord_Output
	for _, out := range obs.Members[0].Outputs {
		if out.Name == inherited.Name {
			kept = out
		}
	}
	if kept != inherited || kept.Sha256 != inherited.Sha256 || kept.GetSize() != size || kept.Run != "earlier" {
		t.Fatalf("inherited evidence became %v, want the original reference", kept)
	}
	requireOnlyStream(t, f.Artifacts)
	requireStream(t, f.Artifacts, obs.Outputs)
	requireMemberOutputs(t, obs, []*v1.ProofRecord_Output{inherited})
	for _, rec := range readStream(t, f.Artifacts) {
		if rec.name == inherited.Name {
			t.Fatalf("inherited evidence %q was copied into the stream", rec.name)
		}
	}
}

// TestLocalRunKeepsOneFilePerOutput checks the legacy layout. A batch whose artifacts are not the managed mount writes
// each output as its own file, creates no stream, and leaves no breaking scratch behind.
func TestLocalRunKeepsOneFilePerOutput(t *testing.T) {
	f := newFixture(t)
	var archives []string
	f.respond = breakingResponder(&archives, false)
	for _, name := range []string{"proto-lint", "proto-breaking"} {
		f.Expected = append(f.Expected, Expected{Member: name, Witness: name, Obligation: name})
	}
	result, err := runAux(t, f, "/elsewhere/members", "proto")
	if err != nil {
		t.Fatal(err)
	}
	obs := result.Observation
	if len(obs.Outputs) == 0 {
		t.Fatal("local run published no outputs")
	}
	names := map[string]bool{}
	for _, out := range obs.Outputs {
		f.read(out)
		names[out.Name] = true
	}
	entries, err := os.ReadDir(f.Artifacts)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !names[entry.Name()] {
			t.Fatalf("local artifacts hold %q, which no output references", entry.Name())
		}
	}
	if len(archives) != 1 || !strings.HasPrefix(archives[0], f.Artifacts+string(filepath.Separator)) {
		t.Fatalf("local scratch archives %v, want one under the artifacts directory as before", archives)
	}
}

// TestManagedMountLeavesOtherRecipesLocal checks that a recipe outside the explicit list keeps the local layout even at
// the managed mount.
func TestManagedMountLeavesOtherRecipesLocal(t *testing.T) {
	f := managedFixture(t, "reap-test-tmux")
	result, err := runAux(t, f, f.Artifacts, "cleanup")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.Artifacts, reviewedrecords.Name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("non-variable recipe created a stream: %v", err)
	}
	for _, out := range result.Observation.Outputs {
		f.read(out)
	}
}

// TestManagedStreamIsKeptOnSuccessAndRemovedOnFailure checks that a stream is removed when its batch failed, so a
// malformed stream is never left in the members directory, and kept when the batch succeeded.
func TestManagedStreamIsKeptOnSuccessAndRemovedOnFailure(t *testing.T) {
	for _, batchFailed := range []bool{false, true} {
		t.Run(fmt.Sprintf("failed=%t", batchFailed), func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			file, err := openRecords(root)
			if err != nil {
				t.Fatal(err)
			}
			runner := &batch{records: file}
			if batchFailed {
				runner.err = errors.New("write failed")
			}
			if err := runner.closeRecords(root); err != nil {
				t.Fatalf("close: %v", err)
			}
			_, statErr := os.Stat(filepath.Join(dir, reviewedrecords.Name))
			if exists := statErr == nil; exists == batchFailed {
				t.Fatalf("stream exists=%t after batch failed=%t", exists, batchFailed)
			}
		})
	}
}
