package pools

import (
	"reflect"
	"testing"
)

func TestProcessRunTestsDeclaredKeyPasses(t *testing.T) {
	pools := table("pools.alpha", poolKeys()...)
	want, err := Parse(testPath, []byte(pools))
	if err != nil {
		t.Fatalf("Parse without reports: %v", err)
	}
	reports := table("reports.check", `format = "junit"`, `path = "reports/check.xml"`)
	got, err := Parse(testPath, []byte(pools+reports))
	if err != nil {
		t.Fatalf("Parse of a project file with [reports.check]: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse with reports = %+v, want %+v", got, want)
	}
}
