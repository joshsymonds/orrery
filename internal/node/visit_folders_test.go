package node

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVisitFoldersAdmission(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	makeDirs(t, base, "root/child", "outside")
	root := filepath.Join(base, "root")
	child := filepath.Join(root, "child")
	alias := filepath.Join(root, "alias")
	escape := filepath.Join(root, "escape")
	if err := os.Symlink(child, alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "outside"), escape); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(child, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(root, "missing")
	for _, roots := range [][]string{{missing, root, child, root}, {missing, child, root}} {
		count := 0
		VisitFolders(roots, []string{missing, escape, alias, file, "relative"}, func(dir, resolved, boundary string) {
			count++
			if dir != alias || resolved != child || boundary != roots[1] {
				t.Errorf("roots %v admitted %q as %q under %q", roots, dir, resolved, boundary)
			}
		})
		if count != 1 {
			t.Fatalf("visited %d paths, want only alias", count)
		}
	}
}
