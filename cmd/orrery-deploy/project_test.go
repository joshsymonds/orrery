package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// deployProgram is the wrapper that runs orrery-deploy, relative to the repository root, which every deploy argv starts
// with.
const deployProgram = "scripts/release/orrery-deploy"

// candidateSlot is the placeholder a command step's argv holds where the candidate commit goes.
const candidateSlot = "{candidate}"

// inventedCandidate stands in for the candidate commit in each argv: a made-up full commit id that no repository holds.
const inventedCandidate = "5e7a1c0d9b3f24a6c8e0f1d2b3a4958677889900"

// projectFile is the part of orrery's project file this test reads: its release's steps.
type projectFile struct {
	Release struct {
		Steps []projectStep `toml:"steps"`
	} `toml:"release"`
}

// projectStep is one release step's table, with the keys of a command step this test reads.
type projectStep struct {
	Kind  string   `toml:"kind"`
	On    string   `toml:"on"`
	Limit int64    `toml:"limit"`
	Run   []string `toml:"run"`
	Check []string `toml:"check"`
}

// TestOrreryReleaseStepsProjectFileSteps checks that steps 3 to 5 of orrery's project file are command steps that run
// orrery-deploy: each limit and on is the one the release names, each run and check argv starts with the wrapper, which
// exists and is executable, and each check argv is its run argv with check in place of run. With the candidate filled
// in, each argv is accepted by the program's own parser for its subcommand and mode.
func TestOrreryReleaseStepsProjectFileSteps(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", ".orrery", "project.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc projectFile
	if _, err = toml.Decode(string(data), &doc); err != nil {
		t.Fatalf("decode the project file: %v", err)
	}
	steps := doc.Release.Steps
	if len(steps) < 5 {
		t.Fatalf("the project file has %d release steps, want at least 5", len(steps))
	}
	cases := []struct {
		name       string
		step       projectStep
		subcommand string
		limit      int64
		on         string
	}{
		{name: "pin", step: steps[2], subcommand: subcommandPin, limit: 1800},
		{name: "update", step: steps[3], subcommand: subcommandUpdate, limit: 7200, on: "controller"},
		{name: "hosts", step: steps[4], subcommand: subcommandHosts, limit: 7200, on: "controller"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.step.Kind != "command" {
				t.Errorf("kind = %q, want command", tc.step.Kind)
			}
			if tc.step.Limit != tc.limit {
				t.Errorf("limit = %d, want %d", tc.step.Limit, tc.limit)
			}
			if tc.step.On != tc.on {
				t.Errorf("on = %q, want %q", tc.step.On, tc.on)
			}
			checkDeployArgv(t, tc.step.Run, tc.subcommand, modeRun)
			checkDeployArgv(t, tc.step.Check, tc.subcommand, modeCheck)
			want := slices.Clone(tc.step.Run)
			if len(want) > 2 {
				want[2] = modeCheck
			}
			if !slices.Equal(tc.step.Check, want) {
				t.Errorf("check = %q, want the run argv with %s in place of %s: %q",
					tc.step.Check, modeCheck, modeRun, want)
			}
		})
	}
}

// checkDeployArgv checks that argv runs the wrapper with subcommand in mode, and that the rest of argv, with the
// candidate filled in, is accepted by the program's own parser for subcommand and parses to mode.
func checkDeployArgv(t *testing.T, argv []string, subcommand, mode string) {
	t.Helper()
	if len(argv) < 3 || argv[0] != deployProgram || argv[1] != subcommand {
		t.Fatalf("argv = %q, want it to start %s %s %s", argv, deployProgram, subcommand, mode)
	}
	info, err := os.Stat(filepath.Join("..", "..", deployProgram))
	if err != nil {
		t.Fatalf("stat %s: %v", deployProgram, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("%s is mode %v, want an executable file", deployProgram, info.Mode())
	}
	args := make([]string, 0, len(argv)-2)
	for _, element := range argv[2:] {
		args = append(args, strings.ReplaceAll(element, candidateSlot, inventedCandidate))
	}
	got, err := parseDeployArgs(subcommand, args)
	if err != nil {
		t.Errorf("argv %q: the parser refuses it: %v", argv, err)
	}
	if got != mode {
		t.Errorf("argv %q parses to mode %q, want %q", argv, got, mode)
	}
}

// parseDeployArgs passes args, the arguments after subcommand, to the program's parser for subcommand, and returns the
// mode it parses them to.
func parseDeployArgs(subcommand string, args []string) (string, error) {
	switch subcommand {
	case subcommandPin:
		inv, err := parsePin(args)
		return inv.mode, err
	case subcommandUpdate:
		inv, err := parseUpdate(args)
		return inv.mode, err
	case subcommandHosts:
		inv, err := parseHosts(args)
		return inv.mode, err
	default:
		return "", fmt.Errorf("no parser for subcommand %q", subcommand)
	}
}
