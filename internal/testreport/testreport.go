// Package testreport reads the test report a gate writes: the tests it ran, each with its package, duration and outcome.
// It reads the formats a project file declares for a gate, and the project file's declarations themselves.
package testreport

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"strconv"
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
//
// A go-test-json report gives a test for each test and subtest whose events reach a pass, fail or skip action, in the
// order those actions come. Package events, output events, lines that are not JSON such as build output, and tests
// that never reach one of those actions are skipped. A junit report gives a test for each testcase.
func Read(format string, data []byte) ([]Test, error) {
	switch format {
	case FormatGoTestJSON:
		return readGoTestJSON(data), nil
	case FormatJUnit:
		return readJUnit(data)
	default:
		return nil, fmt.Errorf("testreport: unknown format %q", format)
	}
}

// goTestEvent is one line of a go test -json report. Test is empty for an event about a package.
type goTestEvent struct {
	Action  string
	Package string
	Test    string
	Elapsed float64
}

// readGoTestJSON returns the tests a go test -json report ends, in the order they end.
func readGoTestJSON(data []byte) []Test {
	var tests []Test
	for _, line := range bytes.Split(data, []byte("\n")) {
		var ev goTestEvent
		if json.Unmarshal(line, &ev) != nil || ev.Test == "" {
			continue
		}
		switch ev.Action {
		case "pass", "fail", "skip":
			tests = append(tests, Test{
				Name:     ev.Test,
				Package:  ev.Package,
				Duration: seconds(ev.Elapsed),
				Outcome:  ev.Action,
			})
		}
	}
	return tests
}

// junitDoc is a JUnit report: a testsuites root holding testsuite elements, or a bare testsuite root holding testcases.
type junitDoc struct {
	XMLName xml.Name
	Name    string       `xml:"name,attr"`
	Cases   []junitCase  `xml:"testcase"`
	Suites  []junitSuite `xml:"testsuite"`
}

// junitSuite is a testsuite element of a JUnit report.
type junitSuite struct {
	Name  string      `xml:"name,attr"`
	Cases []junitCase `xml:"testcase"`
}

// junitCase is a testcase element of a JUnit report. Each child that is set marks the outcome of the testcase; the
// text of a child is not read.
type junitCase struct {
	Name      string      `xml:"name,attr"`
	Classname string      `xml:"classname,attr"`
	Time      string      `xml:"time,attr"`
	Failure   *junitChild `xml:"failure"`
	Error     *junitChild `xml:"error"`
	Skipped   *junitChild `xml:"skipped"`
}

// junitChild is a failure, error or skipped element of a testcase.
type junitChild struct{}

// readJUnit returns the tests a JUnit report gives, in the order its testcases come.
func readJUnit(data []byte) ([]Test, error) {
	var doc junitDoc
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("testreport: junit report: %w", err)
	}
	switch doc.XMLName.Local {
	case "testsuites":
		var tests []Test
		for _, suite := range doc.Suites {
			ts, err := junitTests(suite)
			if err != nil {
				return nil, err
			}
			tests = append(tests, ts...)
		}
		return tests, nil
	case "testsuite":
		return junitTests(junitSuite{Name: doc.Name, Cases: doc.Cases})
	default:
		return nil, fmt.Errorf("testreport: junit report: root element %q is not testsuites or testsuite", doc.XMLName.Local)
	}
}

// junitTests returns the tests of the testcases of suite. A testcase with no classname is in the package named by its
// suite.
func junitTests(suite junitSuite) ([]Test, error) {
	var tests []Test
	for _, c := range suite.Cases {
		d, err := junitSeconds(c.Time)
		if err != nil {
			return nil, fmt.Errorf("testreport: junit report: testcase %q: %w", c.Name, err)
		}
		pkg := c.Classname
		if pkg == "" {
			pkg = suite.Name
		}
		tests = append(tests, Test{Name: c.Name, Package: pkg, Duration: d, Outcome: junitOutcome(c)})
	}
	return tests, nil
}

// junitOutcome is the outcome a testcase's children give: fail with a failure or error, skip with a skipped, and pass
// otherwise.
func junitOutcome(c junitCase) string {
	switch {
	case c.Failure != nil || c.Error != nil:
		return "fail"
	case c.Skipped != nil:
		return "skip"
	default:
		return "pass"
	}
}

// junitSeconds parses a testcase's time attribute, a number of seconds. An absent attribute is zero.
func junitSeconds(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	secs, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("time %q: %w", s, err)
	}
	return seconds(secs), nil
}

// seconds converts a number of seconds to a duration, rounded to the nanosecond.
func seconds(secs float64) time.Duration {
	return time.Duration(math.Round(secs * float64(time.Second)))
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
