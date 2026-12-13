package roles

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeRoleDefinitions writes text as the role file under configHome and returns its path.
func writeRoleDefinitions(t *testing.T, configHome, text string) string {
	t.Helper()
	path := filepath.Join(configHome, "orrery", "role-definitions.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// roleFileGetenv returns a getenv that reads XDG_CONFIG_HOME as configHome and reports every other name as unset.
func roleFileGetenv(configHome string) func(string) string {
	return func(name string) string {
		if name == "XDG_CONFIG_HOME" {
			return configHome
		}
		return ""
	}
}

func TestRoleFileParsesEveryField(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	writeRoleDefinitions(t, xdg, `[implementer]
harness = "claude"
model = "opus"
effort = "high"
prompt = "Build the change."

[implementer.tools]
allow = ["Read", "Edit"]
deny = ["Bash"]
`)

	got, err := Get(roleFileGetenv(xdg), "implementer")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := Role{
		Name:    "implementer",
		Harness: "claude",
		Model:   "opus",
		Effort:  "high",
		Prompt:  "Build the change.",
		Allow:   []string{"Read", "Edit"},
		Deny:    []string{"Bash"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Get = %+v, want %+v", got, want)
	}
}

func TestRoleFileReadNamesItsPathAndRoles(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := writeRoleDefinitions(t, xdg, "[judge]\nharness = \"claude\"\n")

	file, err := Read(roleFileGetenv(xdg))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if file.Path != path {
		t.Fatalf("Read Path = %q, want %q", file.Path, path)
	}
	if got := file.Names(); !reflect.DeepEqual(got, []string{"judge"}) {
		t.Fatalf("Names = %v, want [judge]", got)
	}
}

func TestRoleFileUnsetFieldsReadUnset(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	writeRoleDefinitions(t, xdg, "[judge]\nharness = \"claude\"\n")

	got, err := Get(roleFileGetenv(xdg), "judge")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Model != "" || got.Effort != "" || got.Prompt != "" {
		t.Fatalf("Get = %+v, want empty model, effort and prompt", got)
	}
	if got.Allow != nil || got.Deny != nil {
		t.Fatalf("Get Allow = %#v, Deny = %#v, want both nil when the tools table is absent", got.Allow, got.Deny)
	}
}

func TestRoleFileEmptyAllowListStaysSet(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	writeRoleDefinitions(t, xdg, "[judge]\nharness = \"claude\"\n\n[judge.tools]\nallow = []\n")

	got, err := Get(roleFileGetenv(xdg), "judge")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Allow == nil || len(got.Allow) != 0 {
		t.Fatalf("Get Allow = %#v, want a non-nil empty slice for allow = []", got.Allow)
	}
	if got.Deny != nil {
		t.Fatalf("Get Deny = %#v, want nil when deny is absent", got.Deny)
	}
}

func TestRoleFileGetOrFallsBackOnlyWhenRoleTableIsAbsent(t *testing.T) {
	t.Parallel()
	pairs := []struct{ role, fallback string }{
		{"attempt", "implementer"},
		{"integrator", "release"},
		{"orchestrator", "planner"},
		{"warden", "planner"},
		{"evidence", "planner"},
		{"triage", "judge"},
		{"verify", "judge"},
		{"test_runner", "implementer"},
	}
	for _, pair := range pairs {
		t.Run(pair.role+"->"+pair.fallback, func(t *testing.T) {
			t.Parallel()
			absent := t.TempDir()
			writeRoleDefinitions(t, absent, "["+pair.fallback+"]\nharness = \"claude\"\nmodel = \"fallback-model\"\n")
			got, err := GetOr(roleFileGetenv(absent), pair.role, pair.fallback)
			if err != nil {
				t.Fatalf("GetOr with %s absent: %v", pair.role, err)
			}
			if got.Name != pair.fallback || got.Model != "fallback-model" {
				t.Fatalf("GetOr = %+v, want the %s role's fallback", got, pair.fallback)
			}

			present := t.TempDir()
			writeRoleDefinitions(t, present, "["+pair.fallback+"]\nharness = \"claude\"\nmodel = \"fallback-model\"\n"+
				"\n["+pair.role+"]\nharness = \"claude\"\nmodel = \"role-model\"\n")
			got, err = GetOr(roleFileGetenv(present), pair.role, pair.fallback)
			if err != nil {
				t.Fatalf("GetOr with %s present: %v", pair.role, err)
			}
			if got.Name != pair.role || got.Model != "role-model" {
				t.Fatalf("GetOr = %+v, want the %s role, not its fallback", got, pair.role)
			}
		})
	}
}

func TestRoleFileGetOrWithNeitherRoleNorFallbackWrapsErrNoRole(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := writeRoleDefinitions(t, xdg, "[judge]\nharness = \"claude\"\n")

	_, err := GetOr(roleFileGetenv(xdg), "integrator", "release")
	if !errors.Is(err, ErrNoRole) {
		t.Fatalf("GetOr error = %v, want it to wrap ErrNoRole", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("GetOr error = %q, want it to name %q", err, path)
	}
}

func TestRoleFileAbsentFileNamesPath(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := filepath.Join(xdg, "orrery", "role-definitions.toml")

	_, err := Get(roleFileGetenv(xdg), "implementer")
	if err == nil {
		t.Fatal("Get with no role file returned no error")
	}
	if want := "no role file " + path; err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestRoleFileBadTOMLNamesPath(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := writeRoleDefinitions(t, xdg, "[implementer\nharness = \"claude\"\n")

	_, err := Get(roleFileGetenv(xdg), "implementer")
	if err == nil {
		t.Fatal("Get with a file that does not parse returned no error")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error = %q, want it to name %q", err, path)
	}
}

func TestRoleFileUnknownKeyNamesPathAndKey(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := writeRoleDefinitions(t, xdg, "[implementer]\nharness = \"claude\"\ntemperature = \"low\"\n")

	_, err := Get(roleFileGetenv(xdg), "implementer")
	if err == nil {
		t.Fatal("Get with an unknown key returned no error")
	}
	for _, want := range []string{path, "implementer.temperature"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestRoleFileCodexWriterAlongsideClaudeDirector(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	writeRoleDefinitions(t, xdg, `[director]
harness = "claude"
[implementer]
harness = "codex"
model = "example-coder"
effort = "high"
writer_guide = "Build the feature."
prompt = "Implement the proof."
[implementer.tools]
allow = []
deny = ["Bash"]
`)
	file, err := Read(roleFileGetenv(xdg))
	if err != nil {
		t.Fatal(err)
	}
	want := Role{
		Name: "implementer", Harness: HarnessCodex, Model: "example-coder", Effort: "high",
		WriterGuide: "Build the feature.", Prompt: "Implement the proof.", Allow: []string{}, Deny: []string{"Bash"},
	}
	if got, err := file.Writer(want.Name); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Writer = %+v, %v; want %+v", got, err, want)
	}
}

func TestRoleFileUnknownHarnessNamesPathAndClaude(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := writeRoleDefinitions(t, xdg, "[implementer]\nharness = \"unknown\"\n")

	_, err := Get(roleFileGetenv(xdg), "implementer")
	if err == nil {
		t.Fatal("Get with harness unknown returned no error")
	}
	for _, want := range []string{path, "unknown", HarnessClaude, HarnessCodex} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestRoleFileInvalidHarnessDoesNotFallBack(t *testing.T) {
	t.Parallel()
	for _, value := range []string{`""`, `"unknown"`, `false`, `123`} {
		xdg := t.TempDir()
		writeRoleDefinitions(t, xdg, "[director]\nharness = "+value+"\n[fallback]\nharness = \"claude\"\n")
		if _, err := GetOr(roleFileGetenv(xdg), "director", "fallback"); !errors.Is(err, ErrBadHarness) {
			t.Errorf("harness = %s: %v, want ErrBadHarness", value, err)
		}
	}
}

func TestRoleFileRequiresHarness(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := writeRoleDefinitions(t, xdg, "[implementer]\nmodel = \"opus\"\n")

	_, err := Get(roleFileGetenv(xdg), "implementer")
	if err == nil {
		t.Fatal("Get for a role with no harness returned no error")
	}
	for _, want := range []string{path, "implementer", "harness"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestRoleFileMissingRoleWrapsErrNoRoleAndListsRolesSorted(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := writeRoleDefinitions(t, xdg, "[warden]\nharness = \"claude\"\n\n[judge]\nharness = \"claude\"\n\n"+
		"[implementer]\nharness = \"claude\"\n")

	_, err := Get(roleFileGetenv(xdg), "planner")
	if !errors.Is(err, ErrNoRole) {
		t.Fatalf("Get error = %v, want it to wrap ErrNoRole", err)
	}
	for _, want := range []string{path, "implementer, judge, warden"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestRoleFileRejectsAnInvalidRoleName(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"-planner", "has space", "", strings.Repeat("a", 65)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			xdg := t.TempDir()
			path := writeRoleDefinitions(t, xdg, "[\""+name+"\"]\nharness = \"claude\"\n")

			_, err := Read(roleFileGetenv(xdg))
			if err == nil {
				t.Fatalf("Read with role name %q returned no error", name)
			}
			if !strings.Contains(err.Error(), path) {
				t.Fatalf("error = %q, want it to name %q", err, path)
			}
		})
	}
}

func TestRoleFileAcceptsRoleNamesOfLettersDigitsAndDotUnderscoreDash(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	writeRoleDefinitions(t, xdg, "[\"test_runner\"]\nharness = \"claude\"\n\n[\"a.b-c\"]\nharness = \"claude\"\n\n"+
		"[\"_1\"]\nharness = \"claude\"\n\n[\""+strings.Repeat("a", 64)+"\"]\nharness = \"claude\"\n")

	file, err := Read(roleFileGetenv(xdg))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	for _, name := range []string{"test_runner", "a.b-c", "_1", strings.Repeat("a", 64)} {
		if _, ok := file.Roles[name]; !ok {
			t.Fatalf("Read did not define role %q", name)
		}
	}
}

func TestRoleFileXDGConfigHomeWinsOverHome(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	home := t.TempDir()
	xdgPath := writeRoleDefinitions(t, xdg, "[planner]\nharness = \"claude\"\nmodel = \"xdg-model\"\n")
	writeRoleDefinitions(t, filepath.Join(home, ".config"), "[planner]\nharness = \"claude\"\nmodel = \"home-model\"\n")
	getenv := func(name string) string {
		return map[string]string{"XDG_CONFIG_HOME": xdg, "HOME": home}[name]
	}

	path, err := Path(getenv)
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if path != xdgPath {
		t.Fatalf("Path = %q, want %q: XDG_CONFIG_HOME must win over HOME", path, xdgPath)
	}
	got, err := Get(getenv, "planner")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Model != "xdg-model" {
		t.Fatalf("Get Model = %q, want %q from XDG_CONFIG_HOME", got.Model, "xdg-model")
	}
}

func TestRoleFilePathFallsBackToHomeAndNeedsOneOfTheTwo(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path, err := Path(roleFileGetenv(""))
	if err == nil || path != "" {
		t.Fatalf("Path with neither variable = %q, %v; want an error", path, err)
	}
	getenv := func(name string) string {
		if name == "HOME" {
			return home
		}
		return ""
	}
	path, err = Path(getenv)
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if want := filepath.Join(home, ".config", "orrery", "role-definitions.toml"); path != want {
		t.Fatalf("Path = %q, want %q", path, want)
	}
}

func TestRoleFileReadsTheFileOnEveryCall(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	writeRoleDefinitions(t, xdg, "[planner]\nharness = \"claude\"\nmodel = \"first\"\n")
	getenv := roleFileGetenv(xdg)

	got, err := Get(getenv, "planner")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Model != "first" {
		t.Fatalf("Get Model = %q, want %q", got.Model, "first")
	}
	writeRoleDefinitions(t, xdg, "[planner]\nharness = \"claude\"\nmodel = \"second\"\n")
	got, err = Get(getenv, "planner")
	if err != nil {
		t.Fatalf("Get after rewrite: %v", err)
	}
	if got.Model != "second" {
		t.Fatalf("Get Model after rewrite = %q, want %q: the file must be read on every call", got.Model, "second")
	}
}

func TestWriterMenuAndOrderedFallback(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeRoleDefinitions(t, home, `[planner]
harness="claude"
[small]
harness="claude"
model="chatgpt/astra"
effort="low"
writer_guide="Bounded work"
[large]
harness="claude"
model="chatgpt/astra"
effort="medium"
writer_guide="Whole features"
`)
	get := roleFileGetenv(home)
	f, err := Read(get)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(
		f.WriterLines(),
		"\n",
	); got != "- large (chatgpt/astra, medium): Whole features\n- small (chatgpt/astra, low): Bounded work" {
		t.Fatalf("menu: %s", got)
	}
	for _, name := range []string{"planner", "absent", ""} {
		if _, err = f.Writer(name); err == nil {
			t.Errorf("accepted non-writer %q", name)
		}
	}
	if w, e := f.Writer("large"); e != nil || w.Effort != "medium" {
		t.Fatalf("writer: %+v %v", w, e)
	}
	for _, tc := range []struct {
		names []string
		want  string
	}{
		{[]string{"small", "large", "planner"}, "small"}, {[]string{"missing", "large", "planner"}, "large"}, {[]string{"missing", "other", "planner"}, "planner"},
	} {
		if got, e := GetOr(get, tc.names[0], tc.names[1:]...); e != nil || got.Name != tc.want {
			t.Errorf("GetOr %v returned %v, %v", tc.names, got, e)
		}
	}
	if _, e := GetOr(
		get,
		"missing",
		"none",
		"last",
	); !errors.Is(e, ErrNoRole) ||
		!strings.Contains(e.Error(), `"last"`) {
		t.Errorf("missing chain: %v", e)
	}
}
