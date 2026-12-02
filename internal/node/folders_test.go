package node

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// makeDirs creates each of the directories rel under root, and fails the test when one cannot be made.
func makeDirs(t *testing.T, root string, rel ...string) {
	t.Helper()
	for _, dir := range rel {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// TestFoldersUnderListsRootDirs lists the folders of a Root that holds directories at three levels, a hidden directory
// with a child, a hidden child of a folder, a file and a symlink to a folder. The listing has the directories at levels 1
// and 2 below Root, sorted by path, and none of the rest.
func TestFoldersUnderListsRootDirs(t *testing.T) {
	root := t.TempDir()
	makeDirs(t, root, "a/x", "a/y", "a/.dot", "b", "deep/l1/l2", ".hidden/z")
	if err := os.WriteFile(filepath.Join(root, "c.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "a"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(root, "a"),
		filepath.Join(root, "a", "x"),
		filepath.Join(root, "a", "y"),
		filepath.Join(root, "b"),
		filepath.Join(root, "deep"),
		filepath.Join(root, "deep", "l1"),
	}
	if got := FoldersUnder([]string{root}); !slices.Equal(got, want) {
		t.Fatalf("folders = %v, want %v", got, want)
	}
}

// TestCheckFolderResolvesUnderRoot checks the folder check for Root itself, for a directory under Root, and for a symlink
// under Root that leads to a directory under it. Each answers the resolved path, with its symlinks followed.
func TestCheckFolderResolvesUnderRoot(t *testing.T) {
	root := t.TempDir()
	makeDirs(t, root, "a/b")
	if err := os.Symlink(filepath.Join(root, "a", "b"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, dir, want string
	}{
		{name: "root", dir: root, want: realRoot},
		{name: "folder", dir: filepath.Join(root, "a", "b"), want: filepath.Join(realRoot, "a", "b")},
		{name: "symlink", dir: filepath.Join(root, "alias"), want: filepath.Join(realRoot, "a", "b")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CheckFolder([]string{root}, tc.dir)
			if err != nil {
				t.Fatalf("folder of %s: %v", tc.dir, err)
			}
			if got != tc.want {
				t.Fatalf("folder of %s = %q, want %q", tc.dir, got, tc.want)
			}
		})
	}
}

// TestCheckFolderRefusesOutsideRoot checks the folder check for a directory outside Root, for a symlink under Root that
// leads out of it, and for a path that is not absolute. Each is refused with an error that gives the reason.
func TestCheckFolderRefusesOutsideRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, dir, reason string
	}{
		{name: "outside", dir: outside, reason: "is not under the agent's root"},
		{name: "symlink out", dir: filepath.Join(root, "escape"), reason: "is not under the agent's root"},
		{name: "relative", dir: "a", reason: "is not an absolute path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CheckFolder([]string{root}, tc.dir)
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("folder of %s = %v, want an error with %q", tc.dir, err, tc.reason)
			}
		})
	}
}

// TestCheckFolderRefusesMissing checks the folder check for a path under Root that does not exist, and for a regular file
// under Root. Neither is an existing directory, so each is refused with an error that gives the reason.
func TestCheckFolderRefusesMissing(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, dir, reason string
	}{
		{name: "missing", dir: filepath.Join(root, "missing"), reason: "no such file or directory"},
		{name: "file", dir: filepath.Join(root, "file.txt"), reason: "is not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CheckFolder([]string{root}, tc.dir)
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("folder of %s = %v, want an error with %q", tc.dir, err, tc.reason)
			}
		})
	}
}
