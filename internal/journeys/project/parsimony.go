package project

import (
	_ "embed"
	"strings"
)

// ParsimonyFiles keeps the private proof and release targets. Like Orrery,
// check measures the Plan base and check_changed selects affected packages.
// The planner selects both for this Change. Only the root has Go tests.
func ParsimonyFiles() map[string]string {
	files := OrdinaryFiles()
	const config = ".orrery/project.toml"
	files[config] = strings.Replace(files[config], "always = true", "plan_baseline = true", 1) + `
[gates.check_changed]
argv = ["scripts/check", "changed"]
limit = 437
cores = 3
memory = "768M"
note = "Check the changed CLI package. Widen to the module for shared inputs."

[reports.check]
format = "go-test-json"
path = "test-artifacts/check.json"

[reports.check_changed]
format = "go-test-json"
path = "test-artifacts/check-changed.json"
`
	files[".gitignore"] = "test-artifacts/\n"
	files["testdata/test-budget.json"] = "{}\n"
	files["scripts/check"] = reportCheck
	files["scripts/time-test"] = timeTest
	return files
}

// The CLI imports no other local package. A change outside its Go files
// selects the entire module, including the independent proof reporter.
//
//go:embed testdata/parsimony/check
var reportCheck string

// Measure user and system CPU for the test binary, excluding compilation.
// Keep its stderr separate from Bash's timing output.
const timeTest = `#!/usr/bin/env bash
set -eu
TIMEFORMAT='%U %S'
exec 3>&2
{ time "$@" 2>&3; } 2>test-artifacts/cpu
`
