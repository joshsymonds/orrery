package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestNodeCheckStoresModule runs a check that exits 0 in a repository, and checks the module the check ends with: the
// module path its go.mod names, read on the check's host once the check ended, or empty when the repository has no
// go.mod.
func TestNodeCheckStoresModule(t *testing.T) {
	t.Parallel()
	const module = "example.com/synthetic/check"
	for _, tc := range []struct {
		name, gomod, want string
	}{
		{name: "go_mod_names_a_module", gomod: "module " + module + "\n\ngo 1.22\n", want: module},
		{name: "no_go_mod", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := nodeCheckSetup(t)
			if tc.gomod != "" {
				stepGitTestWrite(t, f.repo, "go.mod", tc.gomod)
			}
			if _, err := f.checks.Run(t.Context(), nodeCheckOf(f.head, 60, "/bin/sh", "-c", "exit 0")); err != nil {
				t.Fatalf("Run: %v", err)
			}
			nodeCheckEnded(t, f.ended)

			got := nodeCheckStored(t, f.st)
			if got.State != store.NodeEnded {
				t.Fatalf("stored check = %+v, want ended", got)
			}
			if got.Module != tc.want {
				t.Fatalf("stored module = %q, want %q", got.Module, tc.want)
			}
		})
	}
}
