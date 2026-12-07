package gates

import (
	"reflect"
	"strings"
	"testing"
)

func TestProcessRunTestsDeclaredKeyPasses(t *testing.T) {
	reports := table("reports.check", `format = "junit"`, `path = "reports/check.xml"`)
	got, err := ParseProject(testPath, []byte(reports))
	if err != nil {
		t.Fatalf("ParseProject of a project file with [reports.check]: %v", err)
	}
	if got != nil {
		t.Fatalf("ParseProject = %+v, want no gates", got)
	}

	text := file(table("gates.alpha", gateKeys()...)) + reports
	got, err = ParseProject(testPath, []byte(text))
	if err != nil {
		t.Fatalf("ParseProject with a gate and [reports.check]: %v", err)
	}
	if want := []Gate{alphaGate()}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseProject = %+v, want %+v", got, want)
	}

	_, err = ParseFile(testPath, []byte(text))
	if err == nil {
		t.Fatal("ParseFile accepted a gates file with [reports], want an error naming reports")
	}
	for _, want := range []string{testPath, "reports"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}
