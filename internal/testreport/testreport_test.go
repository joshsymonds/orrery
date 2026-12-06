package testreport

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// goTestWant is the tests testdata/go-test.json gives, in the order they end. It leaves out the package events, the
// output, the build output, and TestHangs, which never ends.
var goTestWant = []Test{
	{Name: "TestAdd", Package: "example.test/orrery/internal/alpha", Duration: time.Millisecond, Outcome: "pass"},
	{Name: "TestParse/empty", Package: "example.test/orrery/internal/alpha", Duration: 0, Outcome: "pass"},
	{
		Name:     "TestParse/bad_input",
		Package:  "example.test/orrery/internal/alpha",
		Duration: 250 * time.Millisecond,
		Outcome:  "fail",
	},
	{Name: "TestParse", Package: "example.test/orrery/internal/alpha", Duration: 260 * time.Millisecond, Outcome: "fail"},
	{Name: "TestSkipped", Package: "example.test/orrery/internal/alpha", Duration: 0, Outcome: "skip"},
	{Name: "TestBeta", Package: "example.test/orrery/internal/beta", Duration: 2500 * time.Millisecond, Outcome: "pass"},
}

// junitWant is the tests testdata/junit.xml gives. A testcase with no classname is in the package of its testsuite.
var junitWant = []Test{
	{Name: "TestAdd", Package: "example.test/orrery/internal/alpha", Duration: time.Millisecond, Outcome: "pass"},
	{Name: "TestParse", Package: "example.test/orrery/internal/alpha", Duration: 260 * time.Millisecond, Outcome: "fail"},
	{Name: "TestParse/empty", Package: "example.test/orrery/internal/alpha", Duration: 0, Outcome: "pass"},
	{Name: "TestSkipped", Package: "example.test/orrery/internal/alpha", Duration: 0, Outcome: "skip"},
	{Name: "TestCrash", Package: "example.test/orrery/internal/alpha", Duration: 100 * time.Millisecond, Outcome: "fail"},
	{Name: "TestBeta", Package: "example.test/orrery/internal/beta", Duration: 2500 * time.Millisecond, Outcome: "pass"},
	{Name: "TestGamma", Package: "example.test/orrery/internal/gamma", Duration: 1250 * time.Millisecond, Outcome: "pass"},
}

// readTestdata returns the content of the file name in testdata.
func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestProcessRunTestsReadGoJSON(t *testing.T) {
	got, err := Read(FormatGoTestJSON, readTestdata(t, "go-test.json"))
	if err != nil {
		t.Fatalf("Read(%q): %v", FormatGoTestJSON, err)
	}
	if !slices.Equal(got, goTestWant) {
		t.Errorf("Read(%q) =\n%+v\nwant\n%+v", FormatGoTestJSON, got, goTestWant)
	}
}

func TestProcessRunTestsReadJUnit(t *testing.T) {
	got, err := Read(FormatJUnit, readTestdata(t, "junit.xml"))
	if err != nil {
		t.Fatalf("Read(%q): %v", FormatJUnit, err)
	}
	if !slices.Equal(got, junitWant) {
		t.Errorf("Read(%q) =\n%+v\nwant\n%+v", FormatJUnit, got, junitWant)
	}

	bare := `<testsuite name="example.test/orrery/internal/delta"><testcase name="TestDelta" time="0.5"/></testsuite>`
	got, err = Read(FormatJUnit, []byte(bare))
	if err != nil {
		t.Fatalf("Read(%q) of a bare testsuite: %v", FormatJUnit, err)
	}
	bareWant := []Test{
		{Name: "TestDelta", Package: "example.test/orrery/internal/delta", Duration: 500 * time.Millisecond, Outcome: "pass"},
	}
	if !slices.Equal(got, bareWant) {
		t.Errorf("Read(%q) of a bare testsuite =\n%+v\nwant\n%+v", FormatJUnit, got, bareWant)
	}

	refused := map[string]string{
		"truncated":     `<testsuites><testsuite name="x"><testcase name="TestA" time="0.1">`,
		"mismatched":    `<testsuite name="x"><testcase name="TestA"></testsuite>`,
		"not a number":  `<testsuite name="x"><testcase name="TestA" time="soon"/></testsuite>`,
		"other element": `<html><body/></html>`,
	}
	for name, data := range refused {
		if _, err := Read(FormatJUnit, []byte(data)); err == nil {
			t.Errorf("Read(%q) of %s returned no error", FormatJUnit, name)
		}
	}
}

func TestProcessRunTestsReadUnknownFormat(t *testing.T) {
	_, err := Read("tap", []byte("ok 1 - TestA\n"))
	if err == nil {
		t.Fatal("Read of format \"tap\" returned no error")
	}
	if !strings.Contains(err.Error(), "tap") {
		t.Errorf("Read of format \"tap\" returned %q, want an error naming the format", err)
	}
}
