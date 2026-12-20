package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

func TestBlueprintPackage(t *testing.T) {
	t.Parallel()
	repo := stepCallerRepo(t)
	const original = "#!/bin/sh\nexit 1\n\x00\xff\n\n"
	const path = "demo [1].bin"
	writeFile(t, filepath.Join(repo, path), original)
	stepCallerGit(t, repo, "add", "--", path)
	stepCallerGit(t, repo, "update-index", "--chmod=+x", path)
	stepCallerGit(t, repo, "commit", "-qm", "pin")
	head, err := hostexec.NewLocal().Git(t.Context(), hostexec.GitCall{Dir: repo, Args: []string{"rev-parse", "HEAD"}})
	if err != nil {
		t.Fatal(err)
	}
	pin := strings.TrimSpace(string(head))
	writeFile(t, filepath.Join(repo, path), "different")
	stepCallerGit(t, repo, "commit", "-qam", "move")
	stepCallerGit(t, repo, "replace", pin, "HEAD")
	file := filepath.Join(t.TempDir(), "package.json")
	body := fmt.Sprintf(`{"requirements":[{"id":"R1"}],"blueprints":[{"id":"stage","revision":2,"title":"Stage",
		"references":[{"path":%q,"commit":%q}],
		"scenarios":[{"id":"pause","stimulus":"Pause","expected":"Freeze","requirements":["R1"]}]}]}`, path, pin)
	writeFile(t, file, body)
	command := func(want int, args ...string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run(append([]string{"blueprint"}, args...), nil, &stdout, &stderr, envFrom(nil))
		if code != want || stdout.Len() != 0 || (stderr.Len() == 0) != (want == exitOK) {
			t.Errorf("%q: exit %d, want %d, stdout %q, stderr %q", args, code, want, stdout.String(), stderr.String())
		}
	}
	command(exitOK, "check-package", file)
	command(exitOK, "check-package", file, repo)
	out := filepath.Join(t.TempDir(), "reference")
	command(exitFailure, "extract", file, repo, "unknown", "0", out)
	command(exitFailure, "extract", file, repo, "stage", "1", out)
	command(exitFailure, "extract", file, repo, "stage", "-1", out)
	command(exitOK, "extract", file, repo, "stage", "0", out)
	data, err := os.ReadFile(out)
	if err != nil || string(data) != original {
		t.Fatalf("extracted %q, want original bytes: %v", data, err)
	}
	if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected private non-executable file: %v, %v", info, err)
	}
	command(exitFailure, "extract", file, repo, "stage", "0", out)
	writeFile(t, file, strings.Replace(body, path, "missing", 1))
	command(exitFailure, "check-package", file, repo)
	for _, invalid := range []string{"{}", `{"typo":true}`, strings.Replace(body, "R1", "R2", 1)} {
		writeFile(t, file, invalid)
		command(exitFailure, "check-package", file)
		command(exitFailure, "extract", file, repo, "stage", "0", out+".invalid")
	}
}
