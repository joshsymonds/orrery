package testreport

import (
	"reflect"
	"strings"
	"testing"
)

const declaredPath = "project.toml"

// declaredProject declares two gates' reports beside a gate and a release table, which the reports reader leaves to
// their readers.
const declaredProject = `[gates.unit]
argv = ["/opt/tools/run", "-c", "check"]
limit = 1800

[reports.unit]
format = "go-test-json"
path = "out/unit.json"

[reports.lint_check]
format = "junit"
path = "reports/lint.xml"

[release]
then = "the build ships"
`

// report renders one [reports.NAME] table with the given key lines.
func report(name string, keys ...string) string {
	return "[reports." + name + "]\n" + strings.Join(keys, "\n") + "\n"
}

func TestProcessRunTestsDeclared(t *testing.T) {
	t.Run("declared gates", func(t *testing.T) {
		got, err := Declared(declaredPath, []byte(declaredProject))
		if err != nil {
			t.Fatalf("Declared: %v", err)
		}
		want := map[string]Declaration{
			"unit":       {Format: FormatGoTestJSON, Path: "out/unit.json"},
			"lint_check": {Format: FormatJUnit, Path: "reports/lint.xml"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Declared =\n%+v\nwant\n%+v", got, want)
		}
	})

	t.Run("no reports table", func(t *testing.T) {
		got, err := Declared(declaredPath, []byte("[gates.unit]\nargv = [\"/bin/true\"]\nlimit = 5\n"))
		if err != nil {
			t.Fatalf("Declared with no [reports]: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("Declared with no [reports] = %+v, want an empty map", got)
		}
	})

	refusals := []struct {
		name string
		text string
		want []string
	}{
		{
			name: "unknown key under a report",
			text: report("unit", `format = "junit"`, `path = "x.xml"`, `mode = "strict"`),
			want: []string{"reports.unit.mode"},
		},
		{
			name: "missing format",
			text: report("unit", `path = "x.xml"`),
			want: []string{"reports.unit.format"},
		},
		{
			name: "missing path",
			text: report("unit", `format = "junit"`),
			want: []string{"reports.unit.path"},
		},
		{
			name: "unknown format",
			text: report("unit", `format = "tap"`, `path = "x.tap"`),
			want: []string{"reports.unit.format", `"tap"`},
		},
		{
			name: "empty path",
			text: report("unit", `format = "junit"`, `path = ""`),
			want: []string{"reports.unit.path"},
		},
		{
			name: "absolute path",
			text: report("unit", `format = "junit"`, `path = "/tmp/x.xml"`),
			want: []string{"reports.unit.path"},
		},
		{
			name: "path leaves the workspace",
			text: report("unit", `format = "junit"`, `path = "../x.xml"`),
			want: []string{"reports.unit.path"},
		},
		{
			name: "path leaves the workspace through a subdirectory",
			text: report("unit", `format = "junit"`, `path = "out/../../x.xml"`),
			want: []string{"reports.unit.path"},
		},
		{
			name: "gate name outside the pattern",
			text: report("Unit", `format = "junit"`, `path = "x.xml"`),
			want: []string{"reports.Unit"},
		},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Declared(declaredPath, []byte(tc.text))
			if err == nil {
				t.Fatalf("Declared accepted the file, want an error naming %v", tc.want)
			}
			for _, want := range append([]string{declaredPath}, tc.want...) {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}
