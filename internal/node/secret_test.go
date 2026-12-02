package node

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testSecret is the fleet secret that the agents and clients of these tests share.
const testSecret = "fleet-secret-for-tests"

// writeSecretFile writes content to a new file of mode, and returns its path. The mode is set exactly, whatever the umask.
func writeSecretFile(t *testing.T, mode fs.FileMode, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestReadSecret reads a fleet secret from a file. A good file yields its secret, with the whitespace around it trimmed.
// A file that is missing, empty, or readable by its group is refused, and the refusal names the file.
func TestReadSecret(t *testing.T) {
	t.Run("good file", func(t *testing.T) {
		path := writeSecretFile(t, 0o600, testSecret)
		got, err := ReadSecret(path)
		if err != nil {
			t.Fatalf("read the secret: %v", err)
		}
		if got != testSecret {
			t.Fatalf("secret = %q, want %q", got, testSecret)
		}
	})
	t.Run("trailing whitespace", func(t *testing.T) {
		path := writeSecretFile(t, 0o600, " \t"+testSecret+" \n\n")
		got, err := ReadSecret(path)
		if err != nil {
			t.Fatalf("read the secret: %v", err)
		}
		if got != testSecret {
			t.Fatalf("secret = %q, want %q with its whitespace trimmed", got, testSecret)
		}
	})
	t.Run("missing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing")
		got, err := ReadSecret(path)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("read a missing secret: err = %v, want one that matches fs.ErrNotExist", err)
		}
		if got != "" || !strings.Contains(err.Error(), path) {
			t.Fatalf("read a missing secret = %q, %v, want no secret and an error that names %s", got, err, path)
		}
	})
	t.Run("empty file", func(t *testing.T) {
		path := writeSecretFile(t, 0o600, " \n")
		got, err := ReadSecret(path)
		if err == nil || got != "" || !strings.Contains(err.Error(), path) {
			t.Fatalf("read an empty secret = %q, %v, want no secret and an error that names %s", got, err, path)
		}
	})
	t.Run("group-readable file", func(t *testing.T) {
		path := writeSecretFile(t, 0o640, testSecret)
		got, err := ReadSecret(path)
		if err == nil || got != "" || !strings.Contains(err.Error(), path) {
			t.Fatalf("read a group-readable secret = %q, %v, want no secret and an error that names %s", got, err, path)
		}
	})
}
