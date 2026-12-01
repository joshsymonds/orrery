package releasestep

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// TestReleaseKindsGenericKinds: the engine's kinds are push-main, tag and command, in the order a release runs them.
func TestReleaseKindsGenericKinds(t *testing.T) {
	t.Parallel()
	want := []string{KindPushMain, KindTag, KindCommand}
	if got := Kinds(); !slices.Equal(got, want) {
		t.Errorf("Kinds() = %q, want %q", got, want)
	}
}

// TestReleaseKindsGenericNoDeployCode: no non-test file of the package holds the code or the names of a deploy. The
// flake, the commit file a build writes, the systemd units and the host inventory belong to a project's own commands,
// which a command step runs.
func TestReleaseKindsGenericNoDeployCode(t *testing.T) {
	t.Parallel()
	deployWords := []string{
		"flake.nix", "flake.lock", "share/orrery/commit", "systemctl", "hosts.toml", "nixos-rebuild",
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read the package directory: %v", err)
	}
	var read int
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, readErr := os.ReadFile(name)
		if readErr != nil {
			t.Fatalf("read %s: %v", name, readErr)
		}
		read++
		for _, word := range deployWords {
			if strings.Contains(string(data), word) {
				t.Errorf("%s holds %q, which is deploy code the engine no longer carries out", name, word)
			}
		}
	}
	if read == 0 {
		t.Fatal("no non-test Go file was read, so the check proved nothing")
	}
}

// TestReleaseKindsGenericRemovedKindRefused: each kind the engine no longer carries out is refused as the kind of a step,
// with a line that names it and says a command step runs the project's own deploy commands.
func TestReleaseKindsGenericRemovedKindRefused(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"pin-flake", "update", "hosts"} {
		field, reason := Problem(kind, Params{})
		want := `kind "` + kind + `" is no longer one of the engine's: kind command runs the project's own deploy commands`
		if field != "kind" || reason != want {
			t.Errorf("Problem(%q) = %q, %q, want field kind with %q", kind, field, reason, want)
		}
	}
}
