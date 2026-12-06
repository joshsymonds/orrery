// Package testreport reads the test report a gate writes: the tests it ran, each with its package, duration and outcome.
// It reads the formats a project file declares for a gate, and the project file's declarations themselves.
package testreport

import (
	"errors"
	"time"
)

// The formats a test report can be in: FormatGoTestJSON is the output of go test -json, and FormatJUnit is a JUnit XML
// report.
const (
	FormatGoTestJSON = "go-test-json"
	FormatJUnit      = "junit"
)

// Test is one test a report names. Outcome is "pass", "fail" or "skip".
type Test struct {
	Name     string
	Package  string
	Duration time.Duration
	Outcome  string
}

// Read returns the tests in data, a report in format, in the order the report gives them. It returns an error naming
// the format when format is not one of the Format constants, and an error when data is not a report in format.
func Read(_ string, _ []byte) ([]Test, error) {
	return nil, errors.New("testreport: Read is not built yet")
}

// Declaration is how a gate's test report is declared in the project file: the format the report is in, and the path
// the gate's command writes it to.
type Declaration struct {
	Format string
	Path   string
}

// Declared returns the report declarations in data, the content of the project file at path, keyed by gate name. It
// reads the [reports.<gate>] tables, each with a format and a path, and returns an error naming path when a table is
// malformed or names a format that is not one of the Format constants.
func Declared(_ string, _ []byte) (map[string]Declaration, error) {
	return nil, errors.New("testreport: Declared is not built yet")
}
