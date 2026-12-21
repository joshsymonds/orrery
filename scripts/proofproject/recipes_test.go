package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type recipeExitError int

func (e recipeExitError) Error() string { return fmt.Sprintf("exit %d", e) }
func (e recipeExitError) ExitCode() int { return int(e) }

type fixture struct {
	*testing.T
	Request
	calls   []string
	respond func(Command) error
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return &fixture{
		T: t,
		Request: Request{
			Root:      t.TempDir(),
			Artifacts: t.TempDir(),
			Base:      "base",
			Phase:     "check-changed",
			AttemptID: "attempt",
			Manifest:  &v1.ProofRecord_Manifest{Digest: "manifest"},
		},
	}
}

func (f *fixture) write(path, data string) {
	f.Helper()
	path = filepath.Join(f.Root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), privateFile); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) exec(_ context.Context, cmd Command) error {
	f.calls = append(f.calls, strings.Join(cmd.Argv, " "))
	if f.respond != nil {
		return f.respond(cmd)
	}
	return nil
}

func (f *fixture) run(recipe string, names ...string) *v1.ProofRecord_Observation {
	f.Helper()
	for _, name := range names {
		f.Expected = append(f.Expected, Expected{Member: name, Witness: name, Obligation: name})
	}
	result, err := auxiliary(f.Context(), f.Request, proof.Recipe{ID: recipe}, f.exec)
	if err != nil {
		f.Fatal(err)
	}
	return result.Observation
}

func (f *fixture) read(out *v1.ProofRecord_Output) []byte {
	f.Helper()
	data, err := os.ReadFile(filepath.Join(f.Artifacts, out.Name))
	if err != nil || out.Run != f.AttemptID || out.GetSize() != int64(len(data)) ||
		out.Sha256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		f.Fatalf("artifact %v: %v", out, err)
	}
	return data
}

func emit(cmd Command, data string) error {
	_, err := io.WriteString(cmd.Stdout, data)
	return err
}

func TestCoverageRecipes(t *testing.T) {
	t.Run("independent_invocation", func(t *testing.T) {
		checkHelpers(t)
		f := newFixture(t)
		f.respond = func(cmd Command) error {
			switch strings.Join(cmd.Argv, " ") {
			case "git rev-parse HEAD", "git rev-list -n 1 refs/tags/v3":
				return emit(cmd, "abc\n")
			case "git tag --list --merged HEAD --sort=-v:refname":
				return emit(cmd, "v3\nv2\n")
			case "git rev-list -n 1 refs/tags/v2":
				return emit(cmd, "def\n")
			}
			return nil
		}
		obs := f.run("proto", "proto-breaking")
		if obs.Integrity != observed || len(f.calls) != 7 || !strings.Contains(obs.Members[0].Reason, "v2 (def)") ||
			!strings.Contains(f.calls[4], " def proto") ||
			!strings.Contains(f.calls[6], "breaking --against "+f.Artifacts) {
			t.Fatalf("%v %v", obs, f.calls)
		}
	})
	t.Run("generated_schema", func(t *testing.T) {
		f := newFixture(t)
		f.write(schema, "old")
		f.respond = func(cmd Command) error {
			if cmd.Argv[0] == "go" {
				if !slices.Equal(cmd.Env, []string{"ORRERY_WRITE_FRESH_SCHEMA=1"}) {
					t.Fatal(cmd.Env)
				}
				f.write(schema, "new")
				return emit(cmd, "--- PASS: TestStoreFreshSchemaMatchesMigrations (0.00s)")
			}
			if cmd.Argv[0] == "bash" {
				f.write(webGen+"/client.ts", "client")
			}
			if cmd.Argv[1] == "rev-parse" {
				return emit(cmd, "abc")
			}
			if cmd.Argv[1] == "ls-files" {
				return emit(cmd, "new.ts")
			}
			return nil
		}
		obs := f.run("generated", "schema-diff", fresh, "web-untracked", "web-diff")
		if len(f.calls) != 7 || f.calls[2] != "git diff --exit-code -- "+schema ||
			f.calls[6] != "git diff --exit-code HEAD -- "+webGen ||
			obs.Members[2].State != failed ||
			obs.Members[3].State != observed ||
			string(f.read(obs.Members[1].Outputs[3])) != "new" {
			t.Fatalf("%v %v", obs, f.calls)
		}
	})
	t.Run("web_android", testWebAndroid)
	t.Run("script_failure", func(t *testing.T) {
		f := newFixture(t)
		f.respond = func(cmd Command) error {
			if cmd.Argv[0] == "bash" {
				return recipeExitError(9)
			}
			return nil
		}
		obs := f.run("changed-scripts", "check-changed-test", "lint-moved-checkout-test")
		if !slices.Equal(
			f.calls,
			[]string{"bash scripts/check-changed-test.sh", "scripts/lint-moved-checkout-test.sh"},
		) ||
			obs.GetExitCode() != 9 ||
			obs.Members[0].State != failed ||
			obs.Members[1].State != observed {
			t.Fatal(obs, f.calls)
		}
		var call invocation
		if err := json.Unmarshal(
			f.read(obs.Outputs[2]),
			&call,
		); err != nil || call.Exit == nil || *call.Exit != 9 ||
			call.Argv[0] != "bash" {
			t.Fatal(call, err)
		}
	})
	t.Run("mixed_members", func(t *testing.T) {
		f := newFixture(t)
		f.respond = func(cmd Command) error {
			if cmd.Argv[0] == "scripts/check-nix-pin.sh" {
				return context.Canceled
			}
			return emit(cmd, "ok")
		}
		obs := f.run("repository", "pin-check", "doc-cites")
		if obs.Integrity != v1.ProofRecord_OUTCOME_MIXED || obs.ExitCode != nil ||
			obs.Members[0].State != unavailableState ||
			string(f.read(obs.Members[1].Outputs[0])) != "ok" {
			t.Fatal(obs)
		}
	})
	t.Run("accepted_claims", testClaims)
	t.Run("absent_witness", func(t *testing.T) {
		jvm := newFixture(t)
		jvm.Expected = []Expected{
			{Member: "android-jvm-test", Witness: "android-jvm-test", Tests: []string{"requiredCase"}},
		}
		jvm.respond = func(Command) error {
			jvm.write(
				"android/app/build/test-results/debug/test.xml",
				`<testsuite><testcase name="other"/></testsuite>`,
			)
			return nil
		}
		result := jvm.run(androidName)
		if result.ExitCode == nil || result.GetExitCode() != 0 || result.Integrity != missing ||
			!strings.Contains(result.Members[0].Reason, "requiredCase") {
			t.Fatal(result)
		}

		f := newFixture(t)
		f.write(webGen+"/old.ts", "stale")
		f.write(schema, "stale")
		f.respond = func(cmd Command) error { return emit(cmd, "--- SKIP: TestStoreFreshSchemaMatchesMigrations (0.00s)") }
		obs := f.run("generated", webGenerate, "web-diff", fresh)
		if obs.Members[0].State != missing || obs.Members[1].State != skipped || obs.Members[2].State != skipped ||
			len(f.calls) != 2 {
			t.Fatal(obs, f.calls)
		}
	})
}

func testWebAndroid(t *testing.T) {
	web := newFixture(t)
	web.write("web/src/a.test.ts", "test")
	web.respond = func(cmd Command) error {
		switch cmd.Argv[0] {
		case "scripts/gen-stories.sh":
			web.write("web/src/catalog/registry.gen.ts", "registry")
			web.write("web/src/catalog/components.gen.ts", "components")
		case "esbuild":
			web.write("web/build/a.test.mjs", "bundle")
		case "node":
			return emit(cmd, "ok 1 - case # SKIP\n# pass 0")
		}
		return nil
	}
	obs := web.run("web", "web-tests", typecheck, "web-page")
	if obs.Members[0].State != skipped || obs.Members[1].State != observed || obs.Members[2].State != missing ||
		!strings.HasSuffix(web.calls[2], "web/build/a.test.mjs") {
		t.Fatal(obs, web.calls)
	}
	android := newFixture(t)
	android.respond = func(cmd Command) error {
		switch cmd.Argv[len(cmd.Argv)-1] {
		case "assembleDebug":
			android.write("android/app/build/outputs/apk/debug/app.apk", "apk")
		case "test":
			android.write(
				"android/app/build/test-results/debug/test.xml",
				`<testsuite><testcase name="example"/></testsuite>`,
			)
		}
		return nil
	}
	obs = android.run(androidName, "assembleDebug", lintTask, "android-jvm-test")
	if obs.Members[0].State != observed || obs.Members[1].State != missing || obs.Members[2].State != observed ||
		!strings.HasSuffix(android.calls[1], "gradle -p android lintDebug") {
		t.Fatal(obs, android.calls)
	}
}

func testClaims(t *testing.T) {
	f := newFixture(t)
	f.Phase = "claim"
	agreement := &v1.ProofRecord_Agreement{Contract: "c", Version: 2, Plan: 3}
	evidence := &v1.ProofRecord_Output{Name: "proof", Run: "original", Sha256: "digest", Integrity: observed}
	f.Claims = []Claim{
		{
			Agreement:   agreement,
			Requirement: "R1",
			Phase:       "task",
			Argv:        []string{"approved", "argument"},
			Witnesses:   []string{"named"},
		},
		{
			Agreement:   agreement,
			Requirement: "R2",
			Phase:       "release",
			Evidence:    []*v1.ProofRecord_Output{evidence},
			Witnesses:   []string{"proof"},
		},
		{Agreement: agreement, Requirement: "R3", Phase: "task", Argv: []string{"gate"}, Witnesses: []string{"absent"}},
	}
	f.respond = func(cmd Command) error { return emit(cmd, "--- PASS: named (0.00s)") }
	obs := f.run("claims", "accepted-claim")
	if !slices.Equal(f.calls, []string{"approved argument", "gate"}) || obs.Members[0].State != observed ||
		obs.Members[1].Outputs[1] != evidence ||
		obs.Members[2].State != missing {
		t.Fatal(obs, f.calls)
	}
	var stored Claim
	if err := json.Unmarshal(
		f.read(obs.Members[1].Outputs[0]),
		&stored,
	); err != nil || stored.Agreement.Plan != 3 || stored.Phase != "release" ||
		stored.Requirement != "R2" {
		t.Fatal(stored, err)
	}
}

func checkHelpers(t *testing.T) {
	t.Helper()
	for _, item := range []struct{ recipe, member, argv string }{
		{"cleanup", "reap-test-tmux", "go run ./internal/tmuxtest/cmd/tmuxreap"},
		{"cleanup", "reap-test-holders", "go run ./internal/holdertest/cmd/holderreap"},
		{"alerts", "alert-check", "promtool test rules observability/orrery-rules.test.yml"},
		{"generated", "sqlc-diff", "sqlc diff"},
		{"scripts", "gate-remote-test", "scripts/gate-remote-test.sh"},
		{"scripts", "lint-test", "scripts/lint-test.sh"},
		{"scripts", "role-parity-test", "scripts/role-parity-test.sh"},
		{"scripts", "postgres-test", "python3 -B -m unittest discover -s internal/store/postgres -p *_test.py"},
		{"scripts", "box-cache-test", "scripts/box-cache-test.sh"},
		{"scripts", "lint-cache-test", "scripts/lint-cache-test.sh"},
		{"scripts", "test-deadline-test", "scripts/test-deadline-test.sh"},
		{"scripts", "test-budget-test", "scripts/test-budget-test.sh"},
		{"scripts", "gate-tail-test", "scripts/verify/gate-tail-test.sh"},
	} {
		f := newFixture(t)
		obs := f.run(item.recipe, item.member)
		if !slices.Equal(f.calls, []string{item.argv}) || obs.Integrity != observed ||
			obs.Members[0].Witness != item.member {
			t.Fatal(item, obs, f.calls)
		}
	}
}

func TestNamedClaimFiles(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.Phase = "claim"
	c := Claim{
		Agreement:   &v1.ProofRecord_Agreement{Contract: "c", Version: 1, Plan: 1},
		Requirement: "R1",
		Argv:        []string{"./draw"},
		Artifacts:   []string{"frames/card.txt"},
	}
	f.Claims = []Claim{c, c, c}
	f.respond = func(cmd Command) error {
		if len(cmd.Env) != 1 || !strings.HasPrefix(cmd.Env[0], "ORRERY_ARTIFACTS=") {
			t.Fatalf("missing isolated outputs %q", cmd.Env)
		}
		root := strings.TrimPrefix(cmd.Env[0], "ORRERY_ARTIFACTS=")
		if err := os.Mkdir(filepath.Join(root, "frames"), 0700); err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(root, "frames", "card.txt")
		switch len(f.calls) {
		case 1:
			return os.WriteFile(name, []byte("measured"), 0600)
		case 2:
			return os.Symlink(filepath.Join(f.Artifacts, "claims/0/frames/card.txt"), name)
		}
		return nil
	}
	obs := f.run("claims", "accepted-claim")
	if obs.Members[0].State != observed || obs.Members[1].State != missing || obs.Members[2].State != missing ||
		len(obs.Coverage.Gaps) != 2 {
		t.Fatal(obs)
	}
	for _, out := range obs.Members[0].Outputs {
		if out.Kind == "artifact" && out.Name == "claims/0/frames/card.txt" && string(f.read(out)) == "measured" {
			return
		}
	}
	t.Fatal("missing claim bytes", obs)
}

func TestAndroidFailedWitnessSurvivesLargeLog(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const witness = "HostsDroidOfflineRowsTest > offlineRow FAILED"
	const location = "java.lang.AssertionError at HostsDroidOfflineRowsTest.kt:291"
	log := witness + "\n    " + location + "\n" + strings.Repeat("OtherTest > another PASSED\n", 12000)
	f.respond = func(cmd Command) error {
		if err := emit(cmd, log); err != nil {
			return err
		}
		return recipeExitError(1)
	}
	obs := f.run(androidName, "android-jvm-test")
	m := obs.Members[0]
	if len(f.calls) != 1 || m.State != failed || obs.GetExitCode() != 1 || !strings.Contains(m.Reason, witness) ||
		!strings.Contains(m.Reason, "HostsDroidOfflineRowsTest.kt:291") ||
		strings.Contains(m.Reason, "PASSED") ||
		!strings.Contains(string(f.read(m.Outputs[0])), log) {
		t.Fatalf("failed test missing from summary or log: %s", m.Reason)
	}
}
