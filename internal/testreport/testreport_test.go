package testreport

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The packages the fixtures name.
const (
	alphaPackage = "example.test/orrery/internal/alpha"
	betaPackage  = "example.test/orrery/internal/beta"
	gammaPackage = "example.test/orrery/internal/gamma"
	deltaPackage = "example.test/orrery/internal/delta"
)

// goTestWant is the tests testdata/go-test.json gives, in the order they end. It leaves out the package events, the
// output, the build output, and TestHangs, which never ends.
func goTestWant() []Test {
	return []Test{
		{Name: "TestAdd", Package: alphaPackage, Duration: time.Millisecond, Outcome: "pass"},
		{Name: "TestParse/empty", Package: alphaPackage, Duration: 0, Outcome: "pass"},
		{Name: "TestParse/bad_input", Package: alphaPackage, Duration: 250 * time.Millisecond, Outcome: "fail"},
		{Name: "TestParse", Package: alphaPackage, Duration: 260 * time.Millisecond, Outcome: "fail"},
		{Name: "TestSkipped", Package: alphaPackage, Duration: 0, Outcome: "skip"},
		{Name: "TestBeta", Package: betaPackage, Duration: 2500 * time.Millisecond, Outcome: "pass"},
	}
}

// junitWant is the tests testdata/junit.xml gives. A testcase with no classname is in the package of its testsuite.
func junitWant() []Test {
	return []Test{
		{Name: "TestAdd", Package: alphaPackage, Duration: time.Millisecond, Outcome: "pass"},
		{Name: "TestParse", Package: alphaPackage, Duration: 260 * time.Millisecond, Outcome: "fail"},
		{Name: "TestParse/empty", Package: alphaPackage, Duration: 0, Outcome: "pass"},
		{Name: "TestSkipped", Package: alphaPackage, Duration: 0, Outcome: "skip"},
		{Name: "TestCrash", Package: alphaPackage, Duration: 100 * time.Millisecond, Outcome: "fail"},
		{Name: "TestBeta", Package: betaPackage, Duration: 2500 * time.Millisecond, Outcome: "pass"},
		{Name: "TestGamma", Package: gammaPackage, Duration: 1250 * time.Millisecond, Outcome: "pass"},
	}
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
	want := goTestWant()
	if !slices.Equal(got, want) {
		t.Errorf("Read(%q) =\n%+v\nwant\n%+v", FormatGoTestJSON, got, want)
	}
}

func TestProcessRunTestsReadJUnit(t *testing.T) {
	got, err := Read(FormatJUnit, readTestdata(t, "junit.xml"))
	if err != nil {
		t.Fatalf("Read(%q): %v", FormatJUnit, err)
	}
	want := junitWant()
	if !slices.Equal(got, want) {
		t.Errorf("Read(%q) =\n%+v\nwant\n%+v", FormatJUnit, got, want)
	}

	bare := `<testsuite name="` + deltaPackage + `"><testcase name="TestDelta" time="0.5"/></testsuite>`
	got, err = Read(FormatJUnit, []byte(bare))
	if err != nil {
		t.Fatalf("Read(%q) of a bare testsuite: %v", FormatJUnit, err)
	}
	bareWant := []Test{{Name: "TestDelta", Package: deltaPackage, Duration: 500 * time.Millisecond, Outcome: "pass"}}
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
