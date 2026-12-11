package kinds

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCleanRoundPlansNothingWritesNoCause: a correction round with nothing to correct ends its loop before its plan
// starts, so no code writes the cause such a round gave the planner. No non-test Go file under internal/ or cmd/ holds
// either cause text, and the scan reads at least one file, so an empty walk cannot pass.
func TestCleanRoundPlansNothingWritesNoCause(t *testing.T) {
	t.Parallel()
	needles := []string{
		"ledger round 1: no confirmed findings; nothing to correct",
		"no open findings; nothing to correct",
	}
	root := filepath.Join("..", "..")
	scanned := 0
	var held []string
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			scanned++
			for _, needle := range needles {
				if strings.Contains(string(data), needle) {
					held = append(held, path+" holds "+needle)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", dir, err)
		}
	}
	if scanned == 0 {
		t.Fatal("the scan read no Go file")
	}
	if len(held) > 0 {
		t.Errorf("non-test Go files write a nothing-to-correct cause: %s", strings.Join(held, "; "))
	}
}
