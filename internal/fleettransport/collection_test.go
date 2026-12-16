package fleettransport

import (
	"os"
	"path/filepath"
	"testing"
)

// cleanupSpool creates a private spool directory holding the entries a finished
// reviewed attempt leaves behind: the return set's own files plus the sink and seal.
func cleanupSpool(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "spool")
	created, err := outputRoot(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer created.Close()
	for _, name := range []string{stdoutName, stderrName, diagnosticName, reviewedSinkFile, reviewedSealFile, ownerName} {
		if err = created.create(name, []byte("bytes")); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// openSpool opens the spool the way Reclaim does, after every write, so the
// listing discard sees is the directory's current contents.
func openSpool(t *testing.T, path string) outputDir {
	t.Helper()
	dir, err := outputRoot(path, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dir.Close() })
	return dir
}

func entryCount(t *testing.T, path string) int {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// TestFleetR9_CleanupReviewedEntries covers fenced cleanup of a reviewed spool.
// The sink and seal are removed like any other owned entry, while every other
// shape that could hide evidence is still refused before anything is unlinked.
func TestFleetR9_CleanupReviewedEntries(t *testing.T) {
	t.Run("reviewed-sink-and-seal-removed", func(t *testing.T) {
		path := cleanupSpool(t)
		if err := openSpool(t, path).discard(); err != nil {
			t.Fatalf("reviewed entries refused: %v", err)
		}
		if n := entryCount(t, path); n != 0 {
			t.Fatalf("%d entries survived cleanup", n)
		}
	})

	refusals := map[string]func(t *testing.T, path string){
		"symlinked-seal": func(t *testing.T, path string) {
			t.Helper()
			target := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.WriteFile(target, []byte("outside"), 0o600); err != nil {
				t.Fatal(err)
			}
			mustRemove(t, filepath.Join(path, reviewedSealFile))
			if err := os.Symlink(target, filepath.Join(path, reviewedSealFile)); err != nil {
				t.Fatal(err)
			}
		},
		"hard-linked-sink": func(t *testing.T, path string) {
			t.Helper()
			outside := filepath.Join(t.TempDir(), "alias")
			if err := os.Link(filepath.Join(path, reviewedSinkFile), outside); err != nil {
				t.Fatal(err)
			}
		},
		"unknown-entry-beside-sink": func(t *testing.T, path string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(path, "unexpected"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"sink-replaced-by-directory": func(t *testing.T, path string) {
			t.Helper()
			mustRemove(t, filepath.Join(path, reviewedSinkFile))
			if err := os.Mkdir(filepath.Join(path, reviewedSinkFile), 0o700); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, mutate := range refusals {
		t.Run(name, func(t *testing.T) {
			path := cleanupSpool(t)
			mutate(t, path)
			before := entryCount(t, path)
			if err := openSpool(t, path).discard(); err == nil {
				t.Fatal("cleanup removed a refused entry")
			}
			if after := entryCount(t, path); after != before {
				t.Fatalf("refused cleanup changed entries: %d -> %d", before, after)
			}
		})
	}
}

func mustRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}
