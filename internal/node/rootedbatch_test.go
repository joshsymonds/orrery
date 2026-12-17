package node

import (
	"os"
	"path/filepath"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

func TestRootedBatch(t *testing.T) {
	root := t.TempDir()
	a := Agent{cfg: AgentConfig{Local: hostexec.NewLocal(), StateDir: root, Roots: []string{root}}}
	for name, data := range map[string]string{"one": "abc", "two": "de", "empty": ""} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("one", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	spec := &fleetv1.FileSpec{
		Operation:       fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED_CHUNK,
		Root:            root,
		Name:            "one",
		FileSize:        3,
		AdditionalFiles: []*fleetv1.RootedFile{{Name: "two", Size: 2}, {Name: "empty"}},
	}
	var result fleetv1.Result
	if err := a.file(t.Context(), spec, &result); err != nil {
		t.Fatal(err)
	}
	got := result.GetFile()
	if string(got.GetData()) != "abc" || len(got.AdditionalData) != 2 || string(got.AdditionalData[0]) != "de" ||
		len(got.AdditionalData[1]) != 0 {
		t.Fatal("lost or reordered files")
	}
	for _, bad := range []*fleetv1.RootedFile{{Name: "link", Size: 3}, {Name: "../one", Size: 3}, {Name: "two", Size: 3}, {Name: "two", Size: -1}, {Name: "one", Size: hostexec.RootedChunkSize}} {
		spec.AdditionalFiles[0] = bad
		if _, err := a.readFile(t.Context(), spec); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	spec.AdditionalFiles[0] = &fleetv1.RootedFile{Name: "two", Size: 2}
	spec.Root = t.TempDir()
	if err := a.file(t.Context(), spec, &result); err == nil {
		t.Fatal("accepted unauthorized root")
	}
}
