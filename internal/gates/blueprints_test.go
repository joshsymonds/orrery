package gates

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// blueprintsText is an invented [blueprints] table: a web page that reads the running system and a schema that does
// not, each with its limit and the paths it needs.
const blueprintsText = `[blueprints.web]
argv = ["/opt/example/bin/capture-web", "--page", "{moment}"]
limit = 120
paths = ["web/pages", "web/shots"]

[blueprints.schema]
argv = ["/opt/example/bin/capture-schema"]
limit = 60
paths = ["internal/store"]
`

func TestProjectBlueprintsReadsArgvLimitAndPaths(t *testing.T) {
	t.Parallel()
	got, err := ParseBlueprints(testPath, []byte(blueprintsText))
	if err != nil {
		t.Fatalf("ParseBlueprints: %v", err)
	}
	want := []Blueprint{
		{
			Kind:  "schema",
			Argv:  []string{"/opt/example/bin/capture-schema"},
			Limit: 60 * time.Second,
			Paths: []string{"internal/store"},
		},
		{
			Kind:               "web",
			Argv:               []string{"/opt/example/bin/capture-web", "--page", "{moment}"},
			Limit:              120 * time.Second,
			Paths:              []string{"web/pages", "web/shots"},
			ReadsRunningSystem: true,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseBlueprints = %+v, want %+v", got, want)
	}
}

func TestProjectBlueprintsMomentMarksARunningSystemKind(t *testing.T) {
	t.Parallel()
	text := `[blueprints.tui]
argv = ["/opt/example/bin/capture-tui", "--at={moment}"]
limit = 30

[blueprints.config]
argv = ["/opt/example/bin/capture-config", "moment"]
limit = 30
`
	got, err := ParseBlueprints(testPath, []byte(text))
	if err != nil {
		t.Fatalf("ParseBlueprints: %v", err)
	}
	reads := map[string]bool{}
	for _, b := range got {
		reads[b.Kind] = b.ReadsRunningSystem
	}
	if !reads["tui"] || reads["config"] {
		t.Fatalf("ReadsRunningSystem = %v, want tui true (the token inside an argv element) and config false", reads)
	}
}

func TestProjectBlueprintsNoTableDeclaresNone(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", "[gates]\n"} {
		got, err := ParseBlueprints(testPath, []byte(text))
		if err != nil || got != nil {
			t.Fatalf("ParseBlueprints(%q) = %+v, %v, want none and no error", text, got, err)
		}
	}
}

// projectReaders are the two readers of a project file, each run on the same text by the blueprint tests.
func projectReaders() []struct {
	name string
	read func([]byte) error
} {
	return []struct {
		name string
		read func([]byte) error
	}{
		{"ParseBlueprints", func(data []byte) error { _, err := ParseBlueprints(testPath, data); return err }},
		{"ParseProject", func(data []byte) error { _, err := ParseProject(testPath, data); return err }},
	}
}

func TestProjectBlueprintsRefusesUnknownKindByName(t *testing.T) {
	t.Parallel()
	text := "[blueprints.diagram]\nargv = [\"/opt/example/bin/capture\"]\nlimit = 60\n"
	for _, r := range projectReaders() {
		err := r.read([]byte(text))
		if err == nil || !strings.Contains(err.Error(), `unknown blueprint kind "diagram"`) {
			t.Errorf("%s error = %v, want the refusal naming the kind diagram", r.name, err)
		}
	}
}

func TestProjectBlueprintsRefusesUnknownKeyByName(t *testing.T) {
	t.Parallel()
	text := "[blueprints.web]\nargv = [\"/opt/example/bin/capture-web\"]\nlimit = 60\nargvv = [\"x\"]\n"
	for _, r := range projectReaders() {
		err := r.read([]byte(text))
		if err == nil || !strings.Contains(err.Error(), "blueprints.web.argvv") {
			t.Errorf("%s error = %v, want the refusal naming the key blueprints.web.argvv", r.name, err)
		}
	}
}

// TestProjectBlueprintsStillRefusesOtherTopLevelKeys: a valid [blueprints] table does not admit another top-level key.
func TestProjectBlueprintsStillRefusesOtherTopLevelKeys(t *testing.T) {
	t.Parallel()
	text := "version = 1\n" + blueprintsText
	for _, r := range projectReaders() {
		err := r.read([]byte(text))
		if err == nil || !strings.Contains(err.Error(), "version") {
			t.Errorf("%s error = %v, want the refusal naming version", r.name, err)
		}
	}
}

// TestProjectBlueprintsParseProjectPassesTheTable: ParseProject accepts a valid [blueprints] table beside a gate and
// reads only the gate, which is left to ParseBlueprints.
func TestProjectBlueprintsParseProjectPassesTheTable(t *testing.T) {
	t.Parallel()
	got, err := ParseProject(testPath, []byte(file(table("gates.alpha", gateKeys()...))+blueprintsText))
	if err != nil {
		t.Fatalf("ParseProject with gates and blueprints: %v", err)
	}
	if want := []Gate{alphaGate()}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseProject = %+v, want %+v", got, want)
	}
}

func TestProjectBlueprintsGatesFileRefusesTheTable(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		file(table("gates.alpha", gateKeys()...)) + table("blueprints.web", `argv = ["/opt/example/bin/capture-web"]`, "limit = 60"),
		file(table("gates.alpha", gateKeys()...)) + table("blueprints"),
	} {
		_, err := ParseFile(testPath, []byte(text))
		if err == nil || !strings.Contains(err.Error(), "blueprints") {
			t.Errorf("ParseFile error = %v, want the refusal naming blueprints", err)
		}
	}
}

func TestProjectBlueprintsRefusesMalformedKind(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ body, want string }{
		{"limit = 60", `blueprints.web: missing key "argv"`},
		{`argv = ["/opt/example/bin/capture-web"]`, `blueprints.web: missing key "limit"`},
		{"argv = []\nlimit = 60", "blueprints.web: argv is empty"},
		{`argv = ["/opt/example/bin/capture-web", ""]` + "\nlimit = 60", "blueprints.web: argv has an empty element"},
		{`argv = ["/opt/example/bin/capture-web"]` + "\nlimit = 0", "blueprints.web: limit 0 is outside 1 to"},
		{`argv = ["/opt/example/bin/capture-web"]` + "\nlimit = 60\npaths = [\"\"]", "blueprints.web: paths has an empty element"},
		{`argv = "/opt/example/bin/capture-web"` + "\nlimit = 60", "argv"},
	} {
		_, err := ParseBlueprints(testPath, []byte(table("blueprints.web", tc.body)))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ParseBlueprints with %q error = %v, want it to contain %q", tc.body, err, tc.want)
		}
	}
}
