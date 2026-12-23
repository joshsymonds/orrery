package workspace_test

import (
	"fmt"
	"os"
	"testing"
)

// TestMain points git at no global or system config for the whole package and gives commits an invented author, so the
// owner's git config never applies to the fixtures. It is set once here because t.Setenv keeps a test from running in
// parallel.
func TestMain(m *testing.M) {
	for _, kv := range [][2]string{
		{"GIT_CONFIG_GLOBAL", "/dev/null"},
		{"GIT_CONFIG_NOSYSTEM", "1"},
		{"GIT_AUTHOR_NAME", "Example"},
		{"GIT_AUTHOR_EMAIL", "author@example.test"},
		{"GIT_COMMITTER_NAME", "Example"},
		{"GIT_COMMITTER_EMAIL", "author@example.test"},
	} {
		if err := os.Setenv(kv[0], kv[1]); err != nil {
			fmt.Fprintf(os.Stderr, "set %s: %v\n", kv[0], err)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}
