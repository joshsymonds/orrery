package delivery

import (
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	"github.com/joshsymonds/orrery/internal/exectest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

func cleanupJob(t *testing.T) *job {
	t.Helper()
	j := &job{
		Root:       t.TempDir(),
		Attempt:    &v1.CommandAttempt{Execution: rand.Text()},
		Source:     &transport.Source{},
		OnNode:     true,
		Disposable: true,
	}
	j.Dir = filepath.Join(j.spool(), "work", "checkout")
	if err := holder.PrepareDir(j.Dir); err != nil {
		t.Fatal(err)
	}
	return j
}

func cleanupChild(t *testing.T, id string) int {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "cat")
	cmd.Env = []string{"ORRERY_CAPTURE=scheduled-" + id}
	ready := exectest.AwaitExec(t, cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	ready()
	return cmd.Process.Pid
}

func TestScheduledCleanup(t *testing.T) {
	for _, state := range []string{"missing", "receipt", "accepted", "locked"} {
		t.Run(state, func(t *testing.T) {
			j := cleanupJob(t)
			dir := j.spool()
			pid := cleanupChild(t, j.Attempt.Execution)
			other := cleanupChild(t, j.Attempt.Execution+"other")
			switch state {
			case "receipt", "accepted":
				if err := persist(filepath.Join(dir, "request"), j); err != nil {
					t.Fatal(err)
				}
				if err := mark(dir, "accepted"); err != nil {
					t.Fatal(err)
				}
				if state == "receipt" {
					if err := mark(dir, receiptFile); err != nil {
						t.Fatal(err)
					}
				}
			case "locked":
				lock, err := holder.Lock(filepath.Join(dir, "lock"))
				if err != nil {
					t.Fatal(err)
				}
				failure := cleanNode(t.Context(), dir)
				if err = lock.Close(); err != nil {
					t.Fatal(err)
				}
				if !errors.Is(failure, holder.ErrLocked) || !exists(dir, "work") || !exists(dir, cancelFile) ||
					exectest.KilledOrGone(t, pid) {
					t.Fatalf("expected cancellation with cleanup pending under active worker lease, got %v", failure)
				}
			}
			if err := cleanNode(t.Context(), dir); err != nil {
				t.Fatal(err)
			}
			if !exectest.KilledOrGone(t, pid) || exectest.KilledOrGone(t, other) {
				t.Fatal("cleanup did not stop exactly its execution")
			}
			if !exists(dir, cancelFile) || exists(dir, "work") {
				t.Fatal("cleanup failed to fence and remove checkout")
			}
		})
	}
}

func TestScheduledClosure(t *testing.T) {
	j := cleanupJob(t)
	tmp := filepath.Join(j.spool(), "tmp")
	if err := holder.PrepareDir(tmp); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
[ "$ORRERY_CAPTURE" = "scheduled-` + j.Attempt.Execution + `" ] || exit 1
case "$1 $2" in
"-r "*) echo "root $2" >> calls;;
"--query --requisites")
  shift 2
  echo requisites >> calls
  printf 'input %s\n' "$@" >> calls
  for item do echo "$item"; echo shared; done;;
"--query --hash")
  shift 2
  echo hash >> calls
  printf 'path %s\n' "$@" >> calls
  printf 'hash-%s\n' "$@";;
*) exit 1;;
esac
`
	exectest.WriteFile(t, filepath.Join(tmp, "nix-store"), []byte(script), dirMode)
	t.Setenv("PATH", tmp+":"+os.Getenv("PATH"))
	m := &v1.InputManifest{StorePaths: []string{"b", "a", "b"}, Inputs: map[string]string{}}
	if err := j.rootPaths(t.Context(), tmp, m); err != nil {
		t.Fatal(err)
	}
	r := &receipt{Manifest: m}
	if err := j.verifyClosure(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(j.Dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	slices.Sort(calls)
	want := []string{"hash", "input a", "input b", "path a", "path b", "path shared", "requisites", "root a", "root b"}
	if !slices.Equal(calls, want) {
		t.Fatalf("nix-store calls = %q, want %q", calls, want)
	}
	if want := digestOf([]string{"a\nb\nshared\n", "hash-a\nhash-b\nhash-shared\n"}); r.Closure != want {
		t.Fatalf("closure = %q, want %q", r.Closure, want)
	}
}
