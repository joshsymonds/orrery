package agents

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// TestResolveBuiltinWithoutHome checks that a built-in agent resolves when its home directory does not exist, as the HOME
// of a nix build's check phase does. A built-in needs no agent file, so the walk that reads the home is not made for it.
// A name no built-in defines still goes through that walk, which fails on the missing home.
func TestResolveBuiltinWithoutHome(t *testing.T) {
	where := Where{
		Dir:   t.TempDir(),
		Home:  filepath.Join(t.TempDir(), "absent"),
		Files: hostexec.NewLocal(),
	}
	if err := Resolve(context.Background(), "general-purpose", where); err != nil {
		t.Errorf("Resolve(general-purpose) with no home directory = %v; want nil", err)
	}
	if err := Resolve(context.Background(), "reviewer", where); err == nil {
		t.Errorf("Resolve(reviewer) with no home directory = nil; want an error")
	}
}
