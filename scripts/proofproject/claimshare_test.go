package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func shareable(requirement, task, run string, argv ...string) Claim {
	return Claim{
		Agreement:   &v1.ProofRecord_Agreement{Contract: "c", Version: 1, Plan: 1},
		Requirement: requirement,
		Task:        task,
		Run:         run,
		Phase:       "claim",
		Argv:        argv,
		Witnesses:   []string{"named"},
	}
}

func outputsOf(m *v1.ProofRecord_Member, kind string) []string {
	var names []string
	for _, out := range m.Outputs {
		if out.Kind == kind {
			names = append(names, out.Name)
		}
	}
	return names
}

// Composition asks for one Task receipt under each linked Requirement and again
// as the Requirement's own capture. One process measures all three. Every claim
// keeps its identity, witnesses, verdict and citation of that measurement.
func TestClaimsShareOneProcess(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.Phase = "claim"
	command := []string{"sh", "-c", "echo run >> count; echo '--- PASS: named (0.00s)'"}
	f.Claims = []Claim{
		shareable("R1", "", "", command...),
		shareable("R1", "T1", "receipt", command...),
		shareable("R2", "T1", "receipt", command...),
	}
	f.Claims[2].Witnesses = []string{"absent"}
	f.Expected = []Expected{{Member: "accepted-claim", Witness: "accepted-claim", Obligation: "accepted-claim"}}
	result, err := auxiliary(t.Context(), f.Request, proof.Recipe{ID: "claims"}, local(f.Root))
	if err != nil {
		t.Fatal(err)
	}
	count, err := os.ReadFile(filepath.Join(f.Root, "count"))
	if err != nil || string(count) != "run\n" {
		t.Fatalf("identical claims started %q, want one process: %v", count, err)
	}
	obs := result.Observation
	want := outputsOf(obs.Members[0], "command")
	for i, m := range obs.Members {
		var stored Claim
		if err = json.Unmarshal(f.read(m.Outputs[0]), &stored); err != nil {
			t.Fatal(err)
		}
		if stored.Requirement != f.Claims[i].Requirement || stored.Run != f.Claims[i].Run ||
			len(want) != 1 || !slices.Equal(outputsOf(m, "command"), want) || len(outputsOf(m, "stdout")) != 1 {
			t.Errorf("claim %d kept identity %+v and outputs %v", i, stored, m.Outputs)
		}
	}
	if obs.Members[0].State != observed || obs.Members[1].State != observed || obs.Members[2].State != missing {
		t.Errorf("claims lost their own verdicts: %v", obs.Members)
	}
	var wire bytes.Buffer
	if err = writeResult(&wire, runAction, f.Request, result); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, out := range obs.Members[0].Outputs {
		if names[out.Name] {
			t.Errorf("aggregate cites %s twice", out.Name)
		}
		names[out.Name] = true
	}
	if len(names) != len(obs.Outputs) || len(names) != 6 {
		t.Errorf("aggregate cites %d of %d outputs, want 3 claims and 1 command", len(names), len(obs.Outputs))
	}
}

// A baseline shared by several Requirements names its Task's run instead of one
// of them. Without that run the claim has no owner.
func TestClaimNamesTaskRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.Claims = []Claim{shareable("", "T1", "red", "check")}
	f.respond = func(cmd Command) error { return emit(cmd, "--- PASS: named (0.00s)") }
	obs := f.run("claims", "accepted-claim")
	if len(f.calls) != 1 || obs.Integrity != observed || len(obs.Members) != 1 || obs.Members[0].State != observed {
		t.Errorf("Task run was not measured: %v after %q", obs, f.calls)
	}
	for _, claim := range []Claim{shareable("", "T1", "", "check"), shareable("", "", "red", "check")} {
		if err := validateClaimIdentity(claim); err == nil {
			t.Errorf("accepted a claim without a Requirement or a Task run: %+v", claim)
		}
	}
}

// A failed or unstarted command is one measurement too. Running it again for
// the next claim would be a hidden retry.
func TestClaimsShareFailure(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		state    v1.ProofRecord_Outcome
		response error
	}{
		{failed, recipeExitError(1)},
		{unavailableState, os.ErrNotExist},
	} {
		state, response := c.state, c.response
		f := newFixture(t)
		f.Claims = []Claim{shareable("R1", "", "", "check"), shareable("R2", "", "", "check")}
		f.respond = func(cmd Command) error {
			if err := emit(cmd, "--- PASS: named (0.00s)"); err != nil {
				return err
			}
			if len(f.calls) == 1 {
				return response
			}
			return nil
		}
		obs := f.run("claims", "accepted-claim")
		if len(f.calls) != 1 || obs.Integrity != state || (obs.ExitCode == nil) != (state == unavailableState) {
			t.Fatalf("%s: %v after %q", state, obs, f.calls)
		}
		for i, m := range obs.Members {
			if m.State != state || !strings.Contains(m.Reason, response.Error()) {
				t.Errorf("%s claim %d: %v", state, i, m)
			}
		}
	}
}

// Separate receipts of one Task are the independent samples that a preservation
// control needs. Named files and other commands or phases are never the same measurement.
func TestClaimsKeepSeparateSamples(t *testing.T) {
	t.Parallel()
	base := shareable("R1", "T1", "first", "check", "a b")
	sample, words, phase, files := base, base, base, base
	sample.Run = "second"
	words.Argv = []string{"check", "a", "b"}
	phase.Phase = "red"
	files.Artifacts = []string{"card.txt"}
	requirement := shareable("R1", "", "", base.Argv...)
	sibling := shareable("R1", "T2", "third", base.Argv...)
	for _, c := range []struct {
		name   string
		claims []Claim
		want   int
	}{
		{"independent sample", []Claim{base, sample}, 2},
		{"independent sample beside the requirement", []Claim{requirement, base, sample, base, sample}, 2},
		{"another task", []Claim{base, sibling}, 1},
		{"argument boundaries", []Claim{base, words}, 2},
		{"phase", []Claim{base, phase}, 2},
		{"named files", []Claim{base, files, files}, 3},
	} {
		f := newFixture(t)
		f.Claims = c.claims
		f.respond = func(cmd Command) error {
			for _, env := range cmd.Env {
				dir := strings.TrimPrefix(env, "ORRERY_ARTIFACTS=")
				if err := os.WriteFile(filepath.Join(dir, "card.txt"), []byte("measured"), privateFile); err != nil {
					return err
				}
			}
			return emit(cmd, "--- PASS: named (0.00s)")
		}
		obs := f.run("claims", "accepted-claim")
		if len(f.calls) != c.want || obs.Integrity != observed || len(obs.Members) != len(c.claims) {
			t.Errorf("%s ran %d commands, want %d: %v", c.name, len(f.calls), c.want, obs)
		}
	}
}
