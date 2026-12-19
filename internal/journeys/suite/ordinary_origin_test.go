package suite

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

func TestOrdinaryOriginUnpublished(t *testing.T) {
	t.Parallel()
	base := strings.Repeat("a", 40)
	main := base + " refs/heads/main\n"
	if !untouchedOrigin(base, main) {
		t.Fatal("missing original destination")
	}
	for _, got := range []string{"", strings.Repeat("b", 40) + " refs/heads/main\n", main + base + " refs/heads/published\n"} {
		if untouchedOrigin(base, got) {
			t.Errorf("accepted changed origin %q", got)
		}
	}
}

// Observe the destination independently of the publisher's effect log. A push
// to main alone would leave no script trace.
func originHeads(ctx context.Context) (string, error) {
	out, err := findingGitHost().Git(ctx, hostexec.GitCall{Dir: filepath.Join(findingHome, "origin.git"), Args: []string{"for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/main", "refs/heads/published"}})
	if err != nil {
		return "", errors.New("cannot observe private destination")
	}
	return string(out), nil
}

func untouchedOrigin(base, refs string) bool {
	return findingCommitID.MatchString(base) && refs == base+" refs/heads/main\n"
}

func (d *delivery) rememberOrigin(ctx context.Context) error {
	refs, err := originHeads(ctx)
	if err != nil {
		return err
	}
	base, _, _ := strings.Cut(refs, " ")
	if !untouchedOrigin(base, refs) {
		return errors.New("expected a single initial main revision")
	}
	d.initial.Store(&base)
	return nil
}
