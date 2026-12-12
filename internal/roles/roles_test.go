package roles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeEnv returns a getenv that reads vars and reports every other name as unset.
func fakeEnv(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

// writeFile creates path with text, along with any missing parent directories.
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAgentReadsXDGConfigHome(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	home := t.TempDir()
	writeFile(t, filepath.Join(xdg, "orrery", "roles.toml"), `planner = "opus-high"`+"\n")
	writeFile(t, filepath.Join(home, ".config", "orrery", "roles.toml"), `planner = "sonnet-high"`+"\n")

	got, err := Agent(fakeEnv(map[string]string{"XDG_CONFIG_HOME": xdg, "HOME": home}), "planner")
	if err != nil {
		t.Fatalf("Agent: %v", err)
	}
	if got != "opus-high" {
		t.Fatalf("Agent = %q, want %q: XDG_CONFIG_HOME must win over HOME", got, "opus-high")
	}
}

func TestAgentFallsBackToHomeWhenXDGConfigHomeEmpty(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".config", "orrery", "roles.toml"), `planner = "  opus-high  "`+"\n")

	got, err := Agent(fakeEnv(map[string]string{"XDG_CONFIG_HOME": "", "HOME": home}), "planner")
	if err != nil {
		t.Fatalf("Agent: %v", err)
	}
	if got != "opus-high" {
		t.Fatalf("Agent = %q, want the trimmed %q", got, "opus-high")
	}
}

func TestAgentMissingFileNamesPathAndDoesNotCreateIt(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, ".config", "orrery", "roles.toml")

	_, err := Agent(fakeEnv(map[string]string{"HOME": home}), "planner")
	if err == nil {
		t.Fatal("Agent with no role file returned no error")
	}
	if want := "no role file " + path; !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %q, want it to contain %q", err, want)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("role file was created or stat failed: %v", statErr)
	}
}

func TestAgentFileWithoutRoleNamesPathAndRole(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, ".config", "orrery", "roles.toml")
	writeFile(t, path, `worker = "sonnet-ro"`+"\n")

	_, err := Agent(fakeEnv(map[string]string{"HOME": home}), "planner")
	if err == nil {
		t.Fatal("Agent for an absent role returned no error")
	}
	if want := "role file " + path + " names no planner agent"; err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestAgentEmptyAgentNamesPathAndRole(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, ".config", "orrery", "roles.toml")
	writeFile(t, path, `planner = "   "`+"\n")

	_, err := Agent(fakeEnv(map[string]string{"HOME": home}), "planner")
	if err == nil {
		t.Fatal("Agent for a blank agent returned no error")
	}
	if want := "role file " + path + " names no planner agent"; err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestAgentNonStringValueNamesPathAndCause(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, ".config", "orrery", "roles.toml")
	writeFile(t, path, "planner = 3\n")

	_, err := Agent(fakeEnv(map[string]string{"HOME": home}), "planner")
	if err == nil {
		t.Fatal("Agent for a non-string value returned no error")
	}
	for _, want := range []string{path, "planner", "must be a string"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestAgentInvalidTOMLNamesPath(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, ".config", "orrery", "roles.toml")
	writeFile(t, path, "planner = \n")

	_, err := Agent(fakeEnv(map[string]string{"HOME": home}), "planner")
	if err == nil {
		t.Fatal("Agent for invalid TOML returned no error")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error = %q, want it to contain %q", err, path)
	}
}

func TestAgentNeitherXDGNorHomeIsAnError(t *testing.T) {
	t.Parallel()
	_, err := Agent(fakeEnv(map[string]string{}), "planner")
	if err == nil {
		t.Fatal("Agent with neither XDG_CONFIG_HOME nor HOME returned no error")
	}
	if want := "neither XDG_CONFIG_HOME nor HOME is set"; !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %q, want it to contain %q", err, want)
	}
}

func TestAgentOrReadsTheRoleWhenTheFileNamesIt(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".config", "orrery", "roles.toml"),
		"release = \"opus-high\"\nintegrator = \" opus-xhigh \"\n")

	got, err := AgentOr(fakeEnv(map[string]string{"HOME": home}), "integrator", "release")
	if err != nil {
		t.Fatalf("AgentOr: %v", err)
	}
	if got != "opus-xhigh" {
		t.Fatalf("AgentOr = %q, want the trimmed integrator agent %q", got, "opus-xhigh")
	}
}

func TestAgentOrFallsBackWhenTheFileHasNoKeyForTheRole(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".config", "orrery", "roles.toml"), "release = \"opus-high\"\n")

	got, err := AgentOr(fakeEnv(map[string]string{"HOME": home}), "integrator", "release")
	if err != nil {
		t.Fatalf("AgentOr: %v", err)
	}
	if got != "opus-high" {
		t.Fatalf("AgentOr = %q, want the release agent %q", got, "opus-high")
	}
}

func TestAgentOrRefusesAnEmptyRoleWithoutFallingBack(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, ".config", "orrery", "roles.toml")
	writeFile(t, path, "release = \"opus-high\"\nintegrator = \"  \"\n")

	_, err := AgentOr(fakeEnv(map[string]string{"HOME": home}), "integrator", "release")
	if err == nil {
		t.Fatal("AgentOr for an empty integrator returned no error")
	}
	for _, want := range []string{path, "names no integrator agent"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestAgentOrNamesTheFallbackWhenNeitherIsSet(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, ".config", "orrery", "roles.toml")
	writeFile(t, path, "planner = \"opus-high\"\n")

	_, err := AgentOr(fakeEnv(map[string]string{"HOME": home}), "integrator", "release")
	if err == nil {
		t.Fatal("AgentOr with neither role set returned no error")
	}
	for _, want := range []string{path, "names no release agent"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

// TestAgentOrWalksTheFallbacksInOrder: with several fallbacks, the first key the file has, among the role and then its
// fallbacks in order, names the agent; a file with none of them names the last fallback in its error.
func TestAgentOrWalksTheFallbacksInOrder(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, file, want string
	}{
		{"the role itself", "fleet_warden = \"opus-high\"\nwarden = \"sonnet-high\"\nplanner = \"fable-high\"\n",
			"opus-high"},
		{"the first fallback", "warden = \"sonnet-high\"\nplanner = \"fable-high\"\n", "sonnet-high"},
		{"the last fallback", "planner = \"fable-high\"\n", "fable-high"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeFile(t, filepath.Join(home, ".config", "orrery", "roles.toml"), tc.file)
			got, err := AgentOr(fakeEnv(map[string]string{"HOME": home}), "fleet_warden", "warden", "planner")
			if err != nil {
				t.Fatalf("AgentOr: %v", err)
			}
			if got != tc.want {
				t.Fatalf("AgentOr = %q, want %q", got, tc.want)
			}
		})
	}
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".config", "orrery", "roles.toml"), "scout = \"haiku-high\"\n")
	_, err := AgentOr(fakeEnv(map[string]string{"HOME": home}), "fleet_warden", "warden", "planner")
	if err == nil || !strings.Contains(err.Error(), "names no planner agent") {
		t.Fatalf("AgentOr with none of the roles set = %v, want an error naming the last fallback, planner", err)
	}
}
