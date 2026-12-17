package fleethost_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

func TestExecRootedBatchLegacy(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	exec := newHost(&localKeeper{local: hostexec.NewLocal()}).Exec()
	var reported string
	guarded, err := hostexec.GuardPass(hostexec.Map{"box": exec}, func(_, op string) { reported = op }).Host("box")
	if err != nil {
		t.Fatal(err)
	}
	batch, ok := guarded.(hostexec.RootedBatchReader)
	if !ok {
		t.Fatal("lost batch method on guarded host")
	}
	got, err := batch.ReadRootedBatch(
		hostexec.WithPass(t.Context()),
		root,
		[]hostexec.RootedFile{{Name: "one", Size: 1}, {Name: "missing", Size: 0}},
	)
	if err != nil || got != nil || reported != "ReadRootedBatch" {
		t.Fatalf("old node reply %v, %v, %s", got, err, reported)
	}
}
