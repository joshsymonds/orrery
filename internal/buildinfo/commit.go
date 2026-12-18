// Package buildinfo holds the build marker in which a build of orrery records the commit it was built from, and the
// form of the full commit id it holds.
package buildinfo

import "regexp"

// CommitFile is where a build of orrery records the commit it was built from, under the build's output: one line, the
// full commit id, or an empty file for a build from a tree with no commit. flake.nix writes it. It is read two
// directories above an executable: by orrery node to report its build, by orrery version to print it, and by
// orrery-deploy for a unit's exe, so a running binary names the commit it holds.
const CommitFile = "share/orrery/commit"

// commitPattern is the form of a full commit id, SHA-1 or SHA-256.
var commitPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// IsCommit reports whether text is a full commit id: 40 or 64 lowercase hexadecimal digits and nothing else.
func IsCommit(text string) bool {
	return commitPattern.MatchString(text)
}
