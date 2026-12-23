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
	writeRoleDefinitions(t, xdg, `[coder]
harness = "claude"
model = "opus"
effort = "high"
prompt = "Make the edit."

[coder.tools]
allow = ["Read", "Edit"]
deny = ["Bash"]
`)

	got, err := Get(roleFileGetenv(xdg), "coder")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := Role{
		Name:    "coder",
		Harness: "claude",
		Model:   "opus",
		Effort:  "high",
		Prompt:  "Make the edit.",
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
	path := writeRoleDefinitions(t, xdg, "[helper]\nharness = \"claude\"\n")

	file, err := Read(roleFileGetenv(xdg))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if file.Path != path {
		t.Fatalf("Read Path = %q, want %q", file.Path, path)
	}
	if got := file.Names(); !reflect.DeepEqual(got, []string{"helper"}) {
		t.Fatalf("Names = %v, want [helper]", got)
	}
}

func TestRoleFileUnsetFieldsReadUnset(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	writeRoleDefinitions(t, xdg, "[helper]\nharness = \"claude\"\n")

	got, err := Get(roleFileGetenv(xdg), "helper")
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
	writeRoleDefinitions(t, xdg, "[helper]\nharness = \"claude\"\n\n[helper.tools]\nallow = []\n")

	got, err := Get(roleFileGetenv(xdg), "helper")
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

func TestRoleFileAbsentFileNamesPath(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := filepath.Join(xdg, "orrery", "role-definitions.toml")

	_, err := Get(roleFileGetenv(xdg), "coder")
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
	path := writeRoleDefinitions(t, xdg, "[coder\nharness = \"claude\"\n")

	_, err := Get(roleFileGetenv(xdg), "coder")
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
	path := writeRoleDefinitions(t, xdg, "[coder]\nharness = \"claude\"\ntemperature = \"low\"\n")

	_, err := Get(roleFileGetenv(xdg), "coder")
	if err == nil {
		t.Fatal("Get with an unknown key returned no error")
	}
	for _, want := range []string{path, "coder.temperature"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestRoleFileCodexRoleAlongsideClaudeRole(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	writeRoleDefinitions(t, xdg, `[helper]
harness = "claude"
[coder]
harness = "codex"
model = "example-coder"
effort = "high"
prompt = "Make the edit."
[coder.tools]
allow = []
deny = ["Bash"]
`)
	want := Role{
		Name: "coder", Harness: HarnessCodex, Model: "example-coder", Effort: "high",
		Prompt: "Make the edit.", Allow: []string{}, Deny: []string{"Bash"},
	}
	if got, err := Get(roleFileGetenv(xdg), want.Name); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Get = %+v, %v; want %+v", got, err, want)
	}
}

func TestRoleFileUnknownHarnessNamesPathAndClaude(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := writeRoleDefinitions(t, xdg, "[coder]\nharness = \"unknown\"\n")

	_, err := Get(roleFileGetenv(xdg), "coder")
	if err == nil {
		t.Fatal("Get with harness unknown returned no error")
	}
	for _, want := range []string{path, "unknown", HarnessClaude, HarnessCodex} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestRoleFileInvalidHarnessIsRefused(t *testing.T) {
	t.Parallel()
	for _, value := range []string{`""`, `"unknown"`, `false`, `123`} {
		xdg := t.TempDir()
		writeRoleDefinitions(t, xdg, "[coder]\nharness = "+value+"\n")
		if _, err := Get(roleFileGetenv(xdg), "coder"); !errors.Is(err, ErrBadHarness) {
			t.Errorf("harness = %s: %v, want ErrBadHarness", value, err)
		}
	}
}

func TestRoleFileRequiresHarness(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := writeRoleDefinitions(t, xdg, "[coder]\nmodel = \"opus\"\n")

	_, err := Get(roleFileGetenv(xdg), "coder")
	if err == nil {
		t.Fatal("Get for a role with no harness returned no error")
	}
	for _, want := range []string{path, "coder", "harness"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestRoleFileMissingRoleWrapsErrNoRoleAndListsRolesSorted(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := writeRoleDefinitions(t, xdg, "[other]\nharness = \"claude\"\n\n[helper]\nharness = \"claude\"\n\n"+
		"[coder]\nharness = \"claude\"\n")

	_, err := Get(roleFileGetenv(xdg), "reader")
	if !errors.Is(err, ErrNoRole) {
		t.Fatalf("Get error = %v, want it to wrap ErrNoRole", err)
	}
	for _, want := range []string{path, "coder, helper, other"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestRoleFileRejectsAnInvalidRoleName(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"-reader", "has space", "", strings.Repeat("a", 65)} {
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
	xdgPath := writeRoleDefinitions(t, xdg, "[reader]\nharness = \"claude\"\nmodel = \"xdg-model\"\n")
	writeRoleDefinitions(t, filepath.Join(home, ".config"), "[reader]\nharness = \"claude\"\nmodel = \"home-model\"\n")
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
	got, err := Get(getenv, "reader")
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
	writeRoleDefinitions(t, xdg, "[reader]\nharness = \"claude\"\nmodel = \"first\"\n")
	getenv := roleFileGetenv(xdg)

	got, err := Get(getenv, "reader")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Model != "first" {
		t.Fatalf("Get Model = %q, want %q", got.Model, "first")
	}
	writeRoleDefinitions(t, xdg, "[reader]\nharness = \"claude\"\nmodel = \"second\"\n")
	got, err = Get(getenv, "reader")
	if err != nil {
		t.Fatalf("Get after rewrite: %v", err)
	}
	if got.Model != "second" {
		t.Fatalf("Get Model after rewrite = %q, want %q: the file must be read on every call", got.Model, "second")
	}
}
